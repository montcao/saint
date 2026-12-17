package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/montcao/saint/internal/sandbox"
	"github.com/montcao/saint/internal/store"
)

func TestEgressPolicyPersistsAcrossDefaultsAndRenewal(t *testing.T) {
	svc, base, repo := newEgressService(t)
	sb := &versionSandbox{recordingSandbox: base, version: "2.1.3"}
	svc.Sandbox = sb
	svc.RequireSessionPolicy = func(context.Context) error { return nil }
	policy, _ := store.NewEgressPolicy("deny", "none", []string{"allowed.example"})
	original := policy.Identity
	row, err := svc.Create(t.Context(), CreateRequest{Runtime: sandbox.RuntimeClaude, Repos: []sandbox.Repo{{Path: repo}}, EgressPolicy: policy})
	if err != nil {
		t.Fatal(err)
	}
	policy.Allow[0] = "mutated.example"
	cfg, _ := svc.Store.EnsureConfig()
	cfg.ProxyAllowHosts = []string{"outside.example"}
	if err := svc.Store.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	saved, err := svc.Find(row.ID)
	if err != nil || saved.EgressPolicy.Identity != original || saved.EgressPolicy.Validate() != nil {
		t.Fatal("saved policy changed")
	}
	if err := svc.Store.UpdateSession(row.ID, func(s *store.Session) { s.EgressPolicy = nil }); err == nil {
		t.Fatal("policy mutation accepted")
	}
	renewed, err := svc.RenewCredential(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if renewed.EgressPolicy.Identity != original {
		t.Fatal("renewal changed policy")
	}
	svc.RequireSessionPolicy = func(context.Context) error { return errors.New("old proxy") }
	if err := svc.Start(t.Context(), row.ID); err == nil {
		t.Fatal("old proxy started scoped session")
	}
	if _, err := svc.DirectAttachCmd(t.Context(), row.ID); err == nil {
		t.Fatal("old proxy attached scoped session")
	}
}
func TestEgressPolicyValidationBeforeRuntimeEffects(t *testing.T) {
	svc, base, repo := newEgressService(t)
	sb := &versionSandbox{recordingSandbox: base, version: "2.1.3"}
	svc.Sandbox = sb
	policy, _ := store.NewEgressPolicy("deny", "none", nil)
	policy.Identity = "invalid"
	called := false
	svc.RequireSessionPolicy = func(context.Context) error { called = true; return nil }
	if _, err := svc.Create(t.Context(), CreateRequest{Repos: []sandbox.Repo{{Path: repo}}, EgressPolicy: policy}); err == nil {
		t.Fatal("invalid policy accepted")
	}
	if called || sb.calls > 0 || len(base.networks) > 0 {
		t.Fatal("invalid policy caused effects")
	}
	policy, _ = store.NewEgressPolicy("deny", "none", nil)
	svc.RequireSessionPolicy = nil
	if _, err := svc.Create(t.Context(), CreateRequest{Repos: []sandbox.Repo{{Path: repo}}, EgressPolicy: policy}); err == nil {
		t.Fatal("unknown proxy accepted")
	}
}

func TestEgressOnlyPolicyRejectsLegacyOverlappingMount(t *testing.T) {
	svc, base, repo := newEgressService(t)
	sb := &versionSandbox{recordingSandbox: base, version: "2.1.3"}
	svc.Sandbox = sb
	policy, _ := store.NewEgressPolicy("deny", "none", nil)
	checked := 0
	svc.RequireSessionPolicy = func(context.Context) error { checked++; return nil }
	row, err := svc.Create(t.Context(), CreateRequest{Runtime: sandbox.RuntimeClaude, Repos: []sandbox.Repo{{Path: repo}}, EgressPolicy: policy})
	if err != nil {
		t.Fatal(err)
	}
	// A legacy row can predate parent-mount restrictions. No credential policy
	// is involved in this test; scoped egress must independently refuse it.
	alias := filepath.Join(t.TempDir(), "legacy-alias")
	if err := os.Symlink(filepath.Dir(svc.Store.Paths().Root), alias); err != nil {
		t.Fatal(err)
	}
	if err := svc.Store.AddSession(store.Session{ID: "legacy-overlap", Repos: []sandbox.Repo{{Path: alias}}}); err != nil {
		t.Fatal(err)
	}
	checked = 0
	calls := sb.calls
	networks := len(base.networks)
	if _, err := svc.Create(t.Context(), CreateRequest{Runtime: sandbox.RuntimeClaude, Repos: []sandbox.Repo{{Path: repo}}, EgressPolicy: policy}); err == nil {
		t.Fatal("created over legacy mount")
	}
	if err := svc.Start(t.Context(), row.ID); err == nil {
		t.Fatal("started over legacy mount")
	}
	if _, err := svc.DirectAttachCmd(t.Context(), row.ID); err == nil {
		t.Fatal("attached over legacy mount")
	}
	if _, err := svc.RenewCredential(t.Context(), row.ID); err == nil {
		t.Fatal("renewed over legacy mount")
	}
	if checked != 0 || sb.calls != calls || len(base.networks) != networks {
		t.Fatal("unsafe state reached downstream effects")
	}
}
