package cli

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tiaanduplessis/figctl/internal/figctl"
	"github.com/tiaanduplessis/figctl/internal/figma/figmatest"
	"github.com/tiaanduplessis/figctl/internal/ref"
)

func TestParseNodeFlagsSplitsCommas(t *testing.T) {
	cases := []struct {
		in   []string
		want string
	}{
		{[]string{"2:2,2:9"}, "2:2 2:9"},
		{[]string{"2:2, 2-9 ,"}, "2:2 2:9"},
		{[]string{"I2:5;3:21,2:9", "2:3"}, "I2:5;3:21 2:9 2:3"},
		{[]string{"https://www.figma.com/design/" + figmatest.FileKey + "/App?node-id=2-2&t=a,b"}, "2:2"},
	}
	for _, tc := range cases {
		ids, err := parseNodeFlags(tc.in, ref.Ref{})
		if err != nil {
			t.Fatalf("%q: %v", tc.in, err)
		}
		if got := strings.Join(ids, " "); got != tc.want {
			t.Fatalf("%q = %q, want %q", tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{"2:2,nope", "", " , "} {
		if _, err := parseNodeFlags([]string{bad}, ref.Ref{NodeID: "2:2"}); figctl.From(err).Code != figctl.CodeUsage {
			t.Fatalf("%q: %v", bad, err)
		}
	}
}

func TestNodeCommaListEqualsRepeatedFlags(t *testing.T) {
	api := setup(t)
	out := filepath.Join(t.TempDir(), "renders")
	r := execute(t, "", "render", figmatest.FileKey, "--node", "2:2,2-9", "--out", out)
	ok(t, r)
	if list := items(t, data(t, r, "render"), "items"); len(list) != 2 || list[1]["nodeId"] != "2:9" {
		t.Fatalf("items: %v", list)
	}
	if api.Count(http.MethodGet, imagesAPIPath()) != 1 {
		t.Fatalf("images requests = %d, want 1", api.Count(http.MethodGet, imagesAPIPath()))
	}

	r = execute(t, "", "node", "inspect", figmatest.FileKey, "--node", "2:3,2:9")
	ok(t, r)
	if !strings.Contains(r.stdout, `"2:3"`) || !strings.Contains(r.stdout, `"2:9"`) {
		t.Fatalf("inspect output misses a node: %s", r.stdout)
	}

	// Single-node flags reject a list instead of silently using the first id.
	r = execute(t, "", "file", "tree", figmatest.FileKey, "--node", "2:2,2:9")
	if r.code != figctl.ExitUsage || !strings.Contains(r.stdout, "one node") {
		t.Fatalf("tree with a list: exit %d\n%s", r.code, r.stdout)
	}
}

func TestRenderOutFile(t *testing.T) {
	api := setup(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "shots", "login.png")

	r := execute(t, "", "render", figmatest.FileKey, "--node", "2:2", "--out", target)
	ok(t, r)
	d := data(t, r, "render")
	list := items(t, d, "items")
	if len(list) != 1 || list[0]["path"] != target || d["outDir"] != filepath.Dir(target) {
		t.Fatalf("manifest: %v", d)
	}
	if info, err := os.Stat(target); err != nil || info.IsDir() || info.Size() == 0 {
		t.Fatalf("%s should be a non-empty file: %v", target, err)
	}

	// A cached repeat writes the same file, and plain output shows the path.
	r = execute(t, "", "render", figmatest.FileKey, "--node", "2:2", "--out", target, "-o", "plain")
	ok(t, r)
	if !strings.Contains(r.stdout, target) {
		t.Fatalf("plain output misses the path:\n%s", r.stdout)
	}

	// svg format with an .svg file name.
	svg := filepath.Join(dir, "arrow.svg")
	r = execute(t, "", "render", figmatest.FileKey, "--node", "2:9", "-f", "svg", "--out", svg)
	ok(t, r)
	if info, err := os.Stat(svg); err != nil || info.IsDir() {
		t.Fatalf("%s should be a file: %v", svg, err)
	}

	// An existing directory keeps directory behaviour.
	legacy := filepath.Join(dir, "legacy.png")
	if err := os.Mkdir(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	r = execute(t, "", "render", figmatest.FileKey, "--node", "2:2", "--out", legacy)
	ok(t, r)
	mustExist(t, filepath.Join(legacy, "login@2x.png"))

	// Several nodes into one file name is a usage error with no request.
	api.Reset()
	r = execute(t, "", "render", figmatest.FileKey, "--node", "2:2", "--node", "2:9", "--out", filepath.Join(dir, "both.png"))
	if r.code != figctl.ExitUsage || !strings.Contains(r.stdout, "directory") {
		t.Fatalf("several nodes: exit %d\n%s", r.code, r.stdout)
	}
	// A file name whose extension disagrees with --format is a usage error.
	r = execute(t, "", "render", figmatest.FileKey, "--node", "2:2", "--out", filepath.Join(dir, "login.svg"))
	if r.code != figctl.ExitUsage || !strings.Contains(r.stdout, "-f svg") {
		t.Fatalf("mismatched extension: exit %d\n%s", r.code, r.stdout)
	}
	if n := len(api.Requests()); n != 0 {
		t.Fatalf("usage errors made %d requests", n)
	}
}

func TestRenderWidthComputesScale(t *testing.T) {
	api := setup(t)
	out := t.TempDir()
	scaleOf := func() string {
		t.Helper()
		for _, req := range api.Requests() {
			if req.Path == imagesAPIPath() {
				return req.Query.Get("scale")
			}
		}
		t.Fatal("no images request")
		return ""
	}

	// Login is 390 wide: --width 780 is scale 2.
	r := execute(t, "", "render", figmatest.FileKey, "--node", "2:2", "--width", "780", "--out", out)
	ok(t, r)
	if got := scaleOf(); got != "2" {
		t.Fatalf("scale = %s, want 2", got)
	}
	it := items(t, data(t, r, "render"), "items")[0]
	if it["scale"] != float64(2) || it["path"] != filepath.Join(out, "login@780w.png") {
		t.Fatalf("item: %v", it)
	}

	// The arrow renders its 16px render bounds, not its 24px box: --height 32 is scale 2.
	api.Reset()
	r = execute(t, "", "render", figmatest.FileKey, "--node", "2:9", "--height", "32", "--out", out)
	ok(t, r)
	if got := scaleOf(); got != "2" {
		t.Fatalf("height scale = %s, want 2", got)
	}
	// With --absolute-bounds the 24px box applies: --width 36 is scale 1.5.
	api.Reset()
	r = execute(t, "", "render", figmatest.FileKey, "--node", "2:9", "--width", "36", "--absolute-bounds", "--out", out)
	ok(t, r)
	if got := scaleOf(); got != "1.5" {
		t.Fatalf("absolute scale = %s, want 1.5", got)
	}
	// Non-integral scales keep full precision so Figma rounds to the width.
	api.Reset()
	r = execute(t, "", "render", figmatest.FileKey, "--node", "2:2", "--width", "200", "--out", out)
	ok(t, r)
	if got := scaleOf(); got != "0.5128205128205128" {
		t.Fatalf("scale = %s, want 200/390", got)
	}

	// Beyond 4x is a usage error that names the largest width.
	api.Reset()
	r = execute(t, "", "render", figmatest.FileKey, "--node", "2:9", "--width", "100", "--out", out)
	if r.code != figctl.ExitUsage || !strings.Contains(r.stdout, "64px") {
		t.Fatalf("too wide: exit %d\n%s", r.code, r.stdout)
	}
	if api.Count(http.MethodGet, imagesAPIPath()) != 0 {
		t.Fatal("an out-of-range width must not render")
	}
	// --width, --height, and --scale exclude each other.
	for _, args := range [][]string{{"--width", "10", "--height", "10"}, {"--width", "10", "--scale", "2"}} {
		r = execute(t, "", append([]string{"render", figmatest.FileKey, "--node", "2:2"}, args...)...)
		if r.code != figctl.ExitUsage {
			t.Fatalf("%v: exit %d\n%s", args, r.code, r.stdout)
		}
	}
}

func TestQueueRejectionFallsBackButSurfacesForWholeFileCommands(t *testing.T) {
	limited := figctl.New(figctl.CodeRateLimited, "queued")
	err := error(queuedErr{limited})
	if !errors.Is(err, errTooLarge) {
		t.Fatal("a queue rejection must let targeted callers fall back")
	}
	if got := figctl.From(wholeFileErr(err, "KEY", 200, "hint")); got.Code != figctl.CodeRateLimited {
		t.Fatalf("whole-file callers must see RATE_LIMITED, got %s", got.Code)
	}
	if got := figctl.From(wholeFileErr(errTooLarge, "KEY", 200, "hint")); got.Code != figctl.CodeUsage || !strings.Contains(got.Message, "--max-file-mb") {
		t.Fatalf("a real size refusal: %+v", got)
	}
}
