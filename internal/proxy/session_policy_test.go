package proxy

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/montcao/saint/internal/store"
)

func TestSessionPolicyIsolationAndPrecedence(t *testing.T) {
	source := &store.EgressPolicy{Version: 1, Allow: []string{"one.example"}, Unknown: "deny"}
	one, err := source.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	two, err := (&store.EgressPolicy{Version: 1, Allow: []string{"two.example"}, Unknown: "deny"}).Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	source.Allow[0] = "github.com"
	f := &forwarder{cfg: ForwardConfig{Enforce: false, SessionPolicy: func(id string) (*store.EgressPolicy, error) {
		switch id {
		case "one":
			return one, nil
		case "two":
			return two, nil
		}
		return nil, fmt.Errorf("missing")
	}, LivePolicy: func() *HostPolicy { return &HostPolicy{Allow: []string{"github.com", "one.example", "two.example"}} }}}
	var wg sync.WaitGroup
	for _, id := range []string{"one", "two"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				if !f.allows(context.Background(), id, id+".example") {
					t.Errorf("own policy refused %s", id)
				}
				for _, host := range []string{"github.com", "unknown.example"} {
					if f.allows(context.Background(), id, host) {
						t.Errorf("default widened %s", id)
					}
				}
				other := "one"
				if id == other {
					other = "two"
				}
				if f.allows(context.Background(), id, other+".example") {
					t.Errorf("cross session grant")
				}
			}
		}()
	}
	wg.Wait()
	if f.allows(context.Background(), "missing", "github.com") {
		t.Fatal("missing session allowed")
	}
	one.Allow[0] = "github.com"
	if f.allows(context.Background(), "one", "github.com") {
		t.Fatal("tampered identity allowed")
	}
}

func TestSessionPolicyUnsupportedAskFailsClosed(t *testing.T) {
	p := &store.EgressPolicy{Version: 1, Allow: []string{"github.com"}, Unknown: "ask"}
	var event DecisionEvent
	f := &forwarder{cfg: ForwardConfig{SessionPolicy: func(string) (*store.EgressPolicy, error) { return p, nil }, OnDecision: func(e DecisionEvent) { event = e }}}
	if f.allows(context.Background(), "s", "github.com") {
		t.Fatal("unsupported policy allowed")
	}
	if event.Reason != "session-policy-unavailable" {
		t.Fatalf("reason: %s", event.Reason)
	}
}

func TestProviderSessionPolicyBeforeCredentials(t *testing.T) {
	for _, policy := range []*store.EgressPolicy{{Version: 1, Unknown: "deny"}, {Version: 1, Unknown: "deny", Allow: []string{"api.anthropic.com"}, Deny: []string{"api.anthropic.com"}}} {
		policy, err := policy.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("transport reached") }))
		defer upstream.Close()
		cfg := testConfig(t, upstream, nil)
		cfg.AnthropicKey = func(context.Context) (string, error) { t.Error("credential lookup reached"); return "", nil }
		cfg.Forward = &ForwardConfig{SessionPolicy: func(string) (*store.EgressPolicy, error) { return policy, nil }}
		p, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "http://proxy/v1/messages", nil)
		req.Header.Set(SaintSessionHeader, sessionToken)
		w := httptest.NewRecorder()
		p.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("status %d", w.Code)
		}
	}
}

func TestScopedApprovalCannotOverrideDenyAndHasNoGlobalFallback(t *testing.T) {
	policy, err := (&store.EgressPolicy{Version: 1, Unknown: "ask", Provider: "external", Allow: []string{"allowed.example"}, Deny: []string{"blocked.example"}}).Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	var event DecisionEvent
	f := &forwarder{cfg: ForwardConfig{SessionPolicy: func(string) (*store.EgressPolicy, error) { return policy, nil }, AskScoped: func(context.Context, string, string) (Decision, string) {
		calls++
		return DecisionAllow, "session_approval_once"
	}, Ask: func(context.Context, string, string) Decision { t.Fatal("global fallback"); return DecisionAllow }, OnDecision: func(e DecisionEvent) { event = e }}}
	if f.allows(t.Context(), "one", "blocked.example") || calls != 0 {
		t.Fatal("deny prompted or allowed")
	}
	if !f.allows(t.Context(), "one", "allowed.example") || calls != 0 {
		t.Fatal("allow prompted or denied")
	}
	if !f.allows(t.Context(), "one", "unknown.example") || calls != 1 {
		t.Fatal("bound provider not used")
	}
	if event.PolicyIdentity != policy.Identity || event.PolicyScope != "session" {
		t.Fatal("decision identity missing")
	}
	f.cfg.AskScoped = nil
	if f.allows(t.Context(), "one", "unknown.example") {
		t.Fatal("absent scoped provider allowed")
	}
}
