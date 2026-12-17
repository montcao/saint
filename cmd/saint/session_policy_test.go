package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/montcao/saint/internal/proxy"
	"github.com/montcao/saint/internal/sandbox"
	"github.com/montcao/saint/internal/session"
	"github.com/montcao/saint/internal/store"
)

type policyTransport struct{ calls *atomic.Int64 }

func (p policyTransport) RoundTrip(*http.Request) (*http.Response, error) {
	p.calls.Add(1)
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
}

func TestUncertainSessionMetadataCannotAuthorizeAPIKeyUse(t *testing.T) {
	for _, kind := range []string{"missing", "invalid-mode", "strict-mismatch", "duplicate", "corrupt", "cold-start"} {
		t.Run(kind, func(t *testing.T) {
			row := store.Session{ID: "abc123", Runtime: sandbox.RuntimeClaude, ProxyAuth: store.ProxyAuthSubscription, Policy: &store.SessionPolicy{Version: 1, AuthMode: store.ProxyAuthSubscription, Forwarding: "none"}}
			registry, token := newJournalTestRegistry(t, t.TempDir(), row)
			if registry.Auth(row.ID) != store.ProxyAuthSubscription {
				t.Fatal("fixture did not load")
			}
			if _, ok := registry.Lookup(token); !ok {
				t.Fatal("fixture token missing")
			}
			rows := []store.Session{row}
			switch kind {
			case "missing", "cold-start":
				rows = nil
			case "invalid-mode":
				rows[0].ProxyAuth = "invalid"
			case "strict-mismatch":
				rows[0].ProxyAuth = store.ProxyAuthKey
			case "duplicate":
				rows = append(rows, store.Session{ID: row.ID, ProxyAuth: store.ProxyAuthKey})
			}
			if err := registry.store.SaveSessions(rows); err != nil {
				t.Fatal(err)
			}
			if kind == "corrupt" {
				if err := os.WriteFile(registry.store.Paths().SessionsPath, []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			registry.authMu.Lock()
			registry.authLoadedAt = time.Time{}
			registry.authMu.Unlock()
			if kind == "cold-start" {
				registry = newTokenRegistry(registry.store)
			}
			var keys, upstream atomic.Int64
			anthropic, _ := url.Parse("https://api.anthropic.com")
			openai, _ := url.Parse("https://api.openai.com")
			key := func(context.Context) (string, error) { keys.Add(1); return "fixture-api-key", nil }
			p, err := proxy.New(proxy.Config{AnthropicURL: anthropic, OpenAIURL: openai, AnthropicKey: key, OpenAIKey: key, TokenLookup: registry.Lookup, SessionAuth: proxyAuthMode(registry), Transport: policyTransport{&upstream}})
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("POST", "/v1/messages", strings.NewReader("{}"))
			req.Header.Set("x-api-key", token)
			out := httptest.NewRecorder()
			p.ServeHTTP(out, req)
			if (out.Code != http.StatusForbidden && out.Code != http.StatusUnauthorized) || keys.Load() != 0 || upstream.Load() != 0 {
				t.Fatalf("status=%d keys=%d upstream=%d", out.Code, keys.Load(), upstream.Load())
			}
		})
	}
}

func TestInspectIsAnAllowlistedView(t *testing.T) {
	st := store.New(t.TempDir())
	row := store.Session{ID: "abc123", ProxyAuth: store.ProxyAuthSubscription, Credential: "private-account-fixture", Name: "private-name-fixture", Repos: []sandbox.Repo{{Path: "private-path-fixture"}}}
	if err := st.SaveSessions([]store.Session{row}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runSessionMetadata(&session.Service{Store: st}, []string{row.ID}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "private-") || !strings.Contains(out.String(), `"custody":"guest"`) || !strings.Contains(out.String(), `"host_config":null`) {
		t.Fatal(out.String())
	}
}

func TestStrictUnavailableCredentialsStopBeforeInteractiveSetup(t *testing.T) {
	st := store.New(t.TempDir())
	svc := &session.Service{Store: st}
	deps := sessionDeps{svc: svc}
	// All setup/runtime callbacks are absent: reaching one would panic rather
	// than silently opening a prompt or preparing an image after refusal.
	err := startAndAttach(t.Context(), deps, nil, io.Discard, session.CreateRequest{RequiredAuth: sandbox.AuthSubscription, Clean: true})
	if err == nil || !strings.Contains(err.Error(), "API fallback is forbidden") {
		t.Fatalf("unexpected result: %v", err)
	}
}
