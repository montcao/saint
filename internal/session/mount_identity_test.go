package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/montcao/saint/internal/sandbox"
	"github.com/montcao/saint/internal/store"
)

func caseAlias(t *testing.T, path string) string {
	t.Helper()
	alias := filepath.Join(filepath.Dir(path), strings.ToUpper(filepath.Base(path)))
	a, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.Stat(alias)
	if err != nil || !os.SameFile(a, b) {
		t.Skip("requires case-insensitive filesystem")
	}
	return alias
}

func TestStateIdentityExclusions(t *testing.T) {
	home := t.TempDir()
	parent := filepath.Join(home, "protected")
	root := filepath.Join(parent, "state")
	child := filepath.Join(root, "snapshot")
	if err := os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(store.StateDirEnv, root)
	st, err := store.NewFromEnv(home)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.EnsureConfig(); err != nil {
		t.Fatal(err)
	}
	svc := &Service{Store: st}
	paths := []string{parent, root, child}
	for _, path := range paths {
		if _, err := svc.normalizeRepoPath(path); err == nil {
			t.Error("protected alias accepted by ordinary mount path")
		}
		if err := svc.validateStateIsolation([]sandbox.Repo{{Path: path}}); err == nil {
			t.Error("protected alias accepted by strict policy")
		}
	}
	t.Run("case aliases", func(t *testing.T) {
		for _, path := range []string{caseAlias(t, parent), caseAlias(t, root), filepath.Join(caseAlias(t, root), "snapshot")} {
			if _, err := svc.normalizeRepoPath(path); err == nil {
				t.Error("protected alias accepted")
			}
			if err := svc.validateStateIsolation([]sandbox.Repo{{Path: path}}); err == nil {
				t.Error("strict alias accepted")
			}
		}
	})
	project := gitRepo(t, filepath.Join(home, "project"))
	if _, err := svc.normalizeRepoPath(project); err != nil {
		t.Fatalf("disjoint project denied: %v", err)
	}
	if err := svc.validateStateIsolation([]sandbox.Repo{{Path: project}}); err != nil {
		t.Fatal(err)
	}
	if err := st.AddSession(store.Session{ID: "legacy", Repos: []sandbox.Repo{{Path: paths[0]}}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.validateStateIsolation([]sandbox.Repo{{Path: project}}); err == nil {
		t.Fatal("legacy alias mount not detected")
	}
}

func TestOptionalExclusionAndRequiredState(t *testing.T) {
	svc, home := newMountService(t, nil)
	project := gitRepo(t, filepath.Join(home, "project"))
	optional := filepath.Join(home, ".ssh")
	if err := os.Symlink(filepath.Join(home, "missing"), optional); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.normalizeRepoPath(project); err != nil {
		t.Fatalf("optional absent target blocked ordinary launch: %v", err)
	}
	if excludedMount(project, optional, true, true) {
		t.Fatal("optional dangling target denied")
	}
	if !stateDenied(project, optional) {
		t.Fatal("required missing state allowed")
	}
	if err := os.Remove(optional); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(optional, optional); err != nil {
		t.Fatal(err)
	}
	if !excludedMount(project, optional, true, true) {
		t.Fatal("symlink loop allowed")
	}
	if _, err := svc.normalizeRepoPath(project); err == nil {
		t.Fatal("uncertain exclusion allowed ordinary launch")
	}
}

func TestIdentityInspectionErrorsDeny(t *testing.T) {
	root := t.TempDir()
	project := gitRepo(t, filepath.Join(root, "project"))
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{file, filepath.Join(file, "child")} {
		if !excludedMount(project, bad, true, true) || !stateDenied(project, bad) || underPath(project, bad) {
			t.Fatal("uninspectable directory did not fail closed")
		}
	}
	blocked := filepath.Join(root, "blocked")
	if err := os.MkdirAll(filepath.Join(blocked, "child"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(blocked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(blocked, 0700) })
	target := filepath.Join(blocked, "child")
	if _, err := os.Stat(target); err == nil {
		t.Skip("process can inspect mode-zero directory")
	}
	if !excludedMount(project, target, true, true) || !stateDenied(project, target) || underPath(project, target) {
		t.Fatal("permission uncertainty allowed")
	}
}

func TestIdentityAllowlistIsDirectional(t *testing.T) {
	root := t.TempDir()
	child := gitRepo(t, filepath.Join(root, "project"))
	t.Run("case alias", func(t *testing.T) {
		if !underPath(caseAlias(t, child), child) {
			t.Fatal("valid alias denied")
		}
	})
	if !underPath(child, root) {
		t.Fatal("valid alias or descendant denied")
	}
	if underPath(root, child) {
		t.Fatal("allowlist granted an ancestor")
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(child, link); err != nil {
		t.Fatal(err)
	}
	if !stateDenied(link, child) {
		t.Fatal("symlink state alias allowed")
	}
}

func stateDenied(a, b string) bool {
	overlap, err := directoryOverlap(a, b)
	return err != nil || overlap
}
