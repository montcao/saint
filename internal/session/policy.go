package session

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/montcao/saint/internal/credential"
	"github.com/montcao/saint/internal/sandbox"
	"github.com/montcao/saint/internal/store"
)

func (r CreateRequest) Constrained() bool { return r.RequiredAuth != "" || r.Clean || r.Skills != nil }
func (r CreateRequest) validate() error {
	if r.RequiredAuth != "" && r.RequiredAuth != sandbox.AuthKey && r.RequiredAuth != sandbox.AuthSubscription {
		return errors.New("required auth must be key or subscription")
	}
	if r.Constrained() {
		switch r.Credential {
		case "", store.CredentialAPIKey, credential.ClaudeCodeSpec, "subscription":
		default:
			return errors.New("strict credential selector must be api-key, claude-code or subscription")
		}
	}
	return nil
}

// CredentialMetadata is intentionally independent of store.Session and source
// diagnostics. It contains no token, account, credential selector or host path.
type CredentialMetadata struct {
	Mode        string     `json:"mode"`
	Custody     string     `json:"custody"`
	ExpiresAt   *time.Time `json:"expires_at"`
	Constrained bool       `json:"constrained"`
	HostConfig  *bool      `json:"host_config"`
	Forwarding  string     `json:"forwarding"`
}

func metadata(mode string, expiry time.Time, constrained, share bool) CredentialMetadata {
	m := CredentialMetadata{Mode: mode, Custody: "host_proxy", Constrained: constrained, HostConfig: &share, Forwarding: "none"}
	if mode == sandbox.AuthSubscription {
		m.Custody = "guest"
	}
	if !expiry.IsZero() {
		m.ExpiresAt = &expiry
	}
	return m
}

// Preflight resolves credentials without image, network or VM operations. It
// is a point-in-time observation; Create always resolves again before use.
func (s *Service) Preflight(ctx context.Context, req CreateRequest) (CredentialMetadata, error) {
	if err := req.validate(); err != nil {
		return CredentialMetadata{}, err
	}
	cfg, err := s.Store.EnsureConfig()
	if err != nil {
		return CredentialMetadata{}, err
	}
	rt := req.Runtime
	if rt == "" {
		rt = cfg.DefaultRuntime
	}
	if rt == "" {
		rt = sandbox.RuntimeClaude
	}
	auth, err := s.chooseAuth(ctx, cfg, rt, req.Credential, req.RequiredAuth)
	if err != nil {
		return CredentialMetadata{}, err
	}
	return metadata(auth.Mode, auth.ExpiresAt, req.Constrained(), cfg.ShareClaudeConfig && !req.Clean), nil
}

func (s *Service) SessionMetadata(id string) (CredentialMetadata, error) {
	row, err := s.Find(id)
	if err != nil {
		return CredentialMetadata{}, err
	}
	mode, ok := row.ValidAuthMode()
	if !ok {
		return CredentialMetadata{}, errors.New("session credential policy is invalid")
	}
	share := row.Policy != nil && row.Policy.ShareConfig
	m := metadata(mode, row.CredentialExpiresAt, row.Policy != nil, share)
	if row.Policy == nil {
		m.HostConfig = nil
	}
	return m, nil
}

func (s *Service) chooseAuth(ctx context.Context, cfg store.Config, rt sandbox.Runtime, chosen, required string) (authChoice, error) {
	if chosen == "subscription" {
		chosen = cfg.CredentialSpec(store.CredentialClaudeSubscription)
		if chosen == "" {
			chosen = "keychain:claude-subscription"
		}
	}
	if required == "" {
		return s.resolveAuth(ctx, cfg, rt, chosen), nil
	}
	ctx, cancel := context.WithTimeout(ctx, credential.Timeout)
	defer cancel()
	if required != sandbox.AuthKey && required != sandbox.AuthSubscription {
		return authChoice{}, errors.New("invalid required credential mode")
	}
	if required == sandbox.AuthKey {
		if strings.TrimSpace(chosen) != "" && chosen != store.CredentialAPIKey {
			return authChoice{}, errors.New("credential selector conflicts with required key mode")
		}
		if err := s.requireKey(ctx, cfg, rt); err != nil {
			return authChoice{}, err
		}
		return authChoice{Mode: sandbox.AuthKey}, nil
	}
	if rt != sandbox.RuntimeClaude || chosen == store.CredentialAPIKey {
		return authChoice{}, errors.New("subscription mode is inconsistent with this request")
	}
	cfg.ProxyAuth = store.ProxyAuthSubscription
	a := s.resolveAuth(ctx, cfg, rt, chosen)
	if a.Mode != sandbox.AuthSubscription {
		return authChoice{}, errors.New("required subscription credential is unavailable; API fallback is forbidden")
	}
	a.Warning = ""
	return a, nil
}

func (s *Service) requireKey(ctx context.Context, cfg store.Config, rt sandbox.Runtime) error {
	failure := errors.New("required provider key is unavailable")
	if s.ProviderCredentials == nil {
		return failure
	}
	source, err := s.ProviderCredentials(cfg, rt)
	if err != nil || source == nil {
		return failure
	}
	ctx, cancel := context.WithTimeout(ctx, credential.Timeout)
	defer cancel()
	key, err := source.Get(ctx)
	if err != nil || strings.TrimSpace(key) == "" {
		return failure
	}
	return nil
}

func (s *Service) ValidateLaunch(ctx context.Context, id string) error {
	row, err := s.Find(id)
	if err != nil {
		return err
	}
	if row.Policy == nil {
		return nil
	}
	cfg, err := s.Store.EnsureConfig()
	if err != nil {
		return err
	}
	if err := s.validatePolicy(row, cfg); err != nil {
		return err
	}
	if s.CheckProxyPolicy == nil {
		return errors.New("strict session requires a compatible proxy")
	}
	if err := s.CheckProxyPolicy(ctx); err != nil {
		return err
	}
	if row.Policy.AuthMode == sandbox.AuthKey {
		return s.requireKey(ctx, cfg, row.Runtime)
	}
	if !row.CredentialExpiresAt.IsZero() && row.CredentialExpiresAt.Sub(s.now()) < MinCredentialLife {
		return errors.New("retained subscription credential is expired or near expiry; renew before attaching")
	}
	return nil
}

func (s *Service) validatePolicy(row store.Session, cfg store.Config) error {
	p := row.Policy
	if p == nil {
		return nil
	}
	if _, ok := row.ValidAuthMode(); !ok {
		return errors.New("session credential policy is invalid")
	}
	if err := s.validateStateIsolation(row.Repos); err != nil {
		return err
	}
	if p.ShareConfig {
		if !cfg.ShareClaudeConfig {
			return errors.New("host configuration sharing has been revoked")
		}
		name, email := s.gitIdentity()
		if p.IdentityHash != identityHash(p.GitName, p.GitEmail) || p.IdentityHash != identityHash(name, email) {
			return errors.New("git identity changed; create a new session after review")
		}
		if row.Runtime == sandbox.RuntimeClaude {
			digest, err := strictTree(s.guestConfigDir(row.ID), &treeBudget{bytes: guestConfigMaxTotal})
			if err != nil || digest != p.ConfigHash {
				return errors.New("retained configuration snapshot changed or is unavailable")
			}
		}
	} else if p.ConfigHash != "" || p.IdentityHash != "" || p.GitName != "" || p.GitEmail != "" {
		return errors.New("invalid isolated configuration policy")
	}
	budget := &treeBudget{bytes: guestConfigMaxTotal}
	for name, expected := range row.SkillHashes {
		if sandbox.ValidateSkillName(name) != nil {
			return errors.New("invalid retained skill")
		}
		digest, err := strictTree(s.skillSnapshot(row.ID, name), budget)
		if err != nil || digest != expected {
			return errors.New("retained skill snapshot changed or is unavailable")
		}
	}
	return nil
}

// Older records may predate the rule against mounting a parent of Saint state.
// Refuse private snapshots while any such recorded mount can expose them.
func (s *Service) validateStateIsolation(repos []sandbox.Repo) error {
	rows, err := s.Store.LoadSessions()
	if err != nil {
		return errors.New("session mount inventory unavailable")
	}
	all := append([]sandbox.Repo(nil), repos...)
	for _, row := range rows {
		all = append(all, row.Repos...)
	}
	state := s.Store.Paths().Root
	for _, repo := range all {
		overlap, err := directoryOverlap(repo.Path, state)
		if err != nil {
			return errors.New("cannot establish session state isolation")
		}
		if overlap {
			return errors.New("session state overlaps project mounts; remove the overlapping session first")
		}
	}
	return nil
}
