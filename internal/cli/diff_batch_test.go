package cli

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tiaanduplessis/figctl/internal/figctl"
)

func writePNG(t *testing.T, path string, img image.Image) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

// screen is an opaque capture with a header bar; change paints a red block.
func screen(w, h int, change *image.Rectangle) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Rect, image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(2, 2, w-2, 8), image.NewUniform(color.NRGBA{20, 30, 40, 255}), image.Point{}, draw.Src)
	if change != nil {
		draw.Draw(img, *change, image.NewUniform(color.NRGBA{220, 0, 0, 255}), image.Point{}, draw.Src)
	}
	return img
}

// batchDirs writes expected and actual directories covering every batch outcome.
func batchDirs(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	e, a := filepath.Join(root, "expected"), filepath.Join(root, "actual")
	for _, name := range []string{"same.png", "nested/same.png"} {
		writePNG(t, filepath.Join(e, name), screen(40, 30, nil))
		writePNG(t, filepath.Join(a, name), screen(40, 30, nil))
	}
	writePNG(t, filepath.Join(e, "changed.png"), screen(40, 30, nil))
	writePNG(t, filepath.Join(a, "changed.png"), screen(40, 30, &image.Rectangle{Min: image.Pt(30, 20), Max: image.Pt(36, 24)}))
	writePNG(t, filepath.Join(e, "size.png"), screen(40, 28, nil))
	writePNG(t, filepath.Join(a, "size.png"), screen(40, 30, nil))
	writePNG(t, filepath.Join(e, "only-expected.png"), screen(40, 30, nil))
	writePNG(t, filepath.Join(a, "only-actual.png"), screen(40, 30, nil))
	writePNG(t, filepath.Join(e, "broken.png"), screen(40, 30, nil))
	if err := os.WriteFile(filepath.Join(a, "broken.png"), []byte("not a PNG"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a, "notes.txt"), []byte("ignored"), 0o600); err != nil {
		t.Fatal(err)
	}
	return e, a
}

func TestDiffBatch(t *testing.T) {
	isolate(t)
	t.Setenv("FIGMA_API_BASE_URL", "http://127.0.0.1:1")
	e, a := batchDirs(t)
	out := filepath.Join(t.TempDir(), "diffs")
	r := execute(t, "", "diff", "--json", e, a, "--out", out)
	if r.code != figctl.ExitPartial {
		t.Fatalf("%+v", r)
	}
	env := decodeJSON(t, r.stdout)
	// The envelope names its own schema, which the payload must satisfy.
	validateAgainstSchema(t, "diff.batch", envelopeTarget, "envelope", env)
	validateAgainstSchema(t, "diff.batch", env["command"].(string), "data payload", env["data"])
	d := data(t, r, "diff.batch")
	var summary diffSummary
	raw, _ := json.Marshal(d["summary"])
	if err := json.Unmarshal(raw, &summary); err != nil {
		t.Fatal(err)
	}
	want := diffSummary{Pairs: 5, Passed: 2, Failed: 2, SizeMismatches: 1, MissingExpected: 1, MissingActual: 1, Errors: 1}
	if summary != want {
		t.Fatalf("summary %+v", summary)
	}
	byName := map[string]map[string]any{}
	for _, it := range items(t, d, "items") {
		byName[it["name"].(string)] = it
	}
	if c := byName["changed.png"]; c["passed"] != false || c["mismatchedPixels"] != float64(24) ||
		c["bounds"].(map[string]any)["x"] != float64(30) || c["diffPath"] != filepath.Join(out, "changed.png") {
		t.Fatalf("changed: %v", c)
	}
	if s := byName["size.png"]["sizeMismatch"].(map[string]any); s["suggestion"] != "--crop 0,0,40,28" {
		t.Fatalf("size: %v", s)
	}
	if _, err := os.Stat(filepath.Join(out, "nested", "same.png")); err != nil {
		t.Fatal("nested diff not written:", err)
	}
	reasons := map[string]string{}
	for _, f := range items(t, d, "failures") {
		reasons[f["name"].(string)] = f["reason"].(string)
	}
	if reasons["only-actual.png"] != "missing-expected" || reasons["only-expected.png"] != "missing-actual" || reasons["broken.png"] != "error" || len(reasons) != 3 {
		t.Fatalf("failures: %v", reasons)
	}

	// Plain output is one tab-separated line per path, sorted by name.
	r = execute(t, "", "diff", e, a, "-o", "plain")
	lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
	if r.code != figctl.ExitPartial || len(lines) != 7 || !strings.Contains(r.stderr, "5 pairs: 2 passed, 2 failed") {
		t.Fatalf("%+v", r)
	}
	if lines[1] != "changed.png\tfalse\t24\t0.02\t30,20,6,4\t" || !strings.HasPrefix(lines[4], "only-expected.png\tfalse\t\t\t\tmissing actual") ||
		!strings.Contains(lines[6], "retry with --crop 0,0,40,28") {
		t.Fatalf("plain:\n%s", r.stdout)
	}
	for _, mode := range []string{"table", "md"} {
		r = execute(t, "", "diff", e, a, "-o", mode)
		if r.code != figctl.ExitPartial || !strings.Contains(r.stdout, "nested/same.png") || !strings.Contains(r.stdout, "30,20,6,4") {
			t.Fatalf("%s: %+v", mode, r)
		}
	}
	if strings.Count(r.stdout, "5 pairs: 2 passed, 2 failed (1 size mismatch), 1 unreadable") != 1 {
		t.Fatalf("md summary: %s", r.stdout)
	}
}

func TestDiffBatchExitCodes(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	e, a := filepath.Join(root, "e"), filepath.Join(root, "a")
	writePNG(t, filepath.Join(e, "x.png"), screen(20, 20, nil))
	writePNG(t, filepath.Join(a, "x.png"), screen(20, 20, nil))
	r := execute(t, "", "diff", e, a, "--json")
	if r.code != 0 || data(t, r, "diff.batch")["summary"].(map[string]any)["passed"] != float64(1) {
		t.Fatalf("%+v", r)
	}
	writePNG(t, filepath.Join(a, "x.png"), screen(20, 20, &image.Rectangle{Min: image.Pt(10, 10), Max: image.Pt(14, 14)}))
	r = execute(t, "", "diff", e, a, "--json")
	if r.code != figctl.ExitImageMismatch {
		t.Fatalf("%+v", r)
	}
	// One --ignore applies to every pair.
	r = execute(t, "", "diff", e, a, "--ignore", "8,8,8,8", "--json")
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestDiffBatchUsage(t *testing.T) {
	isolate(t)
	e, a := batchDirs(t)
	file := filepath.Join(e, "same.png")
	empty1, empty2 := t.TempDir(), t.TempDir()
	for _, args := range [][]string{
		{e, file}, {file, a},
		{e, a, "--out", filepath.Join(a, "diffs")},
		{e, a, "--out", e},
		{empty1, empty2},
		{e, a, "--ignore", "1,2,3"},
		{e, a, "--background", "blue"},
	} {
		r := execute(t, "", append([]string{"diff"}, args...)...)
		if r.code != 2 || errorCode(t, r) != "USAGE" {
			t.Fatalf("%v: %+v", args, r)
		}
	}
	if _, err := os.Stat(filepath.Join(a, "diffs")); !os.IsNotExist(err) {
		t.Fatal("rejected --out was created")
	}
	manifest := filepath.Join(t.TempDir(), "render.json")
	writeRenderManifest(t, manifest, file, nil)
	r := execute(t, "", "diff", "--manifest", manifest, a)
	if r.code != 2 || errorCode(t, r) != "USAGE" {
		t.Fatalf("manifest with directory: %+v", r)
	}
}

func writeRenderManifest(t *testing.T, path, png string, background map[string]float64) {
	t.Helper()
	item := map[string]any{"nodeId": "1:2", "format": "png", "path": png, "scale": 1}
	if background != nil {
		item["background"] = background
	}
	raw, err := json.Marshal(map[string]any{"schemaVersion": 1, "command": "render", "data": map[string]any{"items": []any{item}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDiffAlignmentFlags(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	short, tall := filepath.Join(dir, "short.png"), filepath.Join(dir, "tall.png")
	writePNG(t, short, screen(764, 282, nil))
	writePNG(t, tall, screen(764, 284, nil))

	// A 2px height difference is a completed, failed comparison with a crop hint.
	r := execute(t, "", "diff", short, tall, "--json")
	d := data(t, r, "diff")
	sm := d["sizeMismatch"].(map[string]any)
	if r.code != figctl.ExitImageMismatch || d["passed"] != false || d["mismatchRatio"] != float64(1) ||
		sm["suggestion"] != "--crop 0,0,764,282" || !strings.Contains(r.stdout, "Retry with --crop 0,0,764,282") {
		t.Fatalf("%+v", r)
	}
	validateAgainstSchema(t, "diff", "diff", "data payload", d)
	r = execute(t, "", "diff", short, tall, "-o", "plain")
	if r.code != figctl.ExitImageMismatch || !strings.Contains(r.stdout, "size 764x282 vs 764x284; retry with --crop 0,0,764,282") ||
		!strings.Contains(r.stderr, "image sizes differ") {
		t.Fatalf("%+v", r)
	}
	r = execute(t, "", "diff", short, tall, "--crop", "0,0,764,282", "--json")
	if r.code != 0 || data(t, r, "diff")["crop"].(map[string]any)["height"] != float64(282) {
		t.Fatalf("%+v", r)
	}
	r = execute(t, "", "diff", tall, short, "--crop-expected", "0,0,764,282", "--json")
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
	r = execute(t, "", "diff", short, tall, "--crop", "0,0,800,282")
	if r.code != 2 || errorCode(t, r) != "USAGE" {
		t.Fatalf("%+v", r)
	}

	// Bounds locate the change and repeated --ignore masks it.
	changed := filepath.Join(dir, "changed.png")
	writePNG(t, changed, screen(764, 282, &image.Rectangle{Min: image.Pt(700, 20), Max: image.Pt(740, 40)}))
	r = execute(t, "", "diff", short, changed, "-o", "plain")
	if r.code != figctl.ExitImageMismatch || !strings.Contains(r.stdout, "\t700,20,40,20\t") {
		t.Fatalf("%+v", r)
	}
	r = execute(t, "", "diff", short, changed, "--ignore", "700,20,20,20", "--ignore", "720,20,20,20", "--json")
	d = data(t, r, "diff")
	if r.code != 0 || d["ignoredPixels"] != float64(800) || len(d["ignore"].([]any)) != 2 {
		t.Fatalf("%+v", r)
	}
}

func TestDiffBackground(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	render, capture := filepath.Join(dir, "render.png"), filepath.Join(dir, "capture.png")
	transparent := image.NewNRGBA(image.Rect(0, 0, 60, 40))
	draw.Draw(transparent, image.Rect(10, 10, 50, 20), image.NewUniform(color.NRGBA{20, 30, 40, 255}), image.Point{}, draw.Src)
	opaque := image.NewNRGBA(transparent.Rect)
	draw.Draw(opaque, opaque.Rect, image.NewUniform(color.NRGBA{180, 200, 240, 255}), image.Point{}, draw.Src)
	draw.Draw(opaque, image.Rect(10, 10, 50, 20), image.NewUniform(color.NRGBA{20, 30, 40, 255}), image.Point{}, draw.Src)
	writePNG(t, render, transparent)
	writePNG(t, capture, opaque)

	r := execute(t, "", "diff", render, capture, "--json")
	if r.code != figctl.ExitImageMismatch || !strings.Contains(r.stdout, "--background auto") {
		t.Fatalf("default checkerboard: %+v", r)
	}
	r = execute(t, "", "diff", render, capture, "--background", "auto", "--json")
	d := data(t, r, "diff")
	if r.code != 0 || d["background"] != "#b4c8f0" || d["backgroundSource"] != "corner" {
		t.Fatalf("auto: %+v", r)
	}
	manifest := filepath.Join(dir, "render.json")
	writeRenderManifest(t, manifest, render, map[string]float64{"r": 180.0 / 255, "g": 200.0 / 255, "b": 240.0 / 255, "a": 1})
	r = execute(t, "", "diff", "--manifest", manifest, capture, "--background", "auto", "--json")
	d = data(t, r, "diff")
	if r.code != 0 || d["backgroundSource"] != "manifest" || d["background"] != "#b4c8f0" {
		t.Fatalf("manifest: %+v", r)
	}
	r = execute(t, "", "diff", render, capture, "--background", "#ffffff", "--json")
	if r.code != figctl.ExitImageMismatch || data(t, r, "diff")["backgroundSource"] != "flag" {
		t.Fatalf("hex: %+v", r)
	}
}

// Diff destinations never reach an input, through the --out choice or a
// symlink inside it, and one bad destination does not stop the batch.
func TestDiffBatchOutputSafety(t *testing.T) {
	isolate(t)
	e, a := batchDirs(t)
	r := execute(t, "", "diff", e, a, "--out", filepath.Dir(e))
	if r.code != 2 || errorCode(t, r) != "USAGE" {
		t.Fatalf("--out containing inputs: %+v", r)
	}
	nested := filepath.Join(e, "nested", "same.png")
	before, err := os.ReadFile(nested)
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if err := os.Symlink(filepath.Join(e, "nested"), filepath.Join(out, "nested")); err != nil {
		t.Skip(err)
	}
	if err := os.WriteFile(filepath.Join(out, "size.png"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(out, "changed.png"), 0o750); err != nil {
		t.Fatal(err)
	}
	r = execute(t, "", "diff", e, a, "--out", out, "--json")
	d := data(t, r, "diff.batch")
	reasons := map[string]string{}
	for _, f := range items(t, d, "failures") {
		reasons[f["name"].(string)] = f["reason"].(string)
	}
	if r.code != figctl.ExitPartial || reasons["nested/same.png"] != "error" || reasons["changed.png"] != "error" {
		t.Fatalf("%+v", r)
	}
	if after, err := os.ReadFile(nested); err != nil || !bytes.Equal(before, after) {
		t.Fatal("diff overwrote an input through a symlink")
	}
	if _, err := os.Stat(filepath.Join(out, "same.png")); err != nil {
		t.Fatal("other pairs stopped:", err)
	}

	// A symlinked input directory is walked like the directory itself.
	link := filepath.Join(t.TempDir(), "expected-link")
	if err := os.Symlink(e, link); err != nil {
		t.Fatal(err)
	}
	r = execute(t, "", "diff", link, a, "--json")
	if s := data(t, r, "diff.batch")["summary"].(map[string]any); s["pairs"] != float64(5) {
		t.Fatalf("symlinked root: %v", s)
	}
}

// Containment is checked by file identity, not path spelling.
func TestDiffBatchOutputCaseAlias(t *testing.T) {
	isolate(t)
	e, a := batchDirs(t)
	alias := filepath.Join(filepath.Dir(e), strings.ToUpper(filepath.Base(e)))
	if _, err := os.Stat(alias); err != nil {
		t.Skip("case-sensitive file system")
	}
	r := execute(t, "", "diff", e, a, "--out", filepath.Join(alias, "archive"))
	if r.code != 2 || errorCode(t, r) != "USAGE" {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(filepath.Join(e, "archive")); !os.IsNotExist(err) {
		t.Fatal("rejected --out was created")
	}
}
