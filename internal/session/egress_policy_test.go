package session

import (
	"context"
	"testing"

	"github.com/montcao/saint/internal/sandbox"
	"github.com/montcao/saint/internal/store"
)

func TestCreatePolicySnapshotBeforeEffects(t *testing.T) {
	svc, sb, repo := newEgressService(t)
	input := &store.EgressPolicy{Version: 1, Allow: []string{"example.com"}, Unknown: "deny"}
	called := false
	svc.RequireSessionPolicy = func(context.Context) error { called = true; input.Allow[0] = "changed.com"; return nil }
	created, err := svc.Create(context.Background(), CreateRequest{Repos: []sandbox.Repo{{Path: repo}}, EgressPolicy: input})
	if err != nil {
		t.Fatal(err)
	}
	if !called || len(sb.networks) != 1 {
		t.Fatal("creation did not run")
	}
	if created.EgressPolicy.Allow[0] != "example.com" {
		t.Fatal("caller mutation affected snapshot")
	}
	rows, err := svc.Store.LoadSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].EgressPolicy.Identity != created.EgressPolicy.Identity || rows[0].EgressPolicy.Allow[0] != "example.com" {
		t.Fatal("snapshot not persisted")
	}
}

func TestCreatePolicyRejectsBeforeEffects(t *testing.T) {
	for _, unsupported := range []bool{false, true} {
		svc, sb, repo := newEgressService(t)
		p := &store.EgressPolicy{Version: 1, Unknown: "deny"}
		if !unsupported {
			p.Version = 99
			svc.RequireSessionPolicy = func(context.Context) error { t.Error("capability checked before validation"); return nil }
		}
		if _, err := svc.Create(context.Background(), CreateRequest{Repos: []sandbox.Repo{{Path: repo}}, EgressPolicy: p}); err == nil {
			t.Fatal("accepted invalid or unsupported policy")
		}
		if len(sb.networks) != 0 {
			t.Fatal("network created before rejection")
		}
		rows, err := svc.Store.LoadSessions()
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 0 {
			t.Fatal("session persisted before rejection")
		}
	}
}
