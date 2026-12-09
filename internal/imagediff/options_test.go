package imagediff

import (
	"image"
	"image/color"
	"image/draw"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/raf555/pixelmatch/v7"

	"github.com/tiaanduplessis/figctl/internal/figctl"
)

// card is an opaque white image with a dark header, sized w x h.
func card(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Rect, image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(4, 4, w-4, 12), image.NewUniform(color.NRGBA{20, 30, 40, 255}), image.Point{}, draw.Src)
	return img
}

func paint(img draw.Image, r image.Rectangle, c color.NRGBA) {
	draw.Draw(img, r, image.NewUniform(c), image.Point{}, draw.Src)
}

func pair(t *testing.T, expected, actual image.Image) (string, string) {
	t.Helper()
	dir := t.TempDir()
	a, b := filepath.Join(dir, "expected.png"), filepath.Join(dir, "actual.png")
	save(t, a, expected)
	save(t, b, actual)
	return a, b
}

func compare(t *testing.T, a, b string, opts Options) *Result {
	t.Helper()
	if opts.Threshold == 0 {
		opts.Threshold = 0.1
	}
	r, err := Compare(a, b, opts)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// The bounds come from a mask pass; its drawn pixels must be exactly the
// pixels pixelmatch counts, with and without anti-aliasing.
func TestMaskMatchesCount(t *testing.T) {
	a, b := read(t, "testdata/1a.png"), read(t, "testdata/1b.png")
	for _, aa := range []bool{false, true} {
		mask := image.NewNRGBA(a.Bounds())
		n, err := pixelmatch.Compare(a, b, pixelmatch.WithThreshold(0.1), pixelmatch.WithIncludeAA(aa),
			pixelmatch.WithDiffMask(true), pixelmatch.WithOutput(mask))
		if err != nil {
			t.Fatal(err)
		}
		drawn := 0
		for i := 3; i < len(mask.Pix); i += 4 {
			if mask.Pix[i] != 0 {
				drawn++
			}
		}
		if drawn != n || n == 0 {
			t.Fatalf("includeAA %v: mask %d, count %d", aa, drawn, n)
		}
		r := compare(t, "testdata/1a.png", "testdata/1b.png", Options{IncludeAA: aa})
		sum := 0
		for _, g := range r.Regions {
			sum += g.Pixels
		}
		if r.MismatchedPixels != n || r.Bounds == nil || (len(r.Regions) < MaxRegions && sum != n) {
			t.Fatalf("includeAA %v: %+v", aa, r)
		}
	}
}

func TestBoundsRegionsAndIgnore(t *testing.T) {
	base := card(200, 100)
	changed := card(200, 100)
	red := color.NRGBA{200, 0, 0, 255}
	paint(changed, image.Rect(150, 60, 180, 80), red) // timer digits
	paint(changed, image.Rect(10, 70, 20, 90), red)   // separate change
	a, b := pair(t, base, changed)

	r := compare(t, a, b, Options{})
	if r.Passed || r.MismatchedPixels != 30*20+10*20 {
		t.Fatalf("%+v", r)
	}
	if *r.Bounds != (Rect{10, 60, 170, 30}) {
		t.Fatalf("bounds %v", r.Bounds)
	}
	want := []Region{{Rect{150, 60, 30, 20}, 600}, {Rect{10, 70, 10, 20}, 200}}
	if !reflect.DeepEqual(r.Regions, want) {
		t.Fatalf("regions %+v", r.Regions)
	}

	// Ignoring the larger region leaves only the other; overlapping ignore
	// rectangles count each pixel once and shrink the ratio denominator.
	ignore := []Rect{{150, 60, 30, 20}, {160, 60, 30, 20}, {190, 90, 50, 50}}
	r = compare(t, a, b, Options{Ignore: ignore})
	ignored := 40*20 + 10*10
	if r.MismatchedPixels != 200 || r.IgnoredPixels != ignored || *r.Bounds != (Rect{10, 70, 10, 20}) ||
		r.MismatchRatio != 200/float64(200*100-ignored) || len(r.Ignore) != 3 {
		t.Fatalf("%+v", r)
	}
	r = compare(t, a, b, Options{Ignore: []Rect{{150, 60, 30, 20}, {10, 70, 10, 20}}})
	if !r.Passed || r.MismatchedPixels != 0 || r.Bounds != nil || r.Regions != nil {
		t.Fatalf("%+v", r)
	}
	r = compare(t, a, b, Options{Ignore: []Rect{{0, 0, 200, 100}}})
	if !r.Passed || r.MismatchRatio != 0 || r.IgnoredPixels != 20000 {
		t.Fatalf("all ignored: %+v", r)
	}
}

func TestSizeMismatchAndCrop(t *testing.T) {
	a, b := pair(t, card(764, 282), card(764, 284))
	out := filepath.Join(t.TempDir(), "diff.png")
	r := compare(t, a, b, Options{Out: out})
	want := SizeMismatch{Expected: [2]int{764, 282}, Actual: [2]int{764, 284}, Suggestion: "--crop 0,0,764,282"}
	if r.Passed || r.SizeMismatch == nil || *r.SizeMismatch != want || r.MismatchRatio != 1 ||
		r.MismatchedPixels != r.TotalPixels || r.Width != 764 || r.Height != 282 || r.DiffPath != "" {
		t.Fatalf("%+v", r)
	}
	crop, err := ParseRect("crop", strings.TrimPrefix(want.Suggestion, "--crop "))
	if err != nil {
		t.Fatal(err)
	}
	r = compare(t, a, b, Options{Crop: &crop})
	if !r.Passed || r.SizeMismatch != nil || r.Height != 282 || *r.Crop != crop {
		t.Fatalf("%+v", r)
	}

	// Each side larger in one dimension needs a crop on both sides.
	a, b = pair(t, card(100, 60), card(90, 70))
	r = compare(t, a, b, Options{})
	if r.SizeMismatch.Suggestion != "--crop-expected 0,0,90,60 --crop 0,0,90,60" {
		t.Fatalf("%+v", r.SizeMismatch)
	}

	// Crops select arbitrary regions of each side.
	big := card(300, 200)
	paint(big, image.Rect(100, 100, 140, 140), color.NRGBA{0, 90, 200, 255})
	small := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	paint(small, small.Rect, color.NRGBA{0, 90, 200, 255})
	a, b = pair(t, small, big)
	r = compare(t, a, b, Options{Crop: &Rect{100, 100, 40, 40}})
	if !r.Passed || r.TotalPixels != 1600 {
		t.Fatalf("%+v", r)
	}
	r = compare(t, b, a, Options{CropExpected: &Rect{100, 100, 40, 40}})
	if !r.Passed {
		t.Fatalf("%+v", r)
	}
	for _, opts := range []Options{{Crop: &Rect{290, 0, 20, 10}}, {CropExpected: &Rect{0, 0, 41, 40}}} {
		if _, err := Compare(a, b, opts); err == nil || figctl.From(err).Code != figctl.CodeUsage {
			t.Fatalf("%+v: %v", opts, err)
		}
	}
}

func TestBackground(t *testing.T) {
	transparent := image.NewNRGBA(image.Rect(0, 0, 50, 50))
	paint(transparent, image.Rect(10, 10, 40, 20), color.NRGBA{20, 30, 40, 255})
	opaque := image.NewNRGBA(image.Rect(0, 0, 50, 50))
	draw.Draw(opaque, opaque.Rect, image.NewUniform(color.NRGBA{180, 200, 240, 255}), image.Point{}, draw.Src)
	paint(opaque, image.Rect(10, 10, 40, 20), color.NRGBA{20, 30, 40, 255})
	a, b := pair(t, transparent, opaque)

	r := compare(t, a, b, Options{})
	if r.Passed || r.Background != "" || !r.AlphaMismatch {
		t.Fatalf("checkerboard default: %+v", r)
	}
	r = compare(t, a, b, Options{Background: "auto"})
	if !r.Passed || r.Background != "#b4c8f0" || r.BackgroundSource != "corner" || r.AlphaMismatch {
		t.Fatalf("auto corner: %+v", r)
	}
	r = compare(t, a, b, Options{Background: "#B4C8F0"})
	if !r.Passed || r.BackgroundSource != "flag" {
		t.Fatalf("hex: %+v", r)
	}
	r = compare(t, a, b, Options{Background: "fff"})
	if r.Passed || r.Background != "#ffffff" {
		t.Fatalf("white: %+v", r)
	}
	r = compare(t, a, b, Options{Background: "auto", AuthoredBackground: &Color{180, 200, 240, 255}})
	if !r.Passed || r.BackgroundSource != "manifest" {
		t.Fatalf("manifest: %+v", r)
	}
	// A transparent authored background falls back to the corner pixel.
	r = compare(t, a, b, Options{Background: "auto", AuthoredBackground: &Color{0, 0, 0, 0}})
	if !r.Passed || r.BackgroundSource != "corner" {
		t.Fatalf("transparent manifest: %+v", r)
	}
	// A transparent corner is flattened over white.
	r = compare(t, b, a, Options{Background: "auto"})
	if r.Background != "#ffffff" {
		t.Fatalf("transparent corner: %+v", r)
	}
}

func TestParseFlags(t *testing.T) {
	if r, err := ParseRect("ignore", " 1, 2,3 ,4"); err != nil || r != (Rect{1, 2, 3, 4}) || r.String() != "1,2,3,4" {
		t.Fatalf("%v %v", r, err)
	}
	for _, s := range []string{"", "1,2,3", "1,2,3,4,5", "-1,0,1,1", "0,0,0,1", "0,0,1,0", "a,0,1,1", "0,0,99999999,1"} {
		if _, err := ParseRect("ignore", s); err == nil || figctl.From(err).Code != figctl.CodeUsage {
			t.Fatalf("%q: %v", s, err)
		}
	}
	for s, want := range map[string]string{"#abc": "#aabbcc", "A1B2C3": "#a1b2c3"} {
		if c, err := ParseColor(s); err != nil || c.Hex() != want {
			t.Fatalf("%q: %v %v", s, c, err)
		}
	}
	for _, s := range []string{"", "#ab", "#abcd", "#gggggg", "white", "#ffffff00"} {
		if err := (Options{Background: s}).Validate(); s != "" && (err == nil || figctl.From(err).Code != figctl.CodeUsage) {
			t.Fatalf("%q: %v", s, err)
		}
	}
}

// --ignore removes pixels after comparison, so anti-aliasing detection next
// to an ignored region is unchanged and the visual diff marks it grey.
func TestIgnoreKeepsNeighbours(t *testing.T) {
	a, b := read(t, "testdata/1a.png"), read(t, "testdata/1b.png")
	mask := image.NewNRGBA(a.Bounds())
	n, err := pixelmatch.Compare(a, b, pixelmatch.WithThreshold(0.1), pixelmatch.WithDiffMask(true), pixelmatch.WithOutput(mask))
	if err != nil {
		t.Fatal(err)
	}
	full := compare(t, "testdata/1a.png", "testdata/1b.png", Options{})
	ignore := Rect{full.Bounds.X, full.Bounds.Y, full.Bounds.Width / 2, full.Bounds.Height / 2}
	inside := 0
	for y := ignore.Y; y < ignore.Y+ignore.Height; y++ {
		for x := ignore.X; x < ignore.X+ignore.Width; x++ {
			if mask.NRGBAAt(x, y).A != 0 {
				inside++
			}
		}
	}
	out := filepath.Join(t.TempDir(), "diff.png")
	r := compare(t, "testdata/1a.png", "testdata/1b.png", Options{Ignore: []Rect{ignore}, Out: out})
	if inside == 0 || r.MismatchedPixels != n-inside {
		t.Fatalf("inside %d, full %d, got %d", inside, n, r.MismatchedPixels)
	}
	if got := color.NRGBAModel.Convert(read(t, out).At(ignore.X, ignore.Y)); got != (color.NRGBA{200, 200, 200, 255}) {
		t.Fatalf("ignored pixel drawn as %v", got)
	}
}

// An unreadable PNG is an error even when its header reports another size.
func TestTruncatedSizeMismatchIsError(t *testing.T) {
	a, b := pair(t, card(20, 20), card(20, 22))
	raw, err := os.ReadFile(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, raw[:40], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Compare(a, b, Options{}); err == nil || figctl.From(err).Code != figctl.CodeUsage {
		t.Fatalf("truncated: %v", err)
	}
}
