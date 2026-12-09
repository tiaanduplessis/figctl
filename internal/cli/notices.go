package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tiaanduplessis/figctl/internal/cache"
	"github.com/tiaanduplessis/figctl/internal/config"
	"github.com/tiaanduplessis/figctl/internal/skill"
)

// Notices are hints about the installation rather than about the command
// that ran: an installed skill older than the binary, a token close to
// expiry, a plan limit the user cannot fix. Their state lives as plain files
// in the cache root, where cache list and cache clear, which only walk
// directories, never see them.
const (
	// skillCheckFile records the day the installed skills were last checked
	// on a command other than version and auth status.
	skillCheckFile = ".skill-check"
	// noticePrefix names the file that records a notice already shown to a
	// profile.
	noticePrefix = ".notice-"
)

// addNotice queues a hint for the first envelope this invocation prints.
func (c *Context) addNotice(hint string) {
	if hint != "" {
		c.notices = append(c.notices, hint)
	}
}

// pendingNotices is called by the printer once, for the first envelope. The
// installed skills are checked at most once a day here; version and auth
// status check them on every run themselves.
func (c *Context) pendingNotices() []string {
	if !c.expiryChecked {
		c.addNotice(c.selectedExpiryHint())
	}
	hints := append([]string(nil), c.notices...)
	if !c.skillChecked && c.skillCheckDue(time.Now()) {
		hints = append(hints, c.staleSkillHints()...)
	}
	return hints
}

// selectedExpiryHint warns about the token of the profile this command would
// use, for commands that never open a session, such as version or diff. It
// reads the config files only: no credential store, no request.
func (c *Context) selectedExpiryHint() string {
	c.expiryChecked = true
	if c.Flags.TokenFile != "" {
		// The recorded expiry belongs to the stored token, not to a token file.
		return ""
	}
	cfg, err := config.Load()
	if err != nil {
		return ""
	}
	opts, err := c.ResolveOptions(false)
	if err != nil {
		return ""
	}
	active, err := config.Select(cfg, opts)
	if err != nil || active == nil {
		return ""
	}
	return expiryHint(newProfileView(cfg, active.Name, time.Now()))
}

// staleSkillHints reports each installed figctl skill older than this binary.
// It reads the known install locations and never writes to them.
func (c *Context) staleSkillHints() []string {
	c.skillChecked = true
	home, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	var hints []string
	for _, cp := range skill.Installed(home, cwd) {
		if !skillOutdated(cp.Version, version) {
			continue
		}
		written := "predates version stamps (figctl v0.2.0 or earlier)"
		if cp.Version != "" {
			written = "was written by figctl " + cp.Version
		}
		hints = append(hints, fmt.Sprintf("The figctl skill at %s %s, so its guidance is older than this figctl %s. Run %s to update it.", cp.Path, written, version, cp.Update))
	}
	return hints
}

// skillOutdated reports whether a skill stamped with installed is older than
// the running binary. An unstamped copy is always older; a stamp that cannot
// be compared, such as a development build, is not reported.
func skillOutdated(installed, running string) bool {
	if installed == "" {
		return true
	}
	if _, ok := parseVersion(installed); !ok {
		return false
	}
	if _, ok := parseVersion(running); !ok {
		return false
	}
	return isNewer(installed, running)
}

// skillCheckDue reports whether the installed skills have not been checked
// today, and records today's check. When the record cannot be written the
// check is skipped, so a read-only cache never turns it into noise on every
// command.
func (c *Context) skillCheckDue(now time.Time) bool {
	root, err := cache.Dir()
	if err != nil {
		return false
	}
	path := filepath.Join(root, skillCheckFile)
	today := now.Format(time.DateOnly)
	if raw, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(raw)) == today {
		return false
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return false
	}
	return os.WriteFile(path, []byte(today+"\n"), 0o600) == nil
}

// noticePath is the file recording that a profile has seen a notice.
func noticePath(profile, name string) (string, error) {
	root, err := cache.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, noticePrefix+profile+"-"+name), nil
}

// noticeSeen reports whether a profile has already seen the named notice,
// without recording anything.
func noticeSeen(profile, name string) bool {
	path, err := noticePath(profile, name)
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

// noticeShown reports whether a profile has already seen the named notice,
// and records that it now has. When the record cannot be written the notice
// counts as unseen, which keeps the full warning.
func noticeShown(profile, name string) bool {
	path, err := noticePath(profile, name)
	if err != nil {
		return false
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false
	}
	// Exclusive creation lets exactly one of several parallel runs show it.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, os.ErrExist) {
		return true
	}
	if err == nil {
		_ = f.Close()
	}
	return false
}
