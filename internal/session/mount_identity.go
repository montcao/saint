package session

import (
	"errors"
	"os"
)

func identityContains(chain []os.FileInfo, root os.FileInfo) bool {
	for _, info := range chain {
		if os.SameFile(info, root) {
			return true
		}
	}
	return false
}

// underPath is an allowlist predicate: unknown never grants access.
func underPath(path, root string) bool {
	a, err := directoryChain(path, os.Lstat)
	if err != nil {
		return false
	}
	b, err := directoryChain(root, os.Lstat)
	if err != nil {
		return false
	}
	return identityContains(a, b[0])
}

// Optional exclusions may be absent, including a dangling optional symlink.
// EACCES, ELOOP, ENOTDIR and other uncertain states remain denied. This exception
// must not be used for required state, snapshots or ownership records.
func excludedMount(path, root string, descendants, optional bool) bool {
	b, err := directoryChain(root, os.Lstat)
	if err != nil {
		return !optional || !errors.Is(err, os.ErrNotExist)
	}
	a, err := directoryChain(path, os.Lstat)
	if err != nil {
		return true
	}
	if descendants {
		return identityContains(a, b[0])
	}
	return os.SameFile(a[0], b[0])
}
