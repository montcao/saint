package session

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/montcao/saint/internal/sandbox"
)

// boundedTree hashes a confined regular-file tree, optionally copying the same
// bytes into a private snapshot. Counts, bytes and descriptors are bounded.
type treeBudget struct {
	bytes   int64
	entries int
	strict  bool
}

func boundedTree(src, dst string) (string, error) {
	return boundedTreeBudget(src, dst, &treeBudget{bytes: guestConfigMaxTotal})
}
func strictTree(src string, budget *treeBudget) (string, error) {
	budget.strict = true
	return boundedTreeBudget(src, "", budget)
}

func boundedTreeBudget(src, dst string, budget *treeBudget) (string, error) {
	info, err := os.Lstat(src)
	if err != nil || !info.IsDir() {
		return "", errors.New("configuration directory unavailable")
	}
	root, err := os.OpenRoot(src)
	if err != nil {
		return "", err
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		return "", errors.New("configuration root changed")
	}
	var entries []string
	var walk func(string, int) error
	walk = func(rel string, depth int) error {
		if depth > 64 {
			return errors.New("configuration tree too deep")
		}
		dir, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer dir.Close()
		stat, err := dir.Stat()
		if err != nil || !stat.IsDir() {
			return errors.New("configuration directory changed")
		}
		if dst != "" {
			if err := os.MkdirAll(filepath.Join(dst, rel), 0700); err != nil {
				return err
			}
		}
		for {
			batch, readErr := dir.ReadDir(128)
			for _, d := range batch {
				budget.entries++
				if budget.entries > 8192 {
					return errors.New("configuration has too many entries")
				}
				if d.Type()&fs.ModeSymlink != 0 {
					return errors.New("configuration contains a symlink")
				}
				if strings.ContainsAny(d.Name(), "\r\n\x00") {
					return errors.New("configuration filename contains a control character")
				}
				path := filepath.Join(rel, d.Name())
				if d.IsDir() {
					if err := walk(path, depth+1); err != nil {
						return err
					}
					continue
				}
				f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
				if err != nil {
					return err
				}
				data, mode, err := readPolicyFile(f, budget.bytes)
				if err != nil {
					return err
				}
				budget.bytes -= int64(len(data))
				sum := sha256.Sum256(data)
				record := path + " " + hex.EncodeToString(sum[:])
				if budget.strict {
					record = fmt.Sprintf("%q %03o %s", path, mode.Perm()&0111, hex.EncodeToString(sum[:]))
				}
				entries = append(entries, record)
				if dst != "" {
					if err := os.WriteFile(filepath.Join(dst, path), data, 0600|mode.Perm()&0111); err != nil {
						return err
					}
				}
			}
			if readErr == io.EOF {
				return nil
			}
			if readErr != nil {
				return readErr
			}
		}
	}
	err = walk(".", 0)
	if err != nil {
		return "", err
	}
	sort.Strings(entries)
	h := sha256.New()
	for _, e := range entries {
		fmt.Fprintln(h, e)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func readPolicyFile(f *os.File, budget int64) ([]byte, fs.FileMode, error) {
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() || info.Size() > guestConfigMaxFile || info.Size() > budget {
		return nil, 0, errors.New("configuration file is not bounded regular data")
	}
	data, err := io.ReadAll(io.LimitReader(f, min(int64(guestConfigMaxFile), budget)+1))
	if err != nil || int64(len(data)) > budget || len(data) > guestConfigMaxFile {
		return nil, 0, errors.New("configuration exceeds byte limit")
	}
	return data, info.Mode(), nil
}

func (s *Service) skillSnapshot(id, name string) string {
	return filepath.Join(s.Store.Paths().GuestConfigDir, id, "skills", name)
}

func (s *Service) snapshotSkills(id string, mounts []sandbox.SkillMount) ([]sandbox.SkillMount, error) {
	out := make([]sandbox.SkillMount, 0, len(mounts))
	budget := &treeBudget{bytes: guestConfigMaxTotal, strict: true}
	for _, m := range mounts {
		dest := s.skillSnapshot(id, m.Name)
		digest, err := boundedTreeBudget(m.Path, dest, budget)
		if err != nil || digest != m.Hash {
			return nil, errors.New("skill changed or cannot be snapshotted")
		}

		m.Hash = digest
		m.Path = dest
		out = append(out, m)
	}
	return out, nil
}

func identityHash(name, email string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{name, email}, "\x00")))
	return hex.EncodeToString(sum[:])
}
