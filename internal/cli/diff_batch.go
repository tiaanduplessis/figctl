package cli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/tiaanduplessis/figctl/internal/figctl"
	"github.com/tiaanduplessis/figctl/internal/imagediff"
)

// diffBatchItem is one compared pair, named by its path relative to both directories.
type diffBatchItem struct {
	Name string `json:"name" jsonschema:"description=Path relative to both directories, with forward slashes."`
	imagediff.Result
}

// diffBatchFailure is a path that could not be compared.
type diffBatchFailure struct {
	Name   string      `json:"name"`
	Reason string      `json:"reason" jsonschema:"enum=missing-expected,enum=missing-actual,enum=error"`
	Error  string      `json:"error"`
	Code   figctl.Code `json:"code,omitempty"`
}

// diffSummary counts the outcome of a batch. pairs counts paths present on
// both sides and equals passed + failed + errors.
type diffSummary struct {
	Pairs           int `json:"pairs"`
	Passed          int `json:"passed"`
	Failed          int `json:"failed" jsonschema:"description=Completed comparisons that did not pass, including size mismatches."`
	SizeMismatches  int `json:"sizeMismatches"`
	MissingExpected int `json:"missingExpected" jsonschema:"description=PNGs only in the actual directory."`
	MissingActual   int `json:"missingActual" jsonschema:"description=PNGs only in the expected directory."`
	Errors          int `json:"errors" jsonschema:"description=Pairs that could not be compared, such as unreadable PNGs."`
}

func (s diffSummary) String() string {
	out := fmt.Sprintf("%d pairs: %d passed, %d failed", s.Pairs, s.Passed, s.Failed)
	if s.SizeMismatches > 0 {
		out += fmt.Sprintf(" (%d size mismatch)", s.SizeMismatches)
	}
	for _, c := range []struct {
		n    int
		what string
	}{{s.Errors, "unreadable"}, {s.MissingExpected, "missing expected"}, {s.MissingActual, "missing actual"}} {
		if c.n > 0 {
			out += fmt.Sprintf(", %d %s", c.n, c.what)
		}
	}
	return out
}

// diffBatchData is the payload of diff.batch.
type diffBatchData struct {
	ExpectedDir string             `json:"expectedDir"`
	ActualDir   string             `json:"actualDir"`
	OutDir      string             `json:"outDir,omitempty"`
	Summary     diffSummary        `json:"summary"`
	Items       []diffBatchItem    `json:"items"`
	Failures    []diffBatchFailure `json:"failures"`
}

// Columns implements output.Tabular: one row per path, completed or not.
func (d diffBatchData) Columns() []string {
	return []string{"name", "passed", "mismatchedPixels", "mismatchRatio", "bounds", "note"}
}

// Rows implements output.Tabular.
func (d diffBatchData) Rows() [][]string {
	rows := make([][]string, 0, len(d.Items)+len(d.Failures))
	for _, it := range d.Items {
		rows = append(rows, []string{it.Name, strconv.FormatBool(it.Passed), strconv.Itoa(it.MismatchedPixels),
			strconv.FormatFloat(it.MismatchRatio, 'g', 4, 64), formatBounds(it.Bounds), diffNote(&it.Result)})
	}
	for _, f := range d.Failures {
		note := strings.ReplaceAll(f.Reason, "-", " ")
		if f.Reason == "error" {
			note = f.Error
		}
		rows = append(rows, []string{f.Name, "false", "", "", "", note})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i][0] < rows[j][0] })
	return rows
}

// isBatch reports whether both inputs are directories. Mixing a directory
// and a file is a usage error; anything else is left to the PNG comparison.
func isBatch(expected, actual string) (bool, error) {
	a, errA := os.Stat(expected)
	b, errB := os.Stat(actual)
	aDir, bDir := errA == nil && a.IsDir(), errB == nil && b.IsDir()
	if aDir != bDir && errA == nil && errB == nil {
		return false, usageErr("diff needs two PNG files or two directories", "Pass expected and actual as both files or both directories.")
	}
	return aDir && bDir, nil
}

func runDiffBatch(ctx *Context, expectedDir, actualDir string, opts imagediff.Options) error {
	expectedAbs, err := filepath.Abs(expectedDir)
	if err != nil {
		return figctl.Wrap(figctl.CodeImageIO, err, err.Error())
	}
	actualAbs, err := filepath.Abs(actualDir)
	if err != nil {
		return figctl.Wrap(figctl.CodeImageIO, err, err.Error())
	}
	outDir := ""
	if opts.Out != "" {
		if outDir, err = batchOutDir(opts.Out, expectedAbs, actualAbs); err != nil {
			return err
		}
	}
	expected, err := listPNGs(resolveExisting(expectedAbs))
	if err != nil {
		return err
	}
	actual, err := listPNGs(resolveExisting(actualAbs))
	if err != nil {
		return err
	}
	if len(expected) == 0 && len(actual) == 0 {
		return usageErr("no PNG files found in either directory", "Pass directories that contain .png screenshots, paired by relative path.")
	}
	names := map[string]bool{}
	for n := range expected {
		names[n] = true
	}
	for n := range actual {
		names[n] = true
	}
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)

	data := diffBatchData{ExpectedDir: expectedAbs, ActualDir: actualAbs, OutDir: outDir,
		Items: []diffBatchItem{}, Failures: []diffBatchFailure{}}
	alpha := false
	for _, name := range sorted {
		e, eok := expected[name]
		a, aok := actual[name]
		switch {
		case !eok:
			data.Summary.MissingExpected++
			data.Failures = append(data.Failures, diffBatchFailure{Name: name, Reason: "missing-expected", Error: "only in " + actualAbs})
			continue
		case !aok:
			data.Summary.MissingActual++
			data.Failures = append(data.Failures, diffBatchFailure{Name: name, Reason: "missing-actual", Error: "only in " + expectedAbs})
			continue
		}
		data.Summary.Pairs++
		pairOpts := opts
		var res *imagediff.Result
		var err error
		if outDir != "" {
			pairOpts.Out = filepath.Join(outDir, filepath.FromSlash(name))
			err = prepareDiffPath(pairOpts.Out, expectedAbs, actualAbs)
		}
		if err == nil {
			res, err = imagediff.Compare(e, a, pairOpts)
		}
		if err != nil {
			fe := figctl.From(err)
			data.Summary.Errors++
			data.Failures = append(data.Failures, diffBatchFailure{Name: name, Reason: "error", Error: fe.Message, Code: fe.Code})
			continue
		}
		switch {
		case res.Passed:
			data.Summary.Passed++
		case res.SizeMismatch != nil:
			data.Summary.Failed++
			data.Summary.SizeMismatches++
		default:
			data.Summary.Failed++
		}
		alpha = alpha || res.AlphaMismatch
		data.Items = append(data.Items, diffBatchItem{Name: name, Result: *res})
	}

	env := ctx.Envelope(data)
	env.Command = "diff.batch"
	env.AddHint(data.Summary.String() + ".")
	if alpha {
		env.AddHint(alphaHint)
	}
	if data.Summary.SizeMismatches > 0 {
		env.AddHint("Size mismatches compare no pixels; each note names the --crop or --crop-expected flags that compare the shared area.")
	}
	if outDir != "" && len(data.Items) > data.Summary.SizeMismatches {
		env.AddHint("Visual diffs of compared pairs mirror the input paths under " + outDir + " (see each diffPath); read them with your image/vision tool.")
	}
	s := data.Summary
	if n := s.Errors + s.MissingExpected + s.MissingActual; n > 0 {
		return ctx.PrintPartial(env, figctl.Newf(figctl.CodePartial, "%d of %d paths could not be compared; %s", n, len(sorted), s).
			WithHint("Completed pairs are in data.items; see data.failures for the rest."))
	}
	if s.Failed > 0 {
		return ctx.PrintPartial(env, figctl.Newf(figctl.CodeImageMismatch, "%d of %d pairs did not pass; %s", s.Failed, s.Pairs, s).
			WithHint("Size mismatches name a crop in their note; other failures have a diffPath when --out is set, and bounds and regions locate the changes."))
	}
	return ctx.Printer.Print(env)
}

// prepareDiffPath checks that one diff PNG, with symlinks resolved, does
// not lead into either input directory, then creates its parent.
func prepareDiffPath(path string, inputs ...string) error {
	for _, in := range inputs {
		if within(in, path) {
			return usageErr("diff output "+path+" leads into an input directory", "Choose a diff directory outside both input directories.")
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return figctl.Wrap(figctl.CodeImageIO, err, "creating diff directory: "+err.Error())
	}
	return nil
}

// within reports whether path is dir or inside it. It compares the existing
// ancestors of path with dir by file identity, so symlinks and
// case-insensitive spellings cannot hide containment.
func within(dir, path string) bool {
	target, err := os.Stat(dir)
	if err != nil {
		return false
	}
	for p := resolveExisting(path); ; p = filepath.Dir(p) {
		if info, err := os.Stat(p); err == nil && os.SameFile(target, info) {
			return true
		}
		if filepath.Dir(p) == p {
			return false
		}
	}
}

// listPNGs maps slash-separated relative paths to absolute paths for every
// .png file under dir.
func listPNGs(dir string) (map[string]string, error) {
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.EqualFold(filepath.Ext(path), ".png") {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = path
		return nil
	})
	if err != nil {
		return nil, figctl.Wrap(figctl.CodeImageIO, err, "listing "+dir+": "+err.Error())
	}
	return files, nil
}

// batchOutDir creates the diff directory after checking that it is not
// inside either input directory, where diffs would overwrite inputs or be
// picked up as inputs by the next run.
func batchOutDir(out string, inputs ...string) (string, error) {
	abs, err := filepath.Abs(out)
	if err != nil {
		return "", figctl.Wrap(figctl.CodeImageIO, err, err.Error())
	}
	for _, in := range inputs {
		if within(in, abs) || within(abs, in) {
			return "", usageErr("--out must not contain or be inside an input directory", "Choose a diff directory outside both input directories.")
		}
	}
	if err := os.MkdirAll(abs, 0o750); err != nil {
		return "", figctl.Wrap(figctl.CodeImageIO, err, "creating --out directory: "+err.Error())
	}
	return abs, nil
}

// resolveExisting resolves symlinks in the longest existing prefix of an
// absolute path.
func resolveExisting(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(resolveExisting(parent), filepath.Base(path))
}
