package session

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDirectoryOverlapIdentity(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(root, "state")
	alias := filepath.Join(root, "alias")
	child := filepath.Join(alias, "child")
	separate := filepath.Join(root, "separate")
	for _, path := range []string{state, child, separate} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	identity, err := os.Stat(state)
	if err != nil {
		t.Fatal(err)
	}
	// Model a second filesystem spelling with the same device/inode without
	// requiring a case-insensitive filesystem or privileged bind mounts.
	stat := func(path string) (os.FileInfo, error) {
		if path == alias {
			return identity, nil
		}
		return os.Stat(path)
	}
	for _, pair := range [][2]string{{alias, state}, {state, alias}, {child, state}, {state, child}, {root, state}, {state, state}} {
		overlap, err := directoryOverlapWithStat(pair[0], pair[1], stat)
		if err != nil || !overlap {
			t.Fatalf("overlap=%v error=%v", overlap, err)
		}
	}
	overlap, err := directoryOverlapWithStat(separate, state, stat)
	if err != nil || overlap {
		t.Fatalf("disjoint: overlap=%v error=%v", overlap, err)
	}
	broken := func(path string) (os.FileInfo, error) {
		if path == root {
			return nil, errors.New("inspection unavailable")
		}
		return stat(path)
	}
	if _, err := directoryOverlapWithStat(separate, state, broken); err == nil {
		t.Fatal("inspection failure accepted")
	}
	if _, err := directoryOverlap(filepath.Join(root, "missing"), state); err == nil {
		t.Fatal("missing path accepted")
	}
}

func TestDirectoryOverlapSymlink(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(root, "state")
	child := filepath.Join(state, "child")
	if err := os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(state, alias); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{alias, filepath.Join(alias, "child")} {
		overlap, err := directoryOverlap(path, state)
		if err != nil || !overlap {
			t.Fatalf("symlink overlap=%v error=%v", overlap, err)
		}
	}
}
