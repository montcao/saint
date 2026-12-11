package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGuestConfigReadsFromSelectedOpenDirectory(t *testing.T) {
	root := t.TempDir()
	selected := filepath.Join(root, "selected")
	writeFile(t, filepath.Join(selected, "guide.md"), "selected")
	dir, err := os.Open(selected)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()

	if err := os.Rename(selected, filepath.Join(root, "previous")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(selected, "guide.md"), "replacement")

	c := configCopier{dst: t.TempDir(), budget: guestConfigMaxTotal}
	c.copyFile(dir, "guide.md", "guide.md")
	data, err := os.ReadFile(filepath.Join(c.dst, "guide.md"))
	if err != nil || string(data) != "selected" {
		t.Fatalf("copied %q, err=%v", data, err)
	}
}

func TestGuestConfigFilteredSettingsCountTowardsTotalBudget(t *testing.T) {
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "settings.json"), `{"model":"test"}`)
	writeFile(t, filepath.Join(src, "CLAUDE.md"), "too much")
	dir, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()

	c := configCopier{dst: t.TempDir(), budget: 20}
	c.copyFile(dir, "settings.json", "settings.json")
	c.copyFile(dir, "CLAUDE.md", "CLAUDE.md")
	files := snapshotFiles(t, c.dst)
	if len(files) != 1 || files["settings.json"] == "" || c.budget < 0 {
		t.Fatalf("files %v, remaining budget %d", keys(files), c.budget)
	}
}

func TestGuestConfigBoundsDirectoryEntriesAndSkippedDiagnostics(t *testing.T) {
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "commands", "guide.md"), "approved")
	dir, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()

	c := configCopier{dst: t.TempDir(), budget: guestConfigMaxTotal, entries: maxSnapshotEntries}
	if err := c.copyDir(dir, "commands", "commands", 1); err == nil {
		t.Fatal("entry limit did not stop directory traversal")
	}
	c.entries = 0
	if err := c.copyDir(dir, "commands", "commands", maxSnapshotDepth+1); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxSnapshotSkips+10; i++ {
		c.skip(strings.Repeat("x", 300), "skipped")
	}
	if len(c.skipped) != maxSnapshotSkips+1 || c.skipped[0] == "" || len(c.skipped[1]) > 200 {
		t.Fatalf("skipped diagnostics not bounded: %d", len(c.skipped))
	}
}
