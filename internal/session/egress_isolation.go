package session

import (
	"errors"

	"github.com/montcao/saint/internal/sandbox"
)

// Scoped egress is independently selectable: credential-policy guards cannot
// substitute for checking every recorded mount before private policy use.
func (s *Service) validateEgressStateIsolation(repos []sandbox.Repo) error {
	rows, err := s.Store.LoadSessions()
	if err != nil {
		return errors.New("session mount inventory unavailable")
	}
	all := append([]sandbox.Repo(nil), repos...)
	for _, row := range rows {
		all = append(all, row.Repos...)
	}
	for _, repo := range all {
		overlap, err := directoryOverlap(repo.Path, s.Store.Paths().Root)
		if err != nil {
			return errors.New("cannot establish session state isolation")
		}
		if overlap {
			return errors.New("session state overlaps project mounts; remove the overlapping session first")
		}
	}
	return nil
}
