package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// legacyMarker is the ownership comment figctl v0.2.0 and earlier wrote.
const legacyMarker = "<!-- figctl-skill: written by figctl skill install; local edits are replaced -->"

func withVersion(t *testing.T, v string) {
	t.Helper()
	old := Version
	Version = v
	t.Cleanup(func() { Version = old })
}

func TestInstallStampsVersion(t *testing.T) {
	withVersion(t, "v9.8.7")
	home, project := dirs(t)
	if _, err := Install(Options{Agent: AgentAll, Home: home, Dir: project}); err != nil {
		t.Fatal(err)
	}
	want := Marker + " v9.8.7; local edits are replaced -->"
	for _, path := range []string{
		filepath.Join(home, ".agents", "skills", "figctl", "SKILL.md"),
		filepath.Join(home, ".agents", "skills", "figctl", "reference", "commands.md"),
		filepath.Join(project, ".cursor", "rules", "figctl.mdc"),
	} {
		if !strings.Contains(read(t, path), want) {
			t.Fatalf("%s is not stamped with %q", path, want)
		}
	}
	for _, f := range Files() {
		if strings.Contains(f.Template(), Marker) {
			t.Fatalf("the published template %s must not carry the stamp", f.Path)
		}
	}
}

func TestInstallReplacesUnstampedCopy(t *testing.T) {
	withVersion(t, "v9.8.7")
	home, project := dirs(t)
	path := filepath.Join(home, ".agents", "skills", "figctl", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("---\nname: figctl\n---\n"+legacyMarker+"\n\nold guidance\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	actions, err := Install(Options{Agent: AgentAgents, Home: home, Dir: project})
	if err != nil {
		t.Fatal(err)
	}
	if actions[0].Path != path || actions[0].Op != OpReplace {
		t.Fatalf("a copy from an older figctl must be replaced without --force, got %+v", actions[0])
	}
	if got := read(t, path); strings.Contains(got, "old guidance") || strings.Contains(got, legacyMarker) {
		t.Fatalf("old copy survived:\n%s", got)
	}
}

func TestInstalledReadsStamps(t *testing.T) {
	home, project := dirs(t)
	if got := Installed(home, project); len(got) != 0 {
		t.Fatalf("nothing is installed yet: %+v", got)
	}

	withVersion(t, "v1.2.3")
	if _, err := Install(Options{Agent: AgentClaude, Home: home, Dir: project}); err != nil {
		t.Fatal(err)
	}
	cursor := filepath.Join(project, ".cursor", "rules", "figctl.mdc")
	if err := os.MkdirAll(filepath.Dir(cursor), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cursor, []byte("---\nalwaysApply: false\n---\n\n"+legacyMarker+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	handWritten := filepath.Join(project, ".agents", "skills", "figctl", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(handWritten), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(handWritten, []byte("# my own notes about figctl\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := Installed(home, project)
	// The Claude link resolves to the canonical copy, and the hand written
	// file is not figctl's, so two copies remain.
	if len(got) != 2 {
		t.Fatalf("copies = %+v", got)
	}
	if got[0].Path != filepath.Join(home, ".agents", "skills", "figctl", "SKILL.md") || got[0].Version != "v1.2.3" || got[0].Update != "figctl skill install" {
		t.Fatalf("home copy = %+v", got[0])
	}
	if got[1].Path != cursor || got[1].Version != "" || got[1].Update != "figctl skill install --agent cursor" {
		t.Fatalf("cursor copy = %+v", got[1])
	}
}

func TestInstalledFlagsCopiedClaudeDirectory(t *testing.T) {
	home, project := dirs(t)
	path := filepath.Join(home, ".claude", "skills", "figctl", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(legacyMarker+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := Installed(home, project)
	if len(got) != 1 || got[0].Path != path || !strings.HasPrefix(got[0].Update, "figctl skill install --agent claude --force --dry-run") || !strings.Contains(got[0].Update, ".agents/skills/figctl") {
		t.Fatalf("a copied Claude directory needs --force, and the hint must say what it replaces: %+v", got)
	}
}
