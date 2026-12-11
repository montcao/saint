package session

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/montcao/saint/internal/sandbox"
	"github.com/montcao/saint/internal/store"
)

func TestPolicyTreeRejectsUnsafeOrUnboundedInputs(t *testing.T) {
	for _, kind := range []string{"symlink", "fifo", "file-size", "total-size", "entries", "depth"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "input")
			budget := &treeBudget{bytes: guestConfigMaxTotal}
			switch kind {
			case "symlink":
				if err := os.Symlink(t.TempDir(), path); err != nil {
					t.Fatal(err)
				}
			case "fifo":
				if err := syscall.Mkfifo(path, 0600); err != nil {
					t.Fatal(err)
				}
			case "file-size":
				f, err := os.Create(path)
				if err != nil {
					t.Fatal(err)
				}
				err = f.Truncate(guestConfigMaxFile + 1)
				f.Close()
				if err != nil {
					t.Fatal(err)
				}
			case "total-size":
				writeFile(t, path, "two")
				budget.bytes = 2
			case "entries":
				writeFile(t, path, "data")
				budget.entries = 8192
			case "depth":
				if err := os.MkdirAll(filepath.Join(root, strings.Repeat("d/", 65)), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := boundedTreeBudget(root, "", budget); err == nil {
				t.Fatal("unsafe tree accepted")
			}
		})
	}
}

func TestStrictPolicyRefusesAnOlderOverlappingMount(t *testing.T) {
	s, sb, req := policyService(t)
	old := store.Session{ID: "abc123", Repos: []sandbox.Repo{{Path: s.Store.Paths().Home}}}
	if err := s.Store.SaveSessions([]store.Session{old}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(t.Context(), req); err == nil || len(sb.networks) != 0 {
		t.Fatal("overlapping inventory permitted private snapshot creation")
	}
	if err := s.Store.SaveSessions(nil); err != nil {
		t.Fatal(err)
	}
	row, err := s.Create(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Store.SaveSessions([]store.Session{old, row}); err != nil {
		t.Fatal(err)
	}
	if err := s.ValidateLaunch(t.Context(), row.ID); err == nil {
		t.Fatal("overlapping inventory attached")
	}
}

func TestStateCannotBeMountedThroughAnAncestor(t *testing.T) {
	s, _ := newMountService(t, nil)
	// The overlap gate runs before mount allowlists and system-directory gates.
	if _, err := s.normalizeRepoPath(filepath.Dir(s.Store.Paths().Home)); err == nil || !strings.Contains(err.Error(), "overlap Saint state") {
		t.Fatalf("ancestor accepted: %v", err)
	}
}

func TestStrictAttachRequiresCompatibleProxy(t *testing.T) {
	s, _, req := policyService(t)
	row, err := s.Create(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	s.CheckProxyPolicy = nil
	if err := s.ValidateLaunch(t.Context(), row.ID); err == nil {
		t.Fatal("strict session accepted unknown proxy")
	}
}

func TestRelocatedStateCannotBeMounted(t *testing.T) {
	home := t.TempDir()
	project := filepath.Join(home, "project")
	root := filepath.Join(project, "state")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SAINT_HOME", root)
	st, err := store.NewFromEnv(home)
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{Store: st}
	for _, path := range []string{project, root} {
		if _, err := s.normalizeRepoPath(path); err == nil {
			t.Fatal("relocated state exposed")
		}
	}
}

func TestStrictTreeDetectsExecutablePermissionDrift(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "tool")
	writeFile(t, path, "reviewed")
	before, err := strictTree(root, &treeBudget{bytes: guestConfigMaxTotal})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	after, err := strictTree(root, &treeBudget{bytes: guestConfigMaxTotal})
	if err != nil {
		t.Fatal(err)
	}
	if before == after {
		t.Fatal("executable authority change not detected")
	}
}
