package cli

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tiaanduplessis/figctl/internal/config"
	"github.com/tiaanduplessis/figctl/internal/figctl"
	"github.com/tiaanduplessis/figctl/internal/figma/figmatest"
)

// legacySkill is a SKILL.md as figctl v0.2.0 and earlier wrote it: the
// ownership marker carries no version.
const legacySkill = "---\nname: figctl\n---\n<!-- figctl-skill: written by figctl skill install; local edits are replaced -->\n\n# figctl\n"

func hintsOf(t *testing.T, r result) []string {
	t.Helper()
	env := decodeEnvelope(t, r.stdout)
	raw, _ := env["hints"].([]any)
	out := make([]string, 0, len(raw))
	for _, h := range raw {
		out = append(out, h.(string))
	}
	return out
}

func hintWith(hints []string, needle string) string {
	for _, h := range hints {
		if strings.Contains(h, needle) {
			return h
		}
	}
	return ""
}

// installLegacySkill writes an unstamped skill into the home canonical
// directory and links the Claude directory at it, which is how the
// installer lays the two out.
func installLegacySkill(t *testing.T, root string) string {
	t.Helper()
	home := filepath.Join(root, "home")
	canonical := filepath.Join(home, ".agents", "skills", "figctl")
	if err := os.MkdirAll(canonical, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(canonical, "SKILL.md")
	if err := os.WriteFile(path, []byte(legacySkill), 0o644); err != nil {
		t.Fatal(err)
	}
	claude := filepath.Join(home, ".claude", "skills")
	if err := os.MkdirAll(claude, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(canonical, filepath.Join(claude, "figctl")); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestVersionAndAuthStatusHintAtStaleSkill(t *testing.T) {
	root := isolate(t)
	fakeAPI(t)
	t.Setenv(config.TokenEnv, figmatest.Token)
	path := installLegacySkill(t, root)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{{"version"}, {"auth", "status"}, {"version"}} {
		r := execute(t, "", args...)
		ok(t, r)
		hint := hintWith(hintsOf(t, r), "figctl skill install")
		if hint == "" || !strings.Contains(hint, path) {
			t.Fatalf("%v: want a stale skill hint naming %s, got %v", args, path, hintsOf(t, r))
		}
		if strings.Count(strings.Join(hintsOf(t, r), "\n"), path) != 1 {
			t.Fatalf("%v: the linked Claude directory must not be reported twice: %v", args, hintsOf(t, r))
		}
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("the stale skill check must never rewrite the installed file")
	}

	// After reinstalling, the stamp matches this binary and the hint stops.
	r := execute(t, "", "skill", "install", "--agent", "claude", "--force")
	ok(t, r)
	installed, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(installed), "written by figctl skill install "+version+";") {
		t.Fatalf("installed skill is not stamped with %s:\n%s", version, installed)
	}
	r = execute(t, "", "version")
	ok(t, r)
	if hint := hintWith(hintsOf(t, r), "figctl skill install"); hint != "" {
		t.Fatalf("a current skill must not trigger the hint: %s", hint)
	}
}

func TestStaleSkillHintOnOtherCommandsOncePerDay(t *testing.T) {
	root := isolate(t)
	path := installLegacySkill(t, root)

	r := execute(t, "", "auth", "scopes")
	ok(t, r)
	if hint := hintWith(hintsOf(t, r), path); hint == "" {
		t.Fatalf("first command of the day should carry the stale skill hint: %v", hintsOf(t, r))
	}
	r = execute(t, "", "auth", "scopes")
	ok(t, r)
	if hint := hintWith(hintsOf(t, r), path); hint != "" {
		t.Fatalf("the hint is shown at most once a day on other commands: %s", hint)
	}
	// version still reports it every time.
	r = execute(t, "", "version")
	ok(t, r)
	if hint := hintWith(hintsOf(t, r), path); hint == "" {
		t.Fatalf("version should always report a stale skill: %v", hintsOf(t, r))
	}
}

func TestPlanLimitWarningShownOncePerProfile(t *testing.T) {
	api := setup(t)
	api.Respond(http.MethodGet, fileKeyPath("/variables/local"), figmatest.Response{Status: 403, Body: map[string]any{"status": 403, "err": "Invalid scope(s): file_variables:read required"}})

	// A quiet run shows nothing, so it must not use up the one warning.
	r := execute(t, "", "node", "inspect", figmatest.FileKey, "--node", "2:3", "--quiet")
	ok(t, r)

	r = execute(t, "", "node", "inspect", figmatest.FileKey, "--node", "2:3")
	ok(t, r)
	if !strings.Contains(r.stderr, "file_variables:read") {
		t.Fatalf("first unquiet run should warn on stderr: %q", r.stderr)
	}

	r = execute(t, "", "node", "inspect", figmatest.FileKey, "--node", "2:3", "--refresh")
	ok(t, r)
	if strings.Contains(r.stderr, "file_variables:read") || strings.Contains(r.stderr, "warning:") {
		t.Fatalf("second run must not repeat the plan limit warning on stderr: %q", r.stderr)
	}
	hint := hintWith(hintsOf(t, r), "file_variables:read")
	if hint == "" {
		t.Fatalf("second run should keep the plan limit as a hint: %v", hintsOf(t, r))
	}
	if len(hint) > 160 {
		t.Fatalf("the repeated hint should be short, got %d chars: %s", len(hint), hint)
	}

	// A quiet run after the warning was seen gets the short hint too.
	r = execute(t, "", "node", "inspect", figmatest.FileKey, "--node", "2:3", "--quiet")
	ok(t, r)
	if hint := hintWith(hintsOf(t, r), "Plan limit:"); hint == "" {
		t.Fatalf("quiet run after the warning was seen should keep the short hint: %v", hintsOf(t, r))
	}
}

func TestCommandAliases(t *testing.T) {
	setup(t)
	r := execute(t, "", "whoami")
	ok(t, r)
	if d := data(t, r, "me"); d["handle"] != figmatest.UserHandle {
		t.Fatalf("whoami data: %v", d)
	}

	r = execute(t, "", "compare", "missing-a.png", "missing-b.png")
	if r.code != figctl.ExitNotFound {
		t.Fatalf("compare should run diff and report the missing file (exit %d), got exit %d: %s", figctl.ExitNotFound, r.code, r.stdout)
	}
}

func TestExpiryHintOnEveryCommand(t *testing.T) {
	isolate(t)
	fakeAPI(t)
	expires := time.Now().Add(10 * 24 * time.Hour).Format(config.ExpiresLayout)
	r := execute(t, figmatest.Token+"\n", "auth", "login", "acme", "--expires", expires)
	ok(t, r)

	r = execute(t, "", "file", "info", figmatest.FileKey)
	ok(t, r)
	if hint := hintWith(hintsOf(t, r), "expires in 10 day(s)"); hint == "" {
		t.Fatalf("a token expiring within 14 days should be flagged on every command: %v", hintsOf(t, r))
	}

	// Local commands open no session but still use the selected profile.
	r = execute(t, "", "version")
	ok(t, r)
	if hint := hintWith(hintsOf(t, r), "expires in 10 day(s)"); hint == "" {
		t.Fatalf("version should flag the selected profile's expiry too: %v", hintsOf(t, r))
	}

	// A token file replaces the stored token, so its recorded expiry does not apply.
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte(figmatest.Token), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"version"}, {"file", "info", figmatest.FileKey}, {"auth", "status"}} {
		r = execute(t, "", append(args, "--token-file", tokenFile)...)
		ok(t, r)
		if hint := hintWith(hintsOf(t, r), "expires in"); hint != "" {
			t.Fatalf("%v with --token-file must not report the stored token's expiry: %s", args, hint)
		}
	}

	r = execute(t, "", "auth", "status")
	ok(t, r)
	d := data(t, r, "auth.status")
	if d["expiresAt"] != expires || d["expires"] != expires {
		t.Fatalf("auth status should report expiresAt and keep expires: %v", d)
	}
	if n := strings.Count(strings.Join(hintsOf(t, r), "\n"), "expires in 10 day(s)"); n != 1 {
		t.Fatalf("expiry hint should appear exactly once, got %d: %v", n, hintsOf(t, r))
	}
}

func TestPromptExpiry(t *testing.T) {
	var stderr strings.Builder
	ctx := &Context{Stdin: strings.NewReader("2027-01-05\n"), Stderr: &stderr, StdinIsTTY: true}
	got, err := promptExpiry(ctx)
	if err != nil || got != "2027-01-05" {
		t.Fatalf("promptExpiry = %q, %v", got, err)
	}
	if !strings.Contains(stderr.String(), "YYYY-MM-DD") {
		t.Fatalf("prompt goes to stderr: %q", stderr.String())
	}

	ctx.Stdin = strings.NewReader("\n")
	if got, err := promptExpiry(ctx); err != nil || got != "" {
		t.Fatalf("an empty answer skips the expiry: %q, %v", got, err)
	}

	ctx.Stdin = strings.NewReader("next month\n")
	if _, err := promptExpiry(ctx); figctl.From(err).Code != figctl.CodeUsage {
		t.Fatalf("an invalid date is a usage error, got %v", err)
	}
}
