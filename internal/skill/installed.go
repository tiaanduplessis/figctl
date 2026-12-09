package skill

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

// Copy is a figctl skill file found at one of the locations the installer
// writes to.
type Copy struct {
	// Path is where the file was found, through any link.
	Path string
	// Version is the figctl version in the ownership comment, or empty for a
	// copy written before the comment carried one.
	Version string
	// Update is the command that rewrites this copy.
	Update string
}

// stampPattern reads the version out of an ownership comment. A comment
// without one is a copy written before versions were stamped.
var stampPattern = regexp.MustCompile(regexp.QuoteMeta(Marker) + `(?: ([^\s;]+))?;`)

// headBytes is how much of a file is read to find the ownership comment,
// which sits right after the front matter.
const headBytes = 4096

// Installed reports the figctl skill copies at the user level locations under
// home and the project locations under dir. It only reads: a copy is never
// rewritten here. A location that holds no file, or a file figctl did not
// write, is left out. Locations that resolve to the same file, such as the
// Claude directory linked to the canonical one, are reported once.
func Installed(home, dir string) []Copy {
	type location struct {
		path, update string
		// claude marks the Claude skill directory, normally a link.
		claude bool
	}
	var locations []location
	add := func(base, flag string) {
		if base == "" {
			return
		}
		locations = append(locations,
			location{filepath.Join(canonicalRoot(base), "SKILL.md"), "figctl skill install" + flag, false},
			location{filepath.Join(base, ".claude", "skills", "figctl", "SKILL.md"), "figctl skill install --agent claude" + flag, true},
		)
	}
	add(home, "")
	if dir != "" {
		if filepath.Clean(dir) != filepath.Clean(home) {
			add(dir, " --project")
		}
		locations = append(locations, location{path: filepath.Join(dir, ".cursor", "rules", "figctl.mdc"), update: "figctl skill install --agent cursor"})
	}

	var out []Copy
	seen := map[string]bool{}
	for _, loc := range locations {
		resolved, err := filepath.EvalSymlinks(loc.path)
		if err != nil || seen[resolved] {
			continue
		}
		seen[resolved] = true
		version, ok := readStamp(loc.path)
		if !ok {
			continue
		}
		update := loc.update
		if info, err := os.Lstat(filepath.Dir(loc.path)); loc.claude && err == nil && info.IsDir() {
			// A copied Claude directory, not the usual link: install skips it
			// unless forced, and forcing also overwrites unowned canonical
			// files, so the preview comes first.
			update += " --force --dry-run to preview, then without --dry-run; --force replaces " + filepath.Dir(loc.path) + " with a link and overwrites the canonical .agents/skills/figctl files"
		}
		out = append(out, Copy{Path: loc.path, Version: version, Update: update})
	}
	return out
}

// readStamp returns the stamped version of a figctl skill file, and whether
// the file carries the ownership comment at all.
func readStamp(path string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, headBytes)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return "", false
	}
	m := stampPattern.FindSubmatch(head[:n])
	if m == nil {
		return "", false
	}
	return string(m[1]), true
}
