package session

import (
	"errors"
	"os"
	"syscall"
)

// Match the direct pane's lock, without holding the global store lock across
// credential resolution or runtime calls. Never replace the lock inode.
func (s *Service) lockPolicySession(id string) (func(), error) {
	f, err := os.OpenFile(s.Store.ProxyTokenPath(id), os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errors.New("session ownership lock unavailable")
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("invalid session ownership lock")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("session is busy; detach before renewing")
	}
	return func() { f.Close() }, nil
}

// strictMutationLock serializes destructive changes with renewal and the pane.
// A second lookup under the lock prevents use of a deleted/replaced record.
func (s *Service) strictMutationLock(id string) (func(), error) {
	rows, err := s.Store.LoadSessions()
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.ID != id || row.Policy == nil {
			continue
		}
		unlock, err := s.lockPolicySession(id)
		if err != nil {
			return nil, err
		}
		rows, err = s.Store.LoadSessions()
		if err == nil {
			for _, current := range rows {
				if current.ID == id && current.Policy != nil {
					return unlock, nil
				}
			}
		}
		unlock()
		return nil, errors.New("session changed while acquiring ownership")
	}
	return func() {}, nil
}
