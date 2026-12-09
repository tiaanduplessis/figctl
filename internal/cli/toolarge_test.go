package cli

import (
	"net/http"
	"strings"
	"testing"

	"github.com/tiaanduplessis/figctl/internal/figctl"
	"github.com/tiaanduplessis/figctl/internal/figma/figmatest"
)

// TestWholeFileTooLargeFallsBack covers the large-file path. Figma answers 400
// "Request too large" for the whole document of a big production file, and the
// attempt can also outrun the timeout. Fetching the whole document is only an
// optimisation, so either outcome must degrade to targeted requests instead of
// failing the command.
func TestWholeFileTooLargeFallsBack(t *testing.T) {
	for _, tt := range []struct {
		name string
		resp figmatest.Response
	}{
		{"figma refuses the whole document", figmatest.Response{
			Status: http.StatusBadRequest,
			Body:   map[string]any{"status": 400, "err": "Request too large. If applicable, filter by query params."},
		}},
		{"the whole document attempt keeps failing", figmatest.Response{
			Status: http.StatusInternalServerError,
			Body:   map[string]any{"status": 500, "err": "Internal server error"},
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			api := setup(t)
			// The whole-document fetch is the first hit on this path; the
			// queue then drains so depth-limited requests still succeed.
			// Queued once per retry attempt, so the whole-document fetch
			// exhausts its retries and the queue then drains, letting the
			// depth-limited fallback through.
			api.Enqueue(http.MethodGet, fileKeyPath(""), tt.resp, tt.resp, tt.resp)

			r := execute(t, "", "node", "inspect", figmatest.FileKey, "--node", "2:2", "--depth", "1")
			ok(t, r)
			if !strings.Contains(r.stdout, "2:2") {
				t.Fatalf("inspect should still return the node:\n%s", r.stdout)
			}
			if !strings.Contains(r.stderr, "targeted requests") {
				t.Fatalf("the fallback should be reported on stderr:\n%s", r.stderr)
			}
		})
	}
}

// TestWholeFileErrorsThatMustSurface keeps the fallback narrow. A smaller
// request would not survive a bad token, a missing file, or a rate limit, so
// those must reach the user instead of being retried as targeted requests.
func TestWholeFileErrorsThatMustSurface(t *testing.T) {
	for _, tt := range []struct {
		name string
		resp figmatest.Response
		want string
	}{
		{"missing file", figmatest.Response{
			Status: http.StatusNotFound,
			Body:   map[string]any{"status": 404, "err": "Not found"},
		}, "NOT_FOUND"},
		{"rate limited", figmatest.Response{
			Status: http.StatusTooManyRequests,
			Body:   map[string]any{"status": 429, "err": "Rate limited"},
			Header: map[string]string{"Retry-After": "0"},
		}, "RATE_LIMITED"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			api := setup(t)
			api.Respond(http.MethodGet, fileKeyPath(""), tt.resp)
			r := execute(t, "", "node", "inspect", figmatest.FileKey, "--node", "2:2")
			if r.code == 0 {
				t.Fatalf("expected a failure, got:\n%s", r.stdout)
			}
			if !strings.Contains(r.stdout, tt.want) {
				t.Fatalf("expected %s in the error envelope:\n%s", tt.want, r.stdout)
			}
		})
	}
}

// refuseWholeDocument makes the fake server answer the next whole-document
// fetch the way Figma answers it for a large production file.
func refuseWholeDocument(api *figmatest.Server) {
	api.Enqueue(http.MethodGet, fileKeyPath(""), figmatest.Response{
		Status: http.StatusBadRequest,
		Body:   map[string]any{"status": 400, "err": "Request too large. If applicable, filter by query params."},
	})
}

func joinedHints(t *testing.T, r result) string {
	t.Helper()
	hints, _ := decodeEnvelope(t, r.stdout)["hints"].([]any)
	parts := make([]string, 0, len(hints))
	for _, h := range hints {
		parts = append(parts, h.(string))
	}
	return strings.Join(parts, "\n")
}

func hitIDs(t *testing.T, r result) []string {
	t.Helper()
	var ids []string
	for _, item := range list(t, r, "file.find") {
		ids = append(ids, item.(map[string]any)["id"].(string))
	}
	return ids
}

// TestFindWithoutWholeDocumentReportsPartial covers a whole-file search of a
// file Figma refuses to return whole. Only the page outline is in hand, so
// the deep text node cannot be seen. The search must say it is partial and
// exit 6 instead of returning an empty, complete-looking result.
func TestFindWithoutWholeDocumentReportsPartial(t *testing.T) {
	api := setup(t)
	refuseWholeDocument(api)

	r := execute(t, "", "file", "find", figmatest.FileKey, "--text", "Welcome back")
	if r.code != figctl.ExitPartial {
		t.Fatalf("exit = %d, want %d (partial)\nstdout: %s\nstderr: %s", r.code, figctl.ExitPartial, r.stdout, r.stderr)
	}
	env := decodeEnvelope(t, r.stdout)
	if env["truncated"] != true {
		t.Fatalf("a partial search must set truncated:\n%s", r.stdout)
	}
	hints := joinedHints(t, r)
	for _, want := range []string{"Figma refused", "2 of 2 pages", "0:1 \"Screens\"", "1:2 \"Design System\"", "Rerun the same search with --page <page id> added and without --cursor"} {
		if !strings.Contains(hints, want) {
			t.Errorf("hints lack %q:\n%s", want, hints)
		}
	}
	for _, unwanted := range []string{"Globs are anchored", "--max-file-mb"} {
		if strings.Contains(hints, unwanted) {
			t.Errorf("hints must not mention %q for a refused, partial search:\n%s", unwanted, hints)
		}
	}
}

// TestFindPageWithoutWholeDocument covers --page on a file Figma refuses to
// return whole: the page subtree is fetched, so the deep node is found. A
// later whole-file search reuses that cached page without a request and
// lists only the other page as a gap.
func TestFindPageWithoutWholeDocument(t *testing.T) {
	api := setup(t)
	refuseWholeDocument(api)

	r := execute(t, "", "file", "find", figmatest.FileKey, "--page", "0:1", "--text", "Welcome back")
	ok(t, r)
	if ids := hitIDs(t, r); len(ids) != 1 || ids[0] != "2:3" {
		t.Fatalf("--page should find the deep text node 2:3, got %v\n%s", ids, r.stdout)
	}
	nodes := api.Count(http.MethodGet, fileKeyPath("/nodes"))

	r = execute(t, "", "file", "find", figmatest.FileKey, "--text", "Welcome back")
	if r.code != figctl.ExitPartial {
		t.Fatalf("exit = %d, want %d (partial)\n%s", r.code, figctl.ExitPartial, r.stdout)
	}
	if ids := hitIDs(t, r); len(ids) != 1 || ids[0] != "2:3" {
		t.Fatalf("the cached page should be searched in full, got %v\n%s", ids, r.stdout)
	}
	if got := api.Count(http.MethodGet, fileKeyPath("/nodes")); got != nodes {
		t.Fatalf("a whole-file search made %d GET nodes requests; cached pages must be reused", got-nodes)
	}
	hints := joinedHints(t, r)
	if !strings.Contains(hints, "1 of 2 pages") || strings.Contains(hints, "0:1 \"Screens\"") {
		t.Fatalf("only the uncached page should be a gap:\n%s", hints)
	}
	if !strings.Contains(hints, "Figma refused") {
		t.Fatalf("the refusal recorded by the first run should explain the second:\n%s", hints)
	}
}

// TestFallbackHintNamesTheCause checks that the fallback hint gives the
// real reason the whole document is not in hand.
func TestFallbackHintNamesTheCause(t *testing.T) {
	t.Run("the fetch fails", func(t *testing.T) {
		api := setup(t)
		fail := figmatest.Response{Status: http.StatusInternalServerError, Body: map[string]any{"status": 500, "err": "Internal server error"}}
		api.Enqueue(http.MethodGet, fileKeyPath(""), fail, fail, fail)
		r := execute(t, "", "file", "find", figmatest.FileKey, "--name", "Login")
		hints := joinedHints(t, r)
		if !strings.Contains(hints, "Fetching the whole document of "+figmatest.FileKey+" failed (") || strings.Contains(hints, "--max-file-mb") {
			t.Fatalf("hint should name the failed fetch:\n%s", hints)
		}
	})
	t.Run("the file is above --max-file-mb", func(t *testing.T) {
		setup(t)
		ok(t, execute(t, "", "file", "find", figmatest.FileKey, "--name", "Login", "--max-file-mb", "0"))
		r := execute(t, "", "file", "find", figmatest.FileKey, "--name", "Login", "--max-file-mb", "0")
		if hints := joinedHints(t, r); !strings.Contains(hints, "above --max-file-mb when it was last fetched") {
			t.Fatalf("hint should name --max-file-mb:\n%s", hints)
		}
		// Raising the limit and refreshing caches the whole document, which
		// must clear the marker so later searches are complete again.
		ok(t, execute(t, "", "file", "find", figmatest.FileKey, "--name", "Login", "--refresh"))
		r = execute(t, "", "file", "find", figmatest.FileKey, "--text", "Welcome back")
		ok(t, r)
		if hints := joinedHints(t, r); strings.Contains(hints, "targeted requests") {
			t.Fatalf("a whole document cached by --refresh should be used:\n%s", hints)
		}
	})
}

// TestNodeNotFoundWithoutWholeDocument checks that a missing node on a file
// Figma refuses to return whole points at a page-scoped search, not at a
// whole-file search that cannot see below the top level.
func TestNodeNotFoundWithoutWholeDocument(t *testing.T) {
	api := setup(t)
	refuseWholeDocument(api)
	r := execute(t, "", "node", "inspect", figmatest.FileKey, "--node", "99:99")
	if errorCode(t, r) != "NOT_FOUND" {
		t.Fatalf("want NOT_FOUND:\n%s", r.stdout)
	}
	hint := decodeEnvelope(t, r.stdout)["error"].(map[string]any)["hint"].(string)
	if !strings.Contains(hint, "--page <page id>") || strings.Contains(hint, "too large") {
		t.Fatalf("hint should suggest a page-scoped search without guessing the cause:\n%s", hint)
	}
}

// TestPinnedVersionKeepsTooLargeMarker checks that fetching an old version
// whole does not clear the marker that describes the current version.
func TestPinnedVersionKeepsTooLargeMarker(t *testing.T) {
	api := setup(t)
	refuseWholeDocument(api)
	execute(t, "", "file", "find", figmatest.FileKey, "--name", "Login")
	ok(t, execute(t, "", "file", "find", figmatest.FileKey, "--name", "Login", "--file-version", "1", "--refresh"))
	r := execute(t, "", "file", "find", figmatest.FileKey, "--text", "Welcome back")
	if r.code != figctl.ExitPartial {
		t.Fatalf("exit = %d, want %d: a pinned fetch must not clear the marker\n%s", r.code, figctl.ExitPartial, r.stdout)
	}
}
