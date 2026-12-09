package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tiaanduplessis/figctl/internal/figctl"
	"github.com/tiaanduplessis/figctl/internal/figma"
)

// findTextLimit bounds the characters echoed for a text hit.
const findTextLimit = 120

type findHit struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Name string `json:"name"`
	Page string `json:"page,omitempty"`
	Path string `json:"path"`
	W    *int   `json:"w,omitempty"`
	H    *int   `json:"h,omitempty"`
	Text string `json:"text,omitempty"`
}

type findHits []findHit

func (hits findHits) Columns() []string {
	return []string{"id", "type", "name", "page", "path", "size", "text"}
}

func (hits findHits) Rows() [][]string {
	out := make([][]string, 0, len(hits))
	for _, h := range hits {
		out = append(out, []string{h.ID, h.Type, h.Name, h.Page, h.Path, sizeString(h.W, h.H), h.Text})
	}
	return out
}

// searchNodes walks the whole scope in document order and returns every
// node passing the filter with the names of its ancestors.
func searchNodes(sc *docScope, filter nodeFilter) findHits {
	hits := findHits{}
	var visit func(n *figma.Node, ancestors []string, page string)
	visit = func(n *figma.Node, ancestors []string, page string) {
		if n.Type == "CANVAS" {
			page = n.Name
		}
		if n.Type != "DOCUMENT" && filter.matches(n) {
			hit := findHit{ID: n.ID, Type: n.Type, Name: n.Name, Page: page, Path: strings.Join(ancestors, " / ")}
			_, _, hit.W, hit.H = bounds(n)
			if filter.text != "" {
				hit.Text = clipRunes(n.Characters, findTextLimit)
			}
			hits = append(hits, hit)
		}
		if len(n.Children) == 0 {
			return
		}
		childAncestors := ancestors
		if n.Type != "DOCUMENT" {
			childAncestors = append(ancestors[:len(ancestors):len(ancestors)], n.Name)
		}
		for _, child := range n.Children {
			visit(child, childAncestors, page)
		}
	}
	visit(sc.root, sc.ancestorNames(), sc.pageOf())
	return hits
}

// findResult is what a search covered. gaps are the pages that were only
// searched to their top level nodes because the whole document was
// unavailable and the page subtree was not fetched.
type findResult struct {
	hits      findHits
	pages     int
	gaps      []*figma.Node
	scopeHint string
}

// findNodes searches the whole document, or the subtree of nodeID or page.
// When the whole document is unavailable and no node is given, it searches
// page by page instead; see findByPage.
func findNodes(ctx context.Context, s *Session, key, nodeID, page string, filter nodeFilter) (*findResult, error) {
	if nodeID == "" {
		_, err := s.File(ctx, key)
		if errors.Is(err, errTooLarge) {
			return findByPage(ctx, s, key, page, filter)
		}
		if err != nil {
			return nil, err
		}
	}
	sc, err := s.loadScope(ctx, key, nodeID, page, 0)
	if err != nil {
		return nil, err
	}
	res := &findResult{hits: searchNodes(sc, filter)}
	if sc.partial {
		res.scopeHint = sc.hint
	}
	return res, nil
}

// findByPage searches a file whose whole document is unavailable. Figma has
// no search endpoint, and one page of a large file can take tens of seconds
// and well over 100 MB to fetch, so fetching every page per search would
// outlast the timeout and the Tier 1 rate limit. Instead --page fetches
// that page's subtree (one cached request, shared with --node <page id>),
// and a search of every page uses the subtrees already cached and the top
// level nodes of the rest, reporting those pages as gaps.
func findByPage(ctx context.Context, s *Session, key, page string, filter nodeFilter) (*findResult, error) {
	overview, err := s.Overview(ctx, key)
	if err != nil {
		return nil, err
	}
	sc, err := scopeFromDocument(overview.Document, nil, nil, key, "", page)
	if err != nil {
		return nil, err
	}
	res := &findResult{hits: findHits{}, scopeHint: s.wholeFileFallbackHint(key)}
	if page != "" {
		nodes, err := s.Nodes(ctx, key, []string{sc.root.ID}, figma.NodesOptions{})
		if err != nil {
			return nil, err
		}
		entry := nodes.Nodes[sc.root.ID]
		if entry == nil || entry.Document == nil {
			return nil, s.nodeNotFound(sc.root.ID, key)
		}
		res.pages = 1
		res.hits = searchNodes(&docScope{root: entry.Document}, filter)
		res.scopeHint += " Page " + sc.root.ID + " was fetched and searched in full."
		return res, nil
	}
	for _, canvas := range sc.root.Children {
		res.pages++
		root := canvas
		if len(canvas.Children) > 0 {
			cached, ok, err := s.cachedNodes(ctx, key, []string{canvas.ID}, figma.NodesOptions{})
			if err != nil {
				return nil, err
			}
			var entry *figma.NodeEntry
			if ok {
				entry = cached.Nodes[canvas.ID]
			}
			if entry != nil && entry.Document != nil {
				root = entry.Document
			} else {
				res.gaps = append(res.gaps, canvas)
			}
		}
		res.hits = append(res.hits, searchNodes(&docScope{root: root}, filter)...)
	}
	return res, nil
}

// gapHint names the pages a search did not reach below their top level
// nodes and how to search them.
func gapHint(key string, res *findResult) string {
	names := make([]string, 0, len(res.gaps))
	for _, canvas := range res.gaps {
		names = append(names, canvas.ID+" \""+strings.Join(strings.Fields(canvas.Name), " ")+"\"")
	}
	return fmt.Sprintf("Partial search: %d of %d pages were searched only to their top level nodes: %s. "+
		"Search one with figctl file find %s --page <page id>; each page is one request and is cached, so later searches of the whole file include it.",
		len(res.gaps), res.pages, strings.Join(names, ", "), key)
}

var fileFindCmd = &cobra.Command{
	Use:   "find <ref>",
	Short: "Search nodes by name glob, type, or text content",
	Long: `Search every node of the document (or of the subtree given with --node or
--page) and return the matches with the path of ancestor names that leads
to them. At least one of --name, --type, or --text is required; when
several are given a node must match all of them.

--name is a case-insensitive glob (* and ?). --type is a comma separated
list of node types. --text is a case-insensitive substring searched in the
characters of TEXT nodes; matching text is echoed, cut at 120 characters.
Results are paged 200 at a time. The document is fetched once per file
version and cached, so searching is free after the first call.

When Figma refuses the whole document or the fetch times out, --page
fetches that page's subtree and searches it in full. Without --page or
--node, pages already fetched by an earlier --page or --node search are
searched in full and the rest only to their top level nodes. The hints list
those pages, truncated is true, and the command exits 6.`,
	Example: `  figctl file find KEY --name "Login*"
  figctl file find KEY --type COMPONENT,COMPONENT_SET --page "Design System"
  figctl file find KEY --text "sign in"
  figctl file find KEY --text "sign in" --page 1:2
  figctl file find KEY --name "icon/*" --type VECTOR --node 2:2`,
	Args: cobra.MaximumNArgs(1),
}

func init() {
	var node, types, name, text, page string
	fileFindCmd.Flags().StringVar(&node, "node", "", "search only inside this node id (1:2, 1-2, or a URL with node-id)")
	fileFindCmd.Flags().StringVar(&types, "type", "", "node types to match, comma separated (FRAME,TEXT,INSTANCE,...)")
	fileFindCmd.Flags().StringVar(&name, "name", "", "name glob to match (* and ?, case-insensitive)")
	fileFindCmd.Flags().StringVar(&text, "text", "", "substring to find in TEXT node characters (case-insensitive)")
	fileFindCmd.Flags().StringVar(&page, "page", "", "search only this page, by name or id")
	fileFindCmd.RunE = run(func(ctx *Context, _ *cobra.Command, args []string) error {
		filter := newNodeFilter(types, name, text)
		if filter.empty() {
			return figctl.New(figctl.CodeUsage, "file find needs at least one of --name, --type, or --text").
				WithHint("Examples: --name \"Login*\", --type FRAME,COMPONENT, --text \"sign in\". Use figctl file tree for an outline instead.")
		}
		session, err := ctx.Session()
		if err != nil {
			return err
		}
		r, err := session.Ref(refArg(args))
		if err != nil {
			return err
		}
		nodeID, err := parseSingleNode(node, r)
		if err != nil {
			return err
		}
		rctx, cancel := session.Context()
		defer cancel()
		res, err := findNodes(rctx, session, r.FileKey, nodeID, page, filter)
		if err != nil {
			return err
		}
		hits := res.hits
		pageHits, next, err := paginate(hits, ctx.Flags.Limit, ctx.Flags.Cursor)
		if err != nil {
			return err
		}
		env := ctx.Envelope(findHits(pageHits))
		if next != nil {
			env.Truncated = true
			env.NextCursor = next
			env.AddHint(fmt.Sprintf("%d nodes matched. Narrow the search with --node <id>, --page <name>, a more specific --name, or --type.", len(hits)))
		}
		if res.scopeHint != "" {
			env.AddHint(res.scopeHint)
		}
		if len(res.gaps) > 0 {
			env.Truncated = true
			env.AddHint(gapHint(r.FileKey, res))
		}
		switch {
		case len(hits) > 0:
			env.AddHint("Next: figctl node context " + r.FileKey + " --node <id> for layout, styles, tokens, and a screenshot of a hit.")
		case len(res.gaps) > 0:
			env.AddHint("No nodes matched in the parts searched; the pages listed above were not searched in full and may still match.")
		default:
			env.AddHint("No nodes matched. Globs are anchored: use --name \"*login*\" to match anywhere in a name.")
		}
		if len(res.gaps) > 0 {
			return ctx.PrintPartial(env, figctl.Newf(figctl.CodePartial, "%d of %d pages of %s were searched only to their top level nodes", len(res.gaps), res.pages, r.FileKey).
				WithHint("%s", "Search those pages with --page <page id>; see the hints for the list."))
		}
		return ctx.Printer.Print(env)
	})
	fileCmd.AddCommand(fileFindCmd)
}
