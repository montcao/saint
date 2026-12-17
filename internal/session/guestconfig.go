package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// With sharing turned on (`saint claude-config on`; off by default, because
// nothing of the user's crosses into a guest until they approve it), the guest
// gets a frozen, filtered copy of the user's Claude Code configuration, taken
// when the session is created, so the agent behaves the way it does in the
// user's own terminal.
//
// Everything below is deny-by-default: an entry crosses only if it is on an
// allowlist. Three rules decide what crosses:
//
//   - Nothing that is or holds a credential. ~/.claude.json (OAuth account,
//     MCP servers) is never read; settings.json is reduced to an allowlist
//     that excludes env, apiKeyHelper and every MCP and plugin key, and of
//     permissions only the deny rules cross: allow rules record approved
//     commands verbatim, and an approved command can carry a token.
//   - Nothing from outside the configuration directory. Symlinks are never
//     followed, including a skill installed as a link to a folder elsewhere:
//     that folder's other files would cross with it.
//   - Nothing that runs commands on the user's behalf: hooks, status lines
//     and plugins are dropped. Plugins can also carry MCP servers, which
//     stay off.
//   - It is a snapshot, not a live mount. Renewing a session keeps the copy it
//     was created with, for the same reason skills are hash-pinned: renewing
//     must not quietly hand the guest instructions nobody saw for this
//     session. A new session picks up host changes.
//
// ~/.claude also holds every prompt (history.jsonl), every transcript
// (projects/), file history and auth state, so it is copied entry by entry
// from an allowlist and never mounted whole.

const (
	// guestConfigMaxFile and guestConfigMaxTotal bound the copy, so a stray
	// large file in a skill cannot fill the disk once per session.
	guestConfigMaxFile  = 2 << 20
	guestConfigMaxTotal = 32 << 20

	// guestClaudeDirName is the snapshot's directory inside a session's
	// guest-config directory, mounted read-only into the guest.
	guestClaudeDirName = "claude"
)

// guestSettingsKeys are the settings.json keys that are copied. Anything not
// listed is dropped, so a key Claude Code adds later stays on the host until
// someone decides it is safe.
var guestSettingsKeys = map[string]bool{
	"alwaysThinkingEnabled": true,
	"autoMode":              true,
	"cleanupPeriodDays":     true,
	"includeCoAuthoredBy":   true,
	"language":              true,
	"model":                 true,
	"outputStyle":           true,
	"permissions":           true,
	"spinnerTipsEnabled":    true,
	"tui":                   true,
}

// guestClaudeDirs are the directories copied from ~/.claude. Skills must
// contain a skill file (skillFile) at their top level; the others are copied as they are.
var guestClaudeDirs = []string{"skills", "agents", "commands", "output-styles"}

// linkedReason is reported for a skipped symlinked directory, with what to
// do to share it.
const linkedReason = "a link to a folder elsewhere; copy it into place to share it"

// skillFile marks a directory as a skill, the same test Claude Code applies.
const skillFile = "SKILL" + ".md"

// guestConfigSnapshot is what was copied and what was left behind, so the
// session can say so.
type guestConfigSnapshot struct {
	Dir     string
	Skipped []string
}

// hostClaudeDir is the user's Claude Code configuration directory.
func (s *Service) hostClaudeDir() string {
	if s.HostClaudeDir != "" {
		return s.HostClaudeDir
	}
	return filepath.Join(s.Store.Paths().Home, ".claude")
}

// guestConfigDir is the session's snapshot directory on the host. It is a
// sibling of the session directory, never inside it: the session directory is
// guest-writable, and the host must not write into a tree the guest can fill
// with symlinks.
func (s *Service) guestConfigDir(id string) string {
	return filepath.Join(s.Store.Paths().GuestConfigDir, id, guestClaudeDirName)
}

// existingGuestConfig returns the snapshot a session was created with, or ""
// if it has none (sessions created before snapshots existed).
func (s *Service) existingGuestConfig(id string) string {
	dir := s.guestConfigDir(id)
	if info, err := os.Lstat(dir); err == nil && info.IsDir() {
		return dir
	}
	return ""
}

// snapshotClaudeConfig copies the allowlisted configuration into a fresh
// snapshot directory for the session. A missing host directory is not an
// error: the session simply starts with no user configuration.
func (s *Service) snapshotClaudeConfig(id string) (guestConfigSnapshot, error) {
	return s.snapshotSelectedClaudeConfig(id, true)
}

func (s *Service) snapshotSelectedClaudeConfig(id string, inheritSkills bool) (guestConfigSnapshot, error) {
	src := s.hostClaudeDir()
	dst := s.guestConfigDir(id)
	if err := os.RemoveAll(filepath.Dir(dst)); err != nil {
		return guestConfigSnapshot{}, err
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return guestConfigSnapshot{}, err
	}
	snap := guestConfigSnapshot{Dir: dst}
	root, err := os.OpenFile(src, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return snap, nil
	}
	if err != nil {
		return guestConfigSnapshot{}, errors.New("cannot open host configuration directory")
	}
	defer root.Close()

	c := &configCopier{budget: guestConfigMaxTotal, dst: dst}
	c.copyFile(root, "settings.json", "settings.json")
	c.copyFile(root, "CLAUDE.md", "CLAUDE.md")
	for _, name := range guestClaudeDirs {
		if name == "skills" && !inheritSkills {
			continue
		}
		if err := c.copyDir(root, name, name, 1); err != nil {
			return guestConfigSnapshot{}, err
		}
	}
	snap.Skipped = c.skipped
	return snap, nil
}

// filteredSettings retains only explicitly supported settings. Compact JSON
// keeps deeply nested values from expanding into disproportionate indentation.
func filteredSettings(data []byte) ([]byte, error) {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, fmt.Errorf("not valid JSON: %w", err)
	}
	kept := make(map[string]json.RawMessage, len(all))
	for key, value := range all {
		if !guestSettingsKeys[key] {
			continue
		}
		if key == "permissions" {
			deny, ok := denyRulesOnly(value)
			if !ok {
				continue
			}
			value = deny
		}
		kept[key] = value
	}
	return json.Marshal(kept)
}

// denyRulesOnly keeps only permissions.deny. Deny rules only ever restrict the
// agent; allow rules, additional directories and the default mode widen it,
// and allow rules hold approved commands verbatim.
func denyRulesOnly(raw json.RawMessage) (json.RawMessage, bool) {
	var perms map[string]json.RawMessage
	if err := json.Unmarshal(raw, &perms); err != nil {
		return nil, false
	}
	deny, ok := perms["deny"]
	if !ok {
		return nil, false
	}
	out, err := json.Marshal(map[string]json.RawMessage{"deny": deny})
	if err != nil {
		return nil, false
	}
	return out, true
}

const (
	maxSnapshotEntries = 8192
	maxSnapshotDepth   = 64
	maxSnapshotSkips   = 32
)

type configCopier struct {
	dst     string
	budget  int64
	entries int
	skipped []string
}

func (c *configCopier) skip(rel, reason string) {
	switch {
	case len(c.skipped) < maxSnapshotSkips:
		if len(rel) > 160 {
			rel = rel[:160] + "..."
		}
		c.skipped = append(c.skipped, fmt.Sprintf("%q (%s)", rel, reason))
	case len(c.skipped) == maxSnapshotSkips:
		c.skipped = append(c.skipped, "additional skipped entries omitted")
	}
}

// Names are single components from the fixed allowlist or Readdirnames.
// Open relative to an already open directory at *every* level: an ancestor
// replaced during the copy cannot redirect a descendant lookup.
func openConfigChild(parent *os.File, name string, flags int) (*os.File, error) {
	fd, err := unix.Openat(int(parent.Fd()), name, flags|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func configChildType(parent *os.File, name string) (uint32, error) {
	var st unix.Stat_t
	err := unix.Fstatat(int(parent.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW)
	return uint32(st.Mode) & unix.S_IFMT, err
}

func (c *configCopier) copyDir(parent *os.File, name, rel string, depth int) error {
	if depth > maxSnapshotDepth {
		c.skip(rel, "directory nesting limit")
		return nil
	}
	dir, err := openConfigChild(parent, name, unix.O_DIRECTORY)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			c.skip(rel, "not a readable non-symlink directory")
		}
		return nil
	}
	defer dir.Close()

	skills := rel == "skills"
	if !skills {
		if filepath.Dir(rel) == "skills" {
			kind, err := configChildType(dir, skillFile)
			if err != nil || kind != unix.S_IFREG {
				c.skip(rel, "no "+skillFile)
				return nil
			}
		}
		if err := os.MkdirAll(filepath.Join(c.dst, rel), 0o700); err != nil {
			return err
		}
	}
	for {
		names, readErr := dir.Readdirnames(64)
		for _, child := range names {
			c.entries++
			if c.entries > maxSnapshotEntries {
				return errors.New("configuration exceeds entry limit")
			}
			if skills && strings.HasPrefix(child, ".") {
				continue
			}
			path := filepath.Join(rel, child)
			kind, err := configChildType(dir, child)
			if err != nil {
				c.skip(path, "cannot inspect entry")
				continue
			}
			switch kind {
			case unix.S_IFLNK:
				c.skip(path, linkedReason)
			case unix.S_IFDIR:
				if child != ".git" && child != "node_modules" {
					if err := c.copyDir(dir, child, path, depth+1); err != nil {
						return err
					}
				}
			case unix.S_IFREG:
				if !skills {
					if looksLikeSecret(child) {
						c.skip(path, "looks like a credential")
					} else {
						c.copyFile(dir, child, path)
					}
				}
			}
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				c.skip(rel, "cannot read directory")
			}
			return nil
		}
	}
}

func (c *configCopier) copyFile(parent *os.File, name, rel string) {
	kind, err := configChildType(parent, name)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil || kind != unix.S_IFREG {
		c.skip(rel, "not a regular file")
		return
	}
	f, err := openConfigChild(parent, name, 0)
	if err != nil {
		c.skip(rel, "cannot open regular file")
		return
	}
	// The size and type checks apply to the same descriptor that is read;
	// readPolicyFile closes it and caps the stream even if a file grows.
	data, _, err := readPolicyFile(f, c.budget)
	if err != nil {
		c.skip(rel, "not bounded regular data")
		return
	}
	available := c.budget
	c.budget -= int64(len(data))
	if rel == "settings.json" {
		filtered, err := filteredSettings(data)
		if err != nil || len(filtered)+1 > guestConfigMaxFile || int64(len(filtered)+1) > available {
			c.skip(rel, "invalid or oversized settings")
			return
		}
		data = append(filtered, '\n')
		c.budget = min(c.budget, available-int64(len(data)))
	}
	if err := os.WriteFile(filepath.Join(c.dst, rel), data, 0o600); err != nil {
		c.skip(rel, "cannot write snapshot file")
	}
}

// looksLikeSecret reports file names that commonly hold credentials. It is a
// backstop: the allowlist above is the real control.
func looksLikeSecret(name string) bool {
	lower := strings.ToLower(name)
	if lower == ".env" || strings.HasPrefix(lower, ".env.") || lower == ".netrc" || lower == ".npmrc" {
		return true
	}
	if strings.HasPrefix(lower, "id_rsa") || strings.HasPrefix(lower, "id_ed25519") || strings.HasPrefix(lower, "id_ecdsa") {
		return true
	}
	for _, ext := range []string{".pem", ".key", ".p12", ".pfx"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return strings.Contains(lower, "credential") || strings.Contains(lower, "secret")
}

// gitIdentity is the user's git name and email, for the guest's commits.
// Values that could not be passed safely as environment variables are
// dropped.
func (s *Service) gitIdentity() (name, email string) {
	if s.GitIdentity == nil {
		return "", ""
	}
	name, email = s.GitIdentity()
	return cleanIdentity(name), cleanIdentity(email)
}

func cleanIdentity(value string) string {
	value = strings.TrimSpace(value)
	if strings.ContainsAny(value, "\x00\r\n") || len(value) > 256 {
		return ""
	}
	return value
}
