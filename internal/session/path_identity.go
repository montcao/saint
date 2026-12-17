package session

import (
	"errors"
	"os"
	"path/filepath"
)

// directoryOverlap compares identities, not spellings: case-insensitive
// filesystems can expose the same directory through distinct resolved paths.
// Compare each endpoint against the other's ancestors, not all ancestors
// against each other (disjoint directories share a filesystem root).
func directoryOverlap(a, b string) (bool, error) {
	return directoryOverlapWithStat(a, b, os.Lstat)
}

func directoryOverlapWithStat(a, b string, stat func(string) (os.FileInfo, error)) (bool, error) {

	left, err := directoryChain(a, stat)
	if err != nil {
		return false, err
	}
	right, err := directoryChain(b, stat)
	if err != nil {
		return false, err
	}
	for _, info := range left {
		if os.SameFile(info, right[0]) {
			return true, nil
		}
	}
	for _, info := range right {
		if os.SameFile(info, left[0]) {
			return true, nil
		}
	}
	return false, nil
}

func directoryChain(path string, stat func(string) (os.FileInfo, error)) ([]os.FileInfo, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("directory path must be absolute")
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	var infos []os.FileInfo
	for {
		info, err := stat(path)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, errors.New("path ancestor is not a directory")
		}
		infos = append(infos, info)
		parent := filepath.Dir(path)
		if parent == path {
			return infos, nil
		}
		path = parent
	}
}
