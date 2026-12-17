package store

import "github.com/montcao/saint/internal/sandbox"

// SessionPolicy freezes caller constraints. Nil preserves legacy behavior.
// This host-private record is not a controller response: it includes digests
// and source metadata which must not be copied into public status output.
type SessionPolicy struct {
	Version      int    `json:"version"`
	AuthMode     string `json:"auth_mode"`
	Clean        bool   `json:"clean"`
	ShareConfig  bool   `json:"share_config"`
	ConfigHash   string `json:"config_hash,omitempty"`
	GitName      string `json:"git_name,omitempty"`
	GitEmail     string `json:"git_email,omitempty"`
	IdentityHash string `json:"identity_hash,omitempty"`
	Forwarding   string `json:"forwarding"`
}

// ValidAuthMode distinguishes a legacy absent mode from an unknown mode or
// a record inconsistent with its saved constraint. Unknown never means key.
func (s Session) ValidAuthMode() (string, bool) {
	mode := s.ProxyAuth
	if mode == "" && s.Policy == nil {
		mode = ProxyAuthKey
	}
	if mode != ProxyAuthKey && mode != ProxyAuthSubscription {
		return "", false
	}
	if p := s.Policy; p != nil {
		if (s.Runtime != sandbox.RuntimeClaude && s.Runtime != sandbox.RuntimeCodex) || (mode == ProxyAuthSubscription && s.Runtime != sandbox.RuntimeClaude) || p.Version != 1 || p.AuthMode != mode || p.Forwarding != "none" || (p.Clean && p.ShareConfig) {
			return "", false
		}
	}
	return mode, true
}
