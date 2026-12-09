// Package imagediff compares local PNG screenshots and writes visual differences.
package imagediff

import (
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"

	pixelmatch "github.com/raf555/pixelmatch/v7"

	"github.com/tiaanduplessis/figctl/internal/figctl"
)

// MaxPixels bounds decoded image memory before PNG decoding allocates pixels.
const MaxPixels = 16_000_000

// Options controls color sensitivity, acceptance, preparation, and output.
type Options struct {
	Threshold    float64
	MaxDiffRatio float64
	IncludeAA    bool
	Out          string
	// Crop and CropExpected select a region of the actual and expected
	// image before comparison.
	Crop         *Rect
	CropExpected *Rect
	// Ignore lists regions, in cropped coordinates, that never count as
	// mismatches.
	Ignore []Rect
	// Background flattens both images over a color: "" keeps the
	// checkerboard, "auto" picks AuthoredBackground or the actual image's
	// top-left pixel, anything else is a hex color.
	Background string
	// AuthoredBackground is the design's own background, used by "auto".
	AuthoredBackground *Color
}

// Result is a completed comparison, including comparisons outside tolerance.
type Result struct {
	Expected         string  `json:"expected"`
	Actual           string  `json:"actual"`
	Width            int     `json:"width"`
	Height           int     `json:"height"`
	TotalPixels      int     `json:"totalPixels"`
	MismatchedPixels int     `json:"mismatchedPixels"`
	MismatchRatio    float64 `json:"mismatchRatio"`
	Threshold        float64 `json:"threshold"`
	MaxDiffRatio     float64 `json:"maxDiffRatio"`
	IncludeAA        bool    `json:"includeAA"`
	Passed           bool    `json:"passed"`
	DiffPath         string  `json:"diffPath,omitempty"`
	// Bounds is the smallest rectangle containing every mismatched pixel.
	Bounds *Rect `json:"bounds,omitempty" jsonschema:"description=Smallest rectangle around all mismatched pixels, in compared (post-crop) coordinates."`
	// Regions are separate clusters of mismatched pixels, largest first.
	Regions []Region `json:"regions,omitempty" jsonschema:"description=Up to 8 separate clusters of mismatched pixels, largest first."`
	// SizeMismatch is set when the compared images differ in size. No pixels
	// are compared then: mismatchedPixels equals totalPixels and the ratio is 1.
	SizeMismatch     *SizeMismatch `json:"sizeMismatch,omitempty" jsonschema:"description=Set when the compared sizes differ. Pixels are not compared; width, height, and totalPixels describe the expected image, mismatchedPixels equals totalPixels, and mismatchRatio is 1."`
	Crop             *Rect         `json:"crop,omitempty"`
	CropExpected     *Rect         `json:"cropExpected,omitempty"`
	Ignore           []Rect        `json:"ignore,omitempty"`
	IgnoredPixels    int           `json:"ignoredPixels,omitempty" jsonschema:"description=Pixels inside --ignore regions. mismatchRatio is mismatchedPixels / (totalPixels - ignoredPixels)."`
	Background       string        `json:"background,omitempty" jsonschema:"description=Hex color both images were flattened over before comparison."`
	BackgroundSource string        `json:"backgroundSource,omitempty" jsonschema:"enum=flag,enum=manifest,enum=corner"`
	// AlphaMismatch is set when only one side has transparent pixels and
	// no --background was given, the usual cause of a false mismatch
	// between a design render and a browser capture.
	AlphaMismatch bool `json:"-"`
}

// SizeMismatch records the compared dimensions as [width, height].
type SizeMismatch struct {
	Expected [2]int `json:"expected"`
	Actual   [2]int `json:"actual"`
	// Suggestion is the crop that compares the shared top-left area.
	Suggestion string `json:"suggestion" jsonschema:"description=Flags that crop both images to their shared top-left area."`
}

// Validate checks option values that do not depend on the inputs.
func (o Options) Validate() error {
	for _, v := range []struct {
		name  string
		value float64
	}{
		{"threshold", o.Threshold}, {"max-diff-ratio", o.MaxDiffRatio},
	} {
		if math.IsNaN(v.value) || math.IsInf(v.value, 0) || v.value < 0 || v.value > 1 {
			return figctl.Newf(figctl.CodeUsage, "--%s must be a finite number between 0 and 1", v.name)
		}
	}
	if o.Background != "" && o.Background != "auto" {
		if _, err := ParseColor(o.Background); err != nil {
			return err
		}
	}
	return nil
}

// Compare reads two PNGs. Out is optional; when supplied, it is written
// through a temporary file after comparison, even when it fails the
// acceptance limit. Input files cannot be used as the output destination.
// Images of different compared size return a completed, failed Result.
func Compare(expected, actual string, opts Options) (*Result, error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	expectedPath, err := filepath.Abs(expected)
	if err != nil {
		return nil, ioError(err)
	}
	actualPath, err := filepath.Abs(actual)
	if err != nil {
		return nil, ioError(err)
	}
	a, ac, err := openPNG(expected)
	if err != nil {
		return nil, err
	}
	defer func() { _ = a.Close() }()
	b, bc, err := openPNG(actual)
	if err != nil {
		return nil, err
	}
	defer func() { _ = b.Close() }()
	ea, err := cropArea("--crop-expected", expected, ac, opts.CropExpected)
	if err != nil {
		return nil, err
	}
	aa, err := cropArea("--crop", actual, bc, opts.Crop)
	if err != nil {
		return nil, err
	}
	res := &Result{Expected: expectedPath, Actual: actualPath, Width: ea.Dx(), Height: ea.Dy(),
		TotalPixels: ea.Dx() * ea.Dy(), Threshold: opts.Threshold, MaxDiffRatio: opts.MaxDiffRatio,
		IncludeAA: opts.IncludeAA, Crop: opts.Crop, CropExpected: opts.CropExpected, Ignore: opts.Ignore}
	// Decode before judging sizes so an unreadable PNG is an error, never
	// a completed size mismatch.
	ai, err := decode(a, expected, ea)
	if err != nil {
		return nil, err
	}
	bi, err := decode(b, actual, aa)
	if err != nil {
		return nil, err
	}
	if ea.Dx() != aa.Dx() || ea.Dy() != aa.Dy() {
		res.MismatchedPixels, res.MismatchRatio = res.TotalPixels, 1
		res.SizeMismatch = &SizeMismatch{Expected: [2]int{ea.Dx(), ea.Dy()}, Actual: [2]int{aa.Dx(), aa.Dy()},
			Suggestion: cropSuggestion(ea, aa)}
		return res, nil
	}
	out := ""
	if opts.Out != "" {
		out, err = filepath.Abs(opts.Out)
		if err != nil {
			return nil, ioError(err)
		}
		if err := checkOutput(out, a, b); err != nil {
			return nil, err
		}
	}
	if err := flatten(res, ai, bi, opts); err != nil {
		return nil, err
	}
	// Ignored pixels are compared like any other, so anti-aliasing detection
	// next to them is unchanged, and only then removed from the result.
	ignored, count := ignoreMask(ai.Rect, opts.Ignore)
	res.IgnoredPixels = count
	base := []pixelmatch.Option{pixelmatch.WithThreshold(opts.Threshold), pixelmatch.WithIncludeAA(opts.IncludeAA)}
	mask := image.NewNRGBA(ai.Rect)
	n, err := pixelmatch.Compare(ai, bi, append(base, pixelmatch.WithDiffMask(true), pixelmatch.WithOutput(mask))...)
	if err != nil {
		return nil, figctl.Wrap(figctl.CodeInternal, err, "comparing PNG images: "+err.Error())
	}
	for i, skip := range ignored {
		if skip && mask.Pix[i*4+3] != 0 {
			mask.Pix[i*4+3] = 0
			n--
		}
	}
	res.Bounds, res.Regions = findRegions(mask)
	if out != "" {
		diff := image.NewNRGBA(ai.Rect)
		if _, err := pixelmatch.Compare(ai, bi, append(base, pixelmatch.WithOutput(diff))...); err != nil {
			return nil, figctl.Wrap(figctl.CodeInternal, err, "comparing PNG images: "+err.Error())
		}
		for i, skip := range ignored {
			if skip {
				diff.Pix[i*4], diff.Pix[i*4+1], diff.Pix[i*4+2], diff.Pix[i*4+3] = 200, 200, 200, 255
			}
		}
		if err := writePNG(out, diff); err != nil {
			return nil, ioError(err)
		}
		res.DiffPath = out
	}
	res.MismatchedPixels = n
	if compared := res.TotalPixels - res.IgnoredPixels; compared > 0 {
		res.MismatchRatio = float64(n) / float64(compared)
	}
	res.Passed = res.MismatchRatio <= opts.MaxDiffRatio
	return res, nil
}

// cropArea validates an optional crop against the image size.
func cropArea(flag, path string, cfg image.Config, crop *Rect) (image.Rectangle, error) {
	full := image.Rect(0, 0, cfg.Width, cfg.Height)
	if crop == nil {
		return full, nil
	}
	r := crop.image()
	if !r.In(full) {
		return r, figctl.Newf(figctl.CodeUsage, "%s %s is outside %s (%dx%d)", flag, crop, path, cfg.Width, cfg.Height).
			WithHint("Crop x,y,width,height must lie inside the image.")
	}
	return r, nil
}

// cropSuggestion names the flags that compare the shared top-left area.
func cropSuggestion(expected, actual image.Rectangle) string {
	w, h := min(expected.Dx(), actual.Dx()), min(expected.Dy(), actual.Dy())
	var s string
	if expected.Dx() > w || expected.Dy() > h {
		s = fmt.Sprintf("--crop-expected %d,%d,%d,%d", expected.Min.X, expected.Min.Y, w, h)
	}
	if actual.Dx() > w || actual.Dy() > h {
		if s != "" {
			s += " "
		}
		s += fmt.Sprintf("--crop %d,%d,%d,%d", actual.Min.X, actual.Min.Y, w, h)
	}
	return s
}

// decode reads a PNG and copies the selected area into a tightly packed
// NRGBA image at the origin.
func decode(f *os.File, path string, area image.Rectangle) (*image.NRGBA, error) {
	img, err := png.Decode(f)
	if err != nil {
		return nil, invalidPNG(path, err)
	}
	out := image.NewNRGBA(image.Rect(0, 0, area.Dx(), area.Dy()))
	draw.Draw(out, out.Rect, img, area.Min, draw.Src)
	return out, nil
}

// flatten composites both images over the selected background.
func flatten(res *Result, expected, actual *image.NRGBA, opts Options) error {
	var bg Color
	switch {
	case opts.Background == "":
		res.AlphaMismatch = hasAlpha(expected) != hasAlpha(actual)
		return nil
	case opts.Background != "auto":
		c, err := ParseColor(opts.Background)
		if err != nil {
			return err
		}
		bg, res.BackgroundSource = c, "flag"
	case opts.AuthoredBackground != nil && opts.AuthoredBackground.A > 0:
		bg, res.BackgroundSource = opts.AuthoredBackground.over(white), "manifest"
	default:
		bg, res.BackgroundSource = pixel(actual, 0, 0).over(white), "corner"
	}
	res.Background = bg.Hex()
	for _, img := range []*image.NRGBA{expected, actual} {
		for i := 0; i < len(img.Pix); i += 4 {
			c := Color{img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3]}.over(bg)
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, 255
		}
	}
	return nil
}

func hasAlpha(img *image.NRGBA) bool {
	for i := 3; i < len(img.Pix); i += 4 {
		if img.Pix[i] != 255 {
			return true
		}
	}
	return false
}

// ignoreMask marks the pixels inside any ignored region, clipped to the
// image, and counts them once each.
func ignoreMask(bounds image.Rectangle, ignore []Rect) ([]bool, int) {
	if len(ignore) == 0 {
		return nil, 0
	}
	marked := make([]bool, bounds.Dx()*bounds.Dy())
	count := 0
	for _, r := range ignore {
		area := r.image().Intersect(bounds)
		for y := area.Min.Y; y < area.Max.Y; y++ {
			for x := area.Min.X; x < area.Max.X; x++ {
				if i := y*bounds.Dx() + x; !marked[i] {
					marked[i] = true
					count++
				}
			}
		}
	}
	return marked, count
}

func openPNG(path string) (*os.File, image.Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, image.Config{}, ioError(err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, image.Config{}, ioError(err)
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, image.Config{}, figctl.Newf(figctl.CodeUsage, "%s is not a regular PNG file", path)
	}
	cfg, err := png.DecodeConfig(f)
	if err != nil {
		_ = f.Close()
		return nil, cfg, invalidPNG(path, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxPixels/cfg.Height {
		_ = f.Close()
		return nil, cfg, figctl.Newf(figctl.CodeUsage, "%s exceeds the %d pixel limit", path, MaxPixels).WithHint("Capture a smaller region or reduce the render scale.")
	}
	if _, err := f.Seek(0, 0); err != nil {
		_ = f.Close()
		return nil, cfg, ioError(err)
	}
	return f, cfg, nil
}

func invalidPNG(path string, err error) error {
	return figctl.Wrap(figctl.CodeUsage, err, fmt.Sprintf("invalid PNG %s: %v", path, err))
}

func ioError(err error) error {
	code := figctl.CodeImageIO
	if os.IsNotExist(err) {
		code = figctl.CodeNotFound
	}
	return figctl.Wrap(code, err, err.Error())
}

func checkOutput(path string, inputs ...*os.File) error {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return ioError(err)
	}
	if !info.Mode().IsRegular() {
		return figctl.Newf(figctl.CodeUsage, "output %s is not a regular file", path)
	}
	for _, input := range inputs {
		src, err := input.Stat()
		if err != nil {
			return ioError(err)
		}
		if os.SameFile(info, src) {
			return figctl.New(figctl.CodeUsage, "diff output must not overwrite either input image")
		}
	}
	return nil
}

func writePNG(path string, img image.Image) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".figctl-diff-*.png")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
