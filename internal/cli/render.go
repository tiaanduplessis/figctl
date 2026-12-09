package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/tiaanduplessis/figctl/internal/assets"
	"github.com/tiaanduplessis/figctl/internal/figctl"
	"github.com/tiaanduplessis/figctl/internal/figma"
	"github.com/tiaanduplessis/figctl/internal/output"
)

// renderFailure is one node that produced no file.
type renderFailure struct {
	NodeID string `json:"nodeId"`
	Name   string `json:"name,omitempty"`
	Error  string `json:"error"`
}

// renderData is the manifest printed by render.
type renderData struct {
	OutDir   string          `json:"outDir"`
	Items    []assets.Result `json:"items"`
	Failures []renderFailure `json:"failures"`
	Requests int             `json:"requests"`
}

func (d renderData) Columns() []string {
	return []string{"nodeId", "name", "format", "scale", "path", "bytes", "cached", "error"}
}

func (d renderData) Rows() [][]string {
	rows := make([][]string, 0, len(d.Items))
	for _, r := range d.Items {
		rows = append(rows, resultRow(r))
	}
	return rows
}

func resultRow(r assets.Result) []string {
	path := r.Path
	if r.Error != "" {
		path = ""
	}
	return []string{r.NodeID, r.Name, r.Format, strconv.FormatFloat(r.Scale, 'f', -1, 64), path, strconv.FormatInt(r.Bytes, 10), yesNo(r.Cached), r.Error}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return ""
}

var renderCmd = &cobra.Command{
	Use:   "render <ref>",
	Short: "Render nodes to PNG, JPG, SVG, or PDF files",
	Long: `Render one or more nodes to image files and print a manifest of the paths.
Nodes sharing a format and scale are rendered in one API request, and every
render is cached by node, format, scale, and file version, so repeating a
render of an unchanged file costs no image requests.

A node-id in the ref URL is used when no --node is given. Nodes Figma cannot
render (hidden, empty) are reported per node; the good files are kept and
the command exits 6 (PARTIAL).

--out is a directory, unless it ends in the format's extension (.png, .jpg,
.svg, .pdf) and one node is rendered: then that exact file is written.

--width or --height sets the scale from the node's rendered size, so the
image comes out that many pixels wide or tall. Each node then gets its own
scale and its own images request; data.items[].pixelWidth reports the size
Figma returned.`,
	Example: `  figctl render KEY --node 2:2
  figctl render KEY --node 2:2 --width 390 --out ./login.png
  figctl render "https://www.figma.com/design/KEY/App?node-id=2-2" --scale 1 --out ./design
  figctl render KEY --node 2:9 -f svg --svg-outline-text --name-by id`,
	Args: cobra.MaximumNArgs(1),
}

func init() {
	var nodes []string
	var format, outDir, nameBy string
	var scale float64
	var concurrency, width, height int
	var svgOutlineText, svgIncludeID, svgIncludeNodeID, noSVGSimplifyStroke, noContentsOnly, absoluteBounds bool
	f := renderCmd.Flags()
	f.StringArrayVar(&nodes, "node", nil, "node id (1:2, 1-2, or a URL with node-id); repeatable or comma-separated")
	f.StringVarP(&format, "format", "f", "png", "png, jpg, svg, or pdf")
	f.Float64Var(&scale, "scale", 0, "render scale between 0.01 and 4 (default 2 for png and jpg, 1 for svg and pdf)")
	f.StringVar(&outDir, "out", "", "output directory, or a file path ending in the format's extension for one node (default ./.figctl/<fileKey>/renders)")
	f.IntVar(&width, "width", 0, "render at this pixel width, computing the scale from the node's size")
	f.IntVar(&height, "height", 0, "render at this pixel height, computing the scale from the node's size")
	f.StringVar(&nameBy, "name-by", assets.NameByName, "file naming: name (slug of the node name) or id")
	f.IntVar(&concurrency, "concurrency", assets.DefaultConcurrency, "maximum simultaneous downloads")
	f.BoolVar(&svgOutlineText, "svg-outline-text", false, "svg: render text as outlines")
	f.BoolVar(&svgIncludeID, "svg-include-id", false, "svg: include id attributes for every element")
	f.BoolVar(&svgIncludeNodeID, "svg-include-node-id", false, "svg: include data-node-id attributes")
	f.BoolVar(&noSVGSimplifyStroke, "no-svg-simplify-stroke", false, "svg: keep strokes as strokes instead of simplifying them")
	f.BoolVar(&noContentsOnly, "no-contents-only", false, "include overlapping content from other nodes")
	f.BoolVar(&absoluteBounds, "absolute-bounds", false, "use the full node dimensions regardless of cropping")
	renderCmd.RunE = run(func(ctx *Context, cmd *cobra.Command, args []string) error {
		session, err := ctx.Session()
		if err != nil {
			return err
		}
		r, err := session.Ref(refArg(args))
		if err != nil {
			return err
		}
		ids, err := parseNodeFlags(nodes, r)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return figctl.New(figctl.CodeUsage, "render needs at least one node").
				WithHint("Pass --node <id> or a Figma URL containing node-id. Find ids with figctl file tree %s.", r.FileKey)
		}
		format = strings.ToLower(format)
		if err := assets.ValidateFormat(format); err != nil {
			return err
		}
		fit, err := fitFlags(cmd.Flags(), width, height)
		if err != nil {
			return err
		}
		if scale == 0 {
			scale = assets.DefaultScale(format)
		}
		if err := assets.ValidateScale(scale); err != nil {
			return err
		}
		if err := validateNameBy(nameBy); err != nil {
			return err
		}
		outFile, err := renderOutFile(outDir, format)
		if err != nil {
			return err
		}
		if outFile != "" && len(ids) > 1 {
			return figctl.Newf(figctl.CodeUsage, "--out %s names one file, but %d nodes were given", outDir, len(ids)).
				WithHint("Pass a directory to --out (for example --out ./renders) to write one file per node, or render one node per file.")
		}
		dir, err := outputDir(outDir, r.FileKey, "renders")
		if err != nil {
			return err
		}
		if outFile != "" {
			dir = filepath.Dir(outFile)
		}
		rctx, cancel := session.Context()
		defer cancel()
		found, version, missing, err := lookupNodes(rctx, session, r.FileKey, ids)
		if err != nil {
			return err
		}
		req := assets.RenderRequest{
			OutDir:      dir,
			OutFile:     outFile,
			NameBy:      nameBy,
			Concurrency: concurrency,
			SVG: assets.SVGOptions{
				OutlineText:   flagBool(cmd.Flags(), "svg-outline-text", svgOutlineText),
				IncludeID:     flagBool(cmd.Flags(), "svg-include-id", svgIncludeID),
				IncludeNodeID: flagBool(cmd.Flags(), "svg-include-node-id", svgIncludeNodeID),
			},
		}
		if noSVGSimplifyStroke {
			req.SVG.SimplifyStroke = boolPtr(false)
		}
		if noContentsOnly {
			req.ContentsOnly = boolPtr(false)
		}
		if absoluteBounds {
			req.UseAbsoluteBounds = boolPtr(true)
		}
		for _, id := range ids {
			if node, ok := found[id]; ok {
				item := assets.Item{NodeID: id, Name: node.Name, Format: format, Scale: scale, Bounds: node.AbsoluteBoundingBox, RenderBounds: node.AbsoluteRenderBounds, Background: node.BackgroundColor}
				if fit.set() {
					if item.Scale, err = fit.scale(node, absoluteBounds); err != nil {
						return err
					}
					item.Suffix = fit.suffix()
				}
				req.Items = append(req.Items, item)
			}
		}
		out, err := assets.Render(rctx, session.Client, session.Cache, r.FileKey, version, req)
		if err != nil {
			return err
		}
		data := renderData{OutDir: dir, Items: []assets.Result{}, Failures: []renderFailure{}, Requests: out.Requests}
		next := 0
		for _, id := range ids {
			if msg, isMissing := missing[id]; isMissing {
				data.Items = append(data.Items, assets.Result{NodeID: id, Format: format, Scale: scale, Error: msg})
				data.Failures = append(data.Failures, renderFailure{NodeID: id, Error: msg})
				continue
			}
			res := out.Items[next]
			next++
			data.Items = append(data.Items, res)
			if res.Error != "" {
				data.Failures = append(data.Failures, renderFailure{NodeID: res.NodeID, Name: res.Name, Error: res.Error})
			}
		}
		env := ctx.Envelope(data)
		var paths []string
		for _, res := range data.Items {
			if res.Error == "" {
				paths = append(paths, res.Path)
			}
		}
		if len(paths) > 0 {
			switch format {
			case "png", "jpg":
				env.AddHint("Read the PNG with your image/vision tool to see the design: " + strings.Join(paths, ", "))
			default:
				env.AddHint("Files written: " + strings.Join(paths, ", "))
			}
		}
		if fit.set() {
			for _, res := range data.Items {
				if got := fit.pixels(res); got > 0 && got != fit.target() {
					env.AddHint(fmt.Sprintf("Figma rounded %s to %dpx, not %dpx; adjust --%s by the difference if you need an exact match.", res.NodeID, got, fit.target(), fit.flag()))
				}
			}
		}
		if out.Cached > 0 {
			env.AddHint(fmt.Sprintf("%d of %d files came from the render cache; pass --refresh to re-render.", out.Cached, len(paths)))
		}
		return finishWithFailures(ctx, env, "render", len(data.Failures), len(ids), failureDetails(data.Failures))
	})
	rootCmd.AddCommand(renderCmd)
}

// fitSize is a --width or --height target.
type fitSize struct {
	width, height int
}

// fitFlags validates --width and --height against each other and --scale.
func fitFlags(fs *pflag.FlagSet, width, height int) (fitSize, error) {
	set := 0
	for _, name := range []string{"scale", "width", "height"} {
		if fs.Changed(name) {
			set++
		}
	}
	if set > 1 {
		return fitSize{}, figctl.New(figctl.CodeUsage, "--scale, --width, and --height exclude each other").
			WithHint("Pass one of them: --width or --height computes the scale from the node's size.")
	}
	if (fs.Changed("width") && width <= 0) || (fs.Changed("height") && height <= 0) {
		return fitSize{}, figctl.New(figctl.CodeUsage, "--width and --height must be positive pixel sizes").
			WithHint("Pass the target size in pixels, for example --width 390.")
	}
	return fitSize{width: width, height: height}, nil
}

func (f fitSize) set() bool { return f.width > 0 || f.height > 0 }

func (f fitSize) flag() string {
	if f.width > 0 {
		return "width"
	}
	return "height"
}

func (f fitSize) target() int {
	if f.width > 0 {
		return f.width
	}
	return f.height
}

func (f fitSize) suffix() string {
	return "@" + strconv.Itoa(f.target()) + f.flag()[:1]
}

func (f fitSize) pixels(res assets.Result) int {
	if f.width > 0 {
		return res.PixelWidth
	}
	return res.PixelHeight
}

// scale returns the render scale that makes the node the target size. Figma
// renders the node's render bounds (which include effects and exclude
// clipped space) unless --absolute-bounds asks for its layout box.
func (f fitSize) scale(node *figma.Node, absolute bool) (float64, error) {
	box := node.AbsoluteRenderBounds
	if absolute || box == nil || box.Width <= 0 || box.Height <= 0 {
		box = node.AbsoluteBoundingBox
	}
	if box == nil || box.Width <= 0 || box.Height <= 0 {
		return 0, figctl.Newf(figctl.CodeUsage, "node %s has no size to fit --%s to", node.ID, f.flag()).
			WithHint("Pass --scale instead.")
	}
	size, dim := box.Width, "wide"
	if f.height > 0 {
		size, dim = box.Height, "tall"
	}
	scale := float64(f.target()) / size
	if assets.ValidateScale(scale) != nil {
		return 0, figctl.Newf(figctl.CodeUsage, "--%s %d needs scale %s for node %s, which is %spx %s",
			f.flag(), f.target(), strconv.FormatFloat(scale, 'f', 2, 64), node.ID, strconv.FormatFloat(size, 'f', -1, 64), dim).
			WithHint("Figma renders at scales between 0.01 and 4, so this node can be %dpx to %dpx %s.",
				int(math.Ceil(size*0.01)), int(math.Floor(size*4)), dim)
	}
	return scale, nil
}

// renderOutFile returns the absolute file path when --out names one file:
// it ends in an image extension and is not an existing directory. An
// extension that disagrees with --format is a usage error.
func renderOutFile(out, format string) (string, error) {
	ext := strings.ToLower(filepath.Ext(out))
	extFormat := strings.TrimPrefix(ext, ".")
	if extFormat == "jpeg" {
		extFormat = "jpg"
	}
	if assets.ValidateFormat(extFormat) != nil || ext == "" {
		return "", nil
	}
	if info, err := os.Stat(out); err == nil && info.IsDir() {
		return "", nil
	}
	if extFormat != assets.Extension(format) {
		return "", figctl.Newf(figctl.CodeUsage, "--out %s ends in %s, but --format is %s", out, ext, format).
			WithHint("Pass -f %s to render %s, or end --out in .%s.", extFormat, ext, assets.Extension(format))
	}
	abs, err := filepath.Abs(out)
	if err != nil {
		return "", figctl.Wrap(figctl.CodeInternal, err, "resolving output file: "+err.Error())
	}
	return abs, nil
}

func validateNameBy(v string) error {
	if v != assets.NameByName && v != assets.NameByID {
		return figctl.Newf(figctl.CodeUsage, "invalid --name-by %q", v).WithHint("Use name or id.")
	}
	return nil
}

func boolPtr(b bool) *bool { return &b }

// flagBool returns a pointer to value when the flag was set explicitly,
// so Figma's default applies otherwise.
func flagBool(fs *pflag.FlagSet, name string, value bool) *bool {
	if fs.Changed(name) {
		return &value
	}
	return nil
}

// outputDir resolves the output directory flag to an absolute path,
// defaulting to ./.figctl/<fileKey>/<kind>.
func outputDir(flag, fileKey, kind string) (string, error) {
	dir := flag
	if dir == "" {
		dir = filepath.Join(".figctl", fileKey, kind)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", figctl.Wrap(figctl.CodeInternal, err, "resolving output directory: "+err.Error())
	}
	return abs, nil
}

// lookupNodes resolves node ids to their nodes (without children) from
// the cached document. Missing ids map to an error message.
func lookupNodes(ctx context.Context, session *Session, key string, ids []string) (map[string]*figma.Node, string, map[string]string, error) {
	resp, err := session.Nodes(ctx, key, ids, figma.NodesOptions{Depth: 1})
	if err != nil {
		return nil, "", nil, err
	}
	found := map[string]*figma.Node{}
	missing := map[string]string{}
	for _, id := range ids {
		entry := resp.Nodes[id]
		if entry == nil || entry.Document == nil {
			missing[id] = "node " + id + " not found in file " + key + "; check the id with figctl file tree"
			continue
		}
		found[id] = entry.Document
	}
	return found, resp.Version, missing, nil
}

// subtrees returns the full subtrees of the given ids, or the whole
// document when none are given, along with the file version.
func subtrees(ctx context.Context, session *Session, key string, ids []string, maxFileMB int) ([]*figma.Node, string, error) {
	if len(ids) == 0 {
		file, err := session.File(ctx, key)
		if errors.Is(err, errTooLarge) {
			return nil, "", figctl.Newf(figctl.CodeUsage, "file %s is larger than --max-file-mb (%d MB)", key, maxFileMB).
				WithHint("Narrow the request with --node <id>, or raise --max-file-mb.")
		}
		if err != nil {
			return nil, "", err
		}
		return []*figma.Node{file.Document}, file.Version, nil
	}
	resp, err := session.Nodes(ctx, key, ids, figma.NodesOptions{})
	if err != nil {
		return nil, "", err
	}
	roots := make([]*figma.Node, 0, len(ids))
	for _, id := range ids {
		entry := resp.Nodes[id]
		if entry == nil || entry.Document == nil {
			return nil, "", figctl.Newf(figctl.CodeNotFound, "node %s not found in file %s", id, key).
				WithHint("Check the id with figctl file tree %s.", key)
		}
		roots = append(roots, entry.Document)
	}
	return roots, resp.Version, nil
}

func failureDetails[T any](failures []T) map[string]any {
	return map[string]any{"failures": failures}
}

// finishWithFailures prints the envelope and maps the outcome to an exit
// code: 0 when nothing failed, 6 (PARTIAL) when some items failed, and
// RENDER_FAILED when every item failed.
func finishWithFailures(ctx *Context, env *output.Envelope, what string, failed, total int, details map[string]any) error {
	switch {
	case failed == 0:
		return ctx.Printer.Print(env)
	case failed >= total:
		return figctl.Newf(figctl.CodeRenderFailed, "every %s failed (%d of %d)", what, failed, total).
			WithHint("Check that the nodes are visible and have renderable content; see details.failures.").
			WithDetails(details)
	default:
		env.AddHint(fmt.Sprintf("%d of %d %ss failed; the other files were written. See data.failures.", failed, total, what))
		return ctx.PrintPartial(env, figctl.Newf(figctl.CodePartial, "%d of %d %ss failed", failed, total, what).
			WithHint("The successful files were written; see data.failures for the rest."))
	}
}
