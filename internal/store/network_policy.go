package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

const maxPolicyRecord = 64 << 10

type networkPolicyRecord struct {
	Version   int           `json:"version"`
	SessionID string        `json:"session_id"`
	Policy    *EgressPolicy `json:"policy"`
}

// Records live outside guest mounts and survive row removal. In particular an
// older writer dropping an unknown JSON field must not turn a scoped session
// into a legacy one. These records protect current readers, not older proxies.
func (s *Store) policyRecordPath(id string) string {
	return filepath.Join(s.paths.Root, "network-policies", id+".json")
}

func privatePolicyInfo(info os.FileInfo, directory bool) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Getuid()) {
		return false
	}
	if directory {
		return info.IsDir() && info.Mode().Perm() == 0o700
	}
	return info.Mode().IsRegular() && info.Mode().Perm() == 0o600 && stat.Nlink == 1 && info.Size() <= maxPolicyRecord
}

func (s *Store) readPolicyRecord(id string) ([]byte, error) {
	path := s.policyRecordPath(id)
	dir, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	if !privatePolicyInfo(dir, true) {
		return nil, errors.New("unsafe policy record directory")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !privatePolicyInfo(info, false) {
		return nil, errors.New("unsafe policy record")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) || !privatePolicyInfo(opened, false) {
		return nil, errors.New("policy record changed during inspection")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxPolicyRecord+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxPolicyRecord {
		return nil, errors.New("policy record exceeds bound")
	}
	return data, nil
}

func (s *Store) rejectRetainedPolicyIdentity(id string) error {
	if !ValidSessionID(id) {
		return errors.New("invalid session identity")
	}
	_, err := s.readPolicyRecord(id)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect retained policy identity: %w", err)
	}
	return errors.New("session identity has a retained policy record; create a new session")
}

func (s *Store) checkEgressPolicyRecord(row Session, create bool) error {
	// Invalid legacy rows remain subject to the existing load warning behavior.
	if !ValidSessionID(row.ID) {
		if row.EgressPolicy != nil {
			return errors.New("invalid scoped session identity")
		}
		return nil
	}
	data, err := s.readPolicyRecord(row.ID)
	if row.EgressPolicy == nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errors.New("session policy record exists or is unreadable but row policy is missing; do not downgrade scoped state")
	}
	if e := row.EgressPolicy.Validate(); e != nil {
		return e
	}
	expected, _ := json.Marshal(networkPolicyRecord{Version: 1, SessionID: row.ID, Policy: row.EgressPolicy})
	if err == nil {
		// Byte equality also rejects duplicate keys, extra fields and ambiguous JSON.
		if !bytes.Equal(data, expected) {
			return errors.New("session policy record mismatch")
		}
		return nil
	}
	if !create || !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect required session policy record: %w", err)
	}
	path := s.policyRecordPath(row.ID)
	dir := filepath.Dir(path)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	// Persist the directory entry in the state root as well as its contents.
	root, err := os.Open(s.paths.Root)
	if err != nil {
		return err
	}
	syncRootErr := root.Sync()
	closeRootErr := root.Close()
	if err := errors.Join(syncRootErr, closeRootErr); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !privatePolicyInfo(info, true) {
		return errors.New("unsafe policy record directory")
	}
	// Exclusive publication precedes the session row. An interrupted write is
	// intentionally retained and fails closed; never repair or replace it here.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(expected)
	syncErr := f.Sync()
	closeErr := f.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
