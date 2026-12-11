package session

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/montcao/saint/internal/credential"
	"github.com/montcao/saint/internal/sandbox"
	"github.com/montcao/saint/internal/store"
)

func policyService(t *testing.T) (*Service, *recordingSandbox, CreateRequest) {
	t.Helper()
	s, sb, repo := newEgressService(t)
	s.ProviderCredentials = func(store.Config, sandbox.Runtime) (credential.Source, error) {
		return stubSource{value: "fixture-api-key"}, nil
	}
	s.CheckProxyPolicy = func(context.Context) error { return nil }
	return s, sb, CreateRequest{Repos: []sandbox.Repo{{Path: repo}}, RequiredAuth: sandbox.AuthKey}
}

func TestRequiredSubscriptionNeverUsesAvailableAPIKey(t *testing.T) {
	for _, source := range []stubSource{{err: errors.New("private-account-fixture")}, {value: ""}, {value: "token", inspect: true, status: credential.Status{Present: true, ExpiresAt: time.Now().Add(-time.Hour)}}} {
		s, base, req := policyService(t)
		sb := &versionSandbox{recordingSandbox: base, version: "2.1.3"}
		s.Sandbox = sb
		req.RequiredAuth = sandbox.AuthSubscription
		s.Credentials = sourceFor(source)
		_, err := s.Create(t.Context(), req)
		if err == nil || strings.Contains(err.Error(), "private-account") {
			t.Fatalf("unsafe failure: %v", err)
		}
		if sb.calls != 0 || len(base.networks) != 0 || base.opts.AuthMode != "" {
			t.Fatal("credential refusal occurred after runtime effects")
		}
	}
}

func TestRequiredModeOverridesPreferencesAndRenewalKeepsSource(t *testing.T) {
	s, sb, req := policyService(t)
	now := time.Now()
	s.Now = func() time.Time { return now }
	cfg, _ := s.Store.EnsureConfig()
	cfg.ProxyAuth = store.ProxyAuthKey
	if err := s.Store.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	s.Credentials = sourceFor(stubSource{value: "fixture-token", inspect: true, status: credential.Status{Present: true, ExpiresAt: now.Add(time.Hour)}})
	req.RequiredAuth = sandbox.AuthSubscription
	row, err := s.Create(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if row.Policy == nil || sb.opts.AuthMode != sandbox.AuthSubscription || row.Credential == "" {
		t.Fatal("required mode or concrete source not retained")
	}
	// The guest token is expired even if a fresh source is now available.
	now = now.Add(2 * time.Hour)
	s.Credentials = func(spec string) (credential.Source, error) {
		if spec != row.Credential {
			t.Fatalf("renew source changed: %q", spec)
		}
		return stubSource{value: "refreshed", inspect: true, status: credential.Status{Present: true, ExpiresAt: now.Add(time.Hour)}}, nil
	}
	if err := s.ValidateLaunch(t.Context(), row.ID); err == nil {
		t.Fatal("expired guest token attached")
	}
	cfg.DefaultCredential = store.CredentialAPIKey
	if err := s.Store.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	renewed, err := s.RenewCredential(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if renewed.ProxyAuth != sandbox.AuthSubscription || sb.opts.SubscriptionToken != "refreshed" {
		t.Fatal("renew changed billing")
	}
	s.Credentials = sourceFor(stubSource{err: errors.New("unavailable")})
	sb.removed = false
	if _, err := s.RenewCredential(t.Context(), row.ID); err == nil || sb.removed {
		t.Fatal("failed renewal modified VM")
	}
}

func TestCleanAndExplicitEmptySkillsSurviveDefaultsChanging(t *testing.T) {
	for _, clean := range []bool{false, true} {
		s, sb, req := policyService(t)
		cfg, _ := s.Store.EnsureConfig()
		cfg.DefaultSkills = []string{"missing-default"}
		cfg.ShareClaudeConfig = clean
		if err := s.Store.SaveConfig(cfg); err != nil {
			t.Fatal(err)
		}
		req.Clean = clean
		if !clean {
			req.Skills = []string{}
		}
		row, err := s.Create(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if len(sb.opts.SkillMounts) != 0 || sb.opts.ClaudeConfigDir != "" || sb.opts.GitName != "" {
			t.Fatal("inherited authority")
		}
		cfg.ShareClaudeConfig = true
		cfg.DefaultSkills = []string{"another-missing-default"}
		if err := s.Store.SaveConfig(cfg); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RenewCredential(t.Context(), row.ID); err != nil {
			t.Fatal(err)
		}
		if len(sb.opts.SkillMounts) != 0 || sb.opts.ClaudeConfigDir != "" || sb.opts.GitName != "" {
			t.Fatal("renew inherited changed defaults")
		}
	}
}

func TestStrictSkillsUseRetainedSnapshotsAndRejectTampering(t *testing.T) {
	s, sb, req := policyService(t)
	cfg, _ := s.Store.EnsureConfig()
	path := writeSkill(t, cfg.SkillsRootOrDefault(s.Store.Paths().Home), "review", map[string]string{"SKILL.md": "reviewed"})
	cfg.Skills = map[string]string{"review": path}
	cfg.DefaultSkills = []string{"review"}
	if err := s.Store.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	row, err := s.Create(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	frozen := sb.opts.SkillMounts[0].Path
	if frozen == path || underPath(frozen, s.Store.Paths().SessionsDir) {
		t.Fatal("skill not private")
	}
	writeFile(t, filepath.Join(path, "SKILL.md"), "unreviewed host change")
	if _, err := s.RenewCredential(t.Context(), row.ID); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(frozen, "SKILL.md")); err != nil || string(data) != "reviewed" {
		t.Fatal("snapshot changed")
	}
	writeFile(t, filepath.Join(frozen, "SKILL.md"), "tampered")
	if err := s.Start(t.Context(), row.ID); err == nil {
		t.Fatal("tampered skill started")
	}
	if _, err := s.DirectAttachCmd(t.Context(), row.ID); err == nil {
		t.Fatal("tampered skill attached")
	}
	if _, err := s.AttachCmd(row.ID); err == nil {
		t.Fatal("legacy attach bypass")
	}
	sb.removed = false
	if _, err := s.RenewCredential(t.Context(), row.ID); err == nil || sb.removed {
		t.Fatal("tampered skill renewed")
	}
}

func TestStrictConfigDriftAndRevocationFailBeforeReplacement(t *testing.T) {
	s, sb, req := policyService(t)
	cfg, _ := s.Store.EnsureConfig()
	cfg.ShareClaudeConfig = true
	if err := s.Store.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	s.HostClaudeDir = hostClaude(t)
	identity := "fixture-author"
	s.GitIdentity = func() (string, string) { return identity, "fixture-identity" }
	row, err := s.Create(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	identity = "changed"
	if _, err := s.RenewCredential(t.Context(), row.ID); err == nil || sb.removed {
		t.Fatal("identity drift accepted")
	}
	identity = "fixture-author"
	cfg.ShareClaudeConfig = false
	if err := s.Store.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if err := s.ValidateLaunch(t.Context(), row.ID); err == nil {
		t.Fatal("revoked sharing attached")
	}
	cfg.ShareClaudeConfig = true
	if err := s.Store.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(s.guestConfigDir(row.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RenewCredential(t.Context(), row.ID); err == nil || sb.removed {
		t.Fatal("missing snapshot replaced VM")
	}
}

func TestStrictRenewalExcludesAnAttachedPane(t *testing.T) {
	s, sb, req := policyService(t)
	row, err := s.Create(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := s.lockPolicySession(row.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := s.RenewCredential(t.Context(), row.ID); err == nil || sb.removed {
		t.Fatal("concurrent renewal modified VM")
	}
}

func TestMetadataAndStrictErrorsNeverExposeCredentialIdentity(t *testing.T) {
	s, _, req := policyService(t)
	req.RequiredAuth = sandbox.AuthSubscription
	req.Credential = credential.ClaudeCodeSpec
	s.Credentials = sourceFor(stubSource{value: "private-token-fixture"})
	row, err := s.Create(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.SessionMetadata(row.ID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "private-") || strings.Contains(string(data), "credential") || m.Custody != "guest" || m.ExpiresAt != nil {
		t.Fatalf("unsafe metadata: %s", data)
	}
	s.Credentials = sourceFor(stubSource{err: errors.New("private-token-fixture private-account-fixture")})
	if _, err := s.Preflight(t.Context(), req); err == nil || strings.Contains(err.Error(), "private-") {
		t.Fatal("unsafe preflight failure")
	}
}

func TestStrictProviderAndRuntimeMismatch(t *testing.T) {
	s, _, req := policyService(t)
	req.Runtime = sandbox.RuntimeCodex
	req.RequiredAuth = sandbox.AuthSubscription
	if _, err := s.Preflight(t.Context(), req); err == nil {
		t.Fatal("codex subscription accepted")
	}
	req.RequiredAuth = sandbox.AuthKey
	s.ProviderCredentials = func(store.Config, sandbox.Runtime) (credential.Source, error) {
		return nil, errors.New("private-source")
	}
	if _, err := s.Preflight(t.Context(), req); err == nil || strings.Contains(err.Error(), "private-source") {
		t.Fatal("key unavailable accepted or leaked")
	}
}

func TestStrictSelectorsCannotReadArbitraryHostSources(t *testing.T) {
	for _, selector := range []string{"keychain:unapproved", "cmd:unapproved", "op://unapproved", "unapproved"} {
		s, _, req := policyService(t)
		req.RequiredAuth = sandbox.AuthSubscription
		req.Credential = selector
		called := false
		s.Credentials = func(string) (credential.Source, error) { called = true; return stubSource{value: "secret"}, nil }
		if _, err := s.Preflight(t.Context(), req); err == nil || called {
			t.Fatal("unapproved source resolved")
		}
		if _, err := s.Create(t.Context(), req); err == nil || called {
			t.Fatal("unapproved source created")
		}
	}
}

func TestExplicitEmptySkillsAlsoExcludesSharedClaudeSkills(t *testing.T) {
	s, sb, req := policyService(t)
	cfg, _ := s.Store.EnsureConfig()
	cfg.ShareClaudeConfig = true
	if err := s.Store.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	s.HostClaudeDir = hostClaude(t)
	writeFile(t, filepath.Join(s.HostClaudeDir, "skills", "inherited", "SKILL.md"), "unselected")
	req.Skills = []string{}
	row, err := s.Create(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(sb.opts.ClaudeConfigDir, "skills")); !os.IsNotExist(err) {
		t.Fatalf("inherited skills copied: %v", err)
	}
	if _, err := s.RenewCredential(t.Context(), row.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(sb.opts.ClaudeConfigDir, "skills")); !os.IsNotExist(err) {
		t.Fatalf("inherited skills renewed: %v", err)
	}
}

type heldCreateSandbox struct {
	*recordingSandbox
	entered chan struct{}
	release chan struct{}
}

func (b *heldCreateSandbox) Create(ctx context.Context, name string, rt sandbox.Runtime, repos []sandbox.Repo, sessionDir, proxyURL string, opts sandbox.CreateOptions) error {
	close(b.entered)
	<-b.release
	return b.recordingSandbox.Create(ctx, name, rt, repos, sessionDir, proxyURL, opts)
}

func TestStrictRenewalSerializesDeleteAndStart(t *testing.T) {
	s, base, req := policyService(t)
	row, err := s.Create(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	sb := &heldCreateSandbox{recordingSandbox: base, entered: make(chan struct{}), release: make(chan struct{})}
	s.Sandbox = sb
	done := make(chan error, 1)
	go func() { _, err := s.RenewCredential(t.Context(), row.ID); done <- err }()
	<-sb.entered
	deleteErr := s.Delete(t.Context(), row.ID)
	startErr := s.Start(t.Context(), row.ID)
	close(sb.release)
	renewErr := <-done
	if deleteErr == nil || startErr == nil || renewErr != nil {
		t.Fatalf("delete=%v start=%v renew=%v", deleteErr, startErr, renewErr)
	}
	if _, err := s.Find(row.ID); err != nil {
		t.Fatal("renewed record lost")
	}
	if _, err := os.Stat(s.Store.ProxyTokenPath(row.ID)); err != nil {
		t.Fatal("ownership inode lost")
	}
}

type failedRemoveSandbox struct{ *recordingSandbox }

func (b *failedRemoveSandbox) Remove(context.Context, string) error {
	return errors.New("runtime removal unknown")
}

func TestStrictDeleteRetainsStateAfterInconclusiveRemoval(t *testing.T) {
	s, base, req := policyService(t)
	row, err := s.Create(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	s.Sandbox = &failedRemoveSandbox{base}
	if err := s.Delete(t.Context(), row.ID); err == nil {
		t.Fatal("ambiguous removal erased state")
	}
	if _, err := s.Find(row.ID); err != nil {
		t.Fatal("record removed")
	}
	if _, err := os.Stat(s.Store.ProxyTokenPath(row.ID)); err != nil {
		t.Fatal("ownership inode removed")
	}
}
