package cli

import (
	"fmt"
	"math"
	"os"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/tiaanduplessis/figctl/internal/figctl"
	"github.com/tiaanduplessis/figctl/internal/imagediff"
)

type diffData struct {
	imagediff.Result
	Reference *diffReference `json:"reference,omitempty"`
}

func (d diffData) Columns() []string {
	return []string{"passed", "dimensions", "mismatchedPixels", "totalPixels", "mismatchRatio", "diffPath", "bounds", "note"}
}

func (d diffData) Rows() [][]string {
	return [][]string{{strconv.FormatBool(d.Passed), fmt.Sprintf("%dx%d", d.Width, d.Height),
		strconv.Itoa(d.MismatchedPixels), strconv.Itoa(d.TotalPixels), strconv.FormatFloat(d.MismatchRatio, 'g', -1, 64), d.DiffPath,
		formatBounds(d.Bounds), diffNote(&d.Result)}}
}

func formatBounds(r *imagediff.Rect) string {
	if r == nil {
		return ""
	}
	return r.String()
}

// diffNote explains a result in one line for table and plain output.
func diffNote(r *imagediff.Result) string {
	if m := r.SizeMismatch; m != nil {
		return fmt.Sprintf("size %dx%d vs %dx%d; retry with %s", m.Expected[0], m.Expected[1], m.Actual[0], m.Actual[1], m.Suggestion)
	}
	if r.AlphaMismatch {
		return "one side transparent; try --background auto"
	}
	if len(r.Regions) > 1 {
		return fmt.Sprintf("%d regions", len(r.Regions))
	}
	return ""
}

const alphaHint = "One image is transparent and the other is opaque, so transparency is compared over a checkerboard. Pass --background auto to flatten both onto the same color."

// diffHints are the envelope hints for one comparison.
func diffHints(r *imagediff.Result) []string {
	var hints []string
	if r.AlphaMismatch {
		hints = append(hints, alphaHint)
	}
	if m := r.SizeMismatch; m != nil {
		hints = append(hints, fmt.Sprintf("Sizes differ (expected %dx%d, actual %dx%d), so no pixels were compared. Retry with %s, or recapture at matching size and scale.",
			m.Expected[0], m.Expected[1], m.Actual[0], m.Actual[1], m.Suggestion))
	}
	if r.Bounds != nil && !r.Passed {
		hints = append(hints, fmt.Sprintf("Mismatched pixels lie inside %s (x,y,width,height). Pass that to --ignore only if the region is expected to change, such as a timer.", r.Bounds))
	}
	if r.DiffPath != "" {
		hints = append(hints, "Read the visual diff with your image/vision tool: "+r.DiffPath)
	}
	return hints
}

var diffCmd = &cobra.Command{
	Use:     "diff [expected] <actual>",
	Aliases: []string{"compare"},
	Short:   "Compare local PNG screenshots or directories of them, and optionally write visual diffs",
	Long: `Compare two local PNGs, or two directories of PNGs, without credentials or
network requests. Use --manifest render.json (or a node context JSON envelope)
to select the expected PNG without guessing its filename. Pass --node for a
multi-node manifest; only the actual PNG argument is needed in this mode.
Comparison results retain the reference file version, node, and capture geometry.

Batch mode: when both arguments are directories, PNGs are paired by relative
path and each pair is compared with the same flags. The command is diff.batch
(figctl schema diff.batch). --out names a directory, created if needed, that
receives one diff PNG per pair at the same relative path; it must not be inside
either input directory nor contain one. -o plain prints one line per path:
name, passed, mismatchedPixels, mismatchRatio, bounds, note.

No resizing is applied. When the compared sizes differ, the result is still a
completed comparison with passed false, sizeMismatch {expected, actual} and a
suggested crop; width, height, and totalPixels then describe the expected image,
mismatchedPixels equals totalPixels, and mismatchRatio is 1. --crop x,y,w,h
selects a region of the actual image and --crop-expected of the expected image.
Each input is limited to 16 million pixels. Match viewport, crop, fonts, content,
and capture scale. Render defaults to 2x; use --scale 1 for a 1x screenshot.

--threshold controls per-pixel color tolerance (0 is most sensitive).
--max-diff-ratio is the accepted fraction of mismatched pixels (0.01 = 1%).
Detected anti-aliasing differences are ignored unless --include-aa is set.
bounds is the box around every mismatched pixel and regions lists up to 8
separate clusters, largest first. --ignore x,y,w,h (repeatable) never counts a
region, such as a timer; the ratio then excludes ignored pixels. bounds,
regions, and --ignore use the compared, post-crop coordinates, in the same
x,y,w,h form.

Transparency is compared over a checkerboard by default, so a transparent
render never matches an opaque capture by accident. --background flattens both
images over a hex color first; --background auto uses the authored background
from --manifest when it is not transparent, otherwise the actual image's
top-left pixel (over white when that pixel is transparent). The ratio measures
pixel mismatch, not design quality.

Exit 0 when every comparison passes; exit 7 when one exceeds --max-diff-ratio
or sizes differ. Both return the same data envelope, including passed. In batch
mode, exit 6 when a PNG is missing on one side or cannot be read; data still
holds every completed pair. Invalid inputs exit 2, missing paths exit 4, and
other file I/O failures exit 1. --out writes a PNG on pass or fail, replacing
an existing output but never an input. For one pair its parent directory must
exist. Red marks mismatches, yellow marks ignored anti-aliasing, grey marks
--ignore regions, and unchanged areas are faded. A size mismatch writes no diff
PNG and has no diffPath. Without --out, only the comparison result is produced.`,
	Example: `  figctl diff design.png implementation.png --out diff.png --max-diff-ratio 0.01 --json
  figctl diff base/ branch/ --out diffs/ -o plain
  figctl diff --manifest render.json --node 2:2 implementation.png --background auto --out diff.png
  figctl diff before.png after.png --crop 0,0,764,282 --ignore 640,24,96,32`,
}

func init() {
	var opts imagediff.Options
	var manifest, nodeID, crop, cropExpected string
	var ignore []string
	f := diffCmd.Flags()
	f.StringVar(&manifest, "manifest", "", "JSON envelope from render or node context supplying the expected PNG")
	f.StringVar(&nodeID, "node", "", "node id to select from --manifest")
	diffCmd.Args = func(cmd *cobra.Command, args []string) error {
		if cmd.Flags().Changed("manifest") {
			return cobra.ExactArgs(1)(cmd, args)
		}
		return cobra.ExactArgs(2)(cmd, args)
	}
	f.StringVar(&opts.Out, "out", "", "destination PNG path, or a directory in batch mode (optional)")
	f.Float64Var(&opts.Threshold, "threshold", 0.1, "per-pixel color tolerance between 0 and 1")
	f.Float64Var(&opts.MaxDiffRatio, "max-diff-ratio", 0, "allowed mismatch fraction between 0 and 1 (0.01 = 1%)")
	f.BoolVar(&opts.IncludeAA, "include-aa", false, "count detected anti-aliasing differences")
	f.StringVar(&crop, "crop", "", "compare only x,y,w,h of the actual image")
	f.StringVar(&cropExpected, "crop-expected", "", "compare only x,y,w,h of the expected image")
	f.StringArrayVar(&ignore, "ignore", nil, "never count mismatches inside x,y,w,h (repeatable)")
	f.StringVar(&opts.Background, "background", "", "flatten both images over a hex color, or auto (default: checkerboard)")
	diffCmd.RunE = run(func(ctx *Context, _ *cobra.Command, args []string) error {
		opts.Crop, opts.CropExpected, opts.Ignore, opts.AuthoredBackground = nil, nil, nil, nil
		if f.Changed("out") && opts.Out == "" {
			return figctl.New(figctl.CodeUsage, "--out must name a PNG file")
		}
		for _, c := range []struct {
			flag  string
			value string
			dst   **imagediff.Rect
		}{{"crop", crop, &opts.Crop}, {"crop-expected", cropExpected, &opts.CropExpected}} {
			if f.Changed(c.flag) {
				r, err := imagediff.ParseRect(c.flag, c.value)
				if err != nil {
					return err
				}
				*c.dst = &r
			}
		}
		for _, v := range ignore {
			r, err := imagediff.ParseRect("ignore", v)
			if err != nil {
				return err
			}
			opts.Ignore = append(opts.Ignore, r)
		}
		if err := opts.Validate(); err != nil {
			return err
		}
		expected, actual := args[0], args[len(args)-1]
		var reference *diffReference
		if f.Changed("manifest") {
			if manifest == "" {
				return usageErr("--manifest must name a JSON file", "Save stdout from render --json or node context --json.")
			}
			if nodeID != "" {
				var err error
				nodeID, err = parseNodeArg(nodeID)
				if err != nil {
					return err
				}
			}
			var err error
			expected, reference, err = readDiffReference(manifest, nodeID)
			if err != nil {
				return err
			}
			if bg := reference.Background; bg != nil {
				opts.AuthoredBackground = &imagediff.Color{R: unit8(bg.R), G: unit8(bg.G), B: unit8(bg.B), A: unit8(bg.A)}
			}
		} else if f.Changed("node") {
			return usageErr("--node needs --manifest", "Use two PNG paths, or --manifest render.json --node <id> actual.png.")
		}
		if batch, err := isBatch(expected, actual); err != nil {
			return err
		} else if batch {
			if reference != nil {
				return usageErr("--manifest compares one PNG, not a directory", "Pass an actual PNG path, or two directories without --manifest.")
			}
			return runDiffBatch(ctx, expected, actual, opts)
		}
		if reference != nil && opts.Out != "" {
			sourceInfo, err := os.Stat(reference.Manifest)
			if err != nil {
				return figctl.Wrap(figctl.CodeImageIO, err, "checking manifest input: "+err.Error())
			}
			if destinationInfo, err := os.Stat(opts.Out); err == nil && os.SameFile(sourceInfo, destinationInfo) {
				return usageErr("diff output must not overwrite the manifest input", "Choose a separate --out PNG path.")
			}
		}
		result, err := imagediff.Compare(expected, actual, opts)
		if err != nil {
			return err
		}
		env := ctx.Envelope(diffData{Result: *result, Reference: reference})
		for _, h := range diffHints(result) {
			env.AddHint(h)
		}
		if result.SizeMismatch != nil {
			return ctx.PrintPartial(env, figctl.Newf(figctl.CodeImageMismatch, "image sizes differ: expected %dx%d, actual %dx%d",
				result.SizeMismatch.Expected[0], result.SizeMismatch.Expected[1], result.SizeMismatch.Actual[0], result.SizeMismatch.Actual[1]).
				WithHint("Retry with %s, or recapture at matching size and scale.", result.SizeMismatch.Suggestion))
		}
		if !result.Passed {
			return ctx.PrintPartial(env, figctl.Newf(figctl.CodeImageMismatch, "image mismatch ratio %g exceeds the allowed %g", result.MismatchRatio, result.MaxDiffRatio))
		}
		return ctx.Printer.Print(env)
	})
	rootCmd.AddCommand(diffCmd)
}

// unit8 converts a 0-1 color channel to 0-255.
func unit8(v float64) uint8 {
	return uint8(math.Round(math.Max(0, math.Min(1, v)) * 255))
}
