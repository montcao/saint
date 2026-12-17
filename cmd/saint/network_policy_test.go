package main

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/montcao/saint/internal/egress"
	"github.com/montcao/saint/internal/proxy"
	"github.com/montcao/saint/internal/store"
)

func scopedPrompter(t *testing.T, mode, provider string) *egressPrompter {
	t.Helper()
	policy, e := store.NewEgressPolicy(mode, provider, []string{"allowed.example"})
	if e != nil {
		t.Fatal(e)
	}
	p := &egressPrompter{session: func(id string) (store.Session, bool) {
		return store.Session{ID: id, Network: "isolated", EgressPolicy: policy}, true
	}, logf: func(string, ...any) {}, state: map[string]*promptState{}, now: time.Now}
	p.broker = egress.New(nil)
	return p
}
func TestSessionPolicyOverridesGlobalAndShippedAllows(t *testing.T) {
	p := scopedPrompter(t, "deny", "none")
	for _, host := range []string{"github.com", "outside.example"} {
		handled, decision, _ := p.sessionPolicy(context.Background(), "one", host)
		if !handled || decision != proxy.DecisionDeny {
			t.Fatal("restrictive policy widened")
		}
	}
	_, decision, _ := p.sessionPolicy(context.Background(), "one", "allowed.example")
	if decision != proxy.DecisionAllow {
		t.Fatal("explicit host denied")
	}
	p.session = func(string) (store.Session, bool) { return store.Session{}, false }
	handled, decision, _ := p.sessionPolicy(context.Background(), "missing", "allowed.example")
	if !handled || decision != proxy.DecisionDeny {
		t.Fatal("missing session allowed")
	}
}
func TestExternalApprovalScopeAndDisconnect(t *testing.T) {
	p := scopedPrompter(t, "ask", "external")
	_, d, _ := p.sessionPolicy(context.Background(), "one", "outside.example")
	if d != proxy.DecisionDeny {
		t.Fatal("missing provider did not deny")
	}
	server, client := net.Pipe()
	defer client.Close()
	finished := make(chan struct{})
	go func() { defer close(finished); defer server.Close(); p.serveExternal("one", newControlConn(server)) }()
	c := newControlConn(client)
	var ready controlResponse
	if err := c.receive(&ready); err != nil || !ready.OK {
		t.Fatalf("provider handshake: %v", err)
	}
	done := make(chan proxy.Decision, 2)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	go func() { _, d, _ := p.sessionPolicy(ctx, "one", "outside.example"); done <- d }()
	var r controlResponse
	if err := c.receive(&r); err != nil || r.Question == nil {
		t.Fatalf("question: %v", err)
	}
	q := r.Question
	// Another session has no provider and cannot inherit this question/grant.
	_, d, _ = p.sessionPolicy(ctx, "two", "outside.example")
	if d != proxy.DecisionDeny {
		t.Fatal("provider leaked across sessions")
	}
	a := externalAnswer{Version: 1, ID: q.ID, SessionID: q.SessionID, PolicyID: q.PolicyID, Host: q.Host, Deadline: q.Deadline, Decision: "once"}
	if err := c.send(a); err != nil {
		t.Fatal(err)
	}
	if <-done != proxy.DecisionAllow {
		t.Fatal("valid bound reply denied")
	}
	go func() { _, d, _ := p.sessionPolicy(ctx, "one", "outside.example"); done <- d }()
	if err := c.receive(&r); err != nil || r.Question == nil {
		t.Fatal("grant persisted instead of asking again")
	}
	_ = client.Close()
	select {
	case d := <-done:
		if d != proxy.DecisionDeny {
			t.Fatal("disconnect allowed")
		}
	case <-time.After(time.Second):
		t.Fatal("disconnect did not release request")
	}
	<-finished
}
func TestExternalMalformedAnswerDenies(t *testing.T) {
	for _, mutate := range []func(*externalAnswer){func(a *externalAnswer) { a.SessionID = "other" }, func(a *externalAnswer) { a.PolicyID = "other" }, func(a *externalAnswer) { a.Host = "other.example" }, func(a *externalAnswer) { a.Deadline = a.Deadline.Add(-time.Second) }, func(a *externalAnswer) { a.Decision = "always" }, func(a *externalAnswer) { a.Version = 2 }} {
		p := scopedPrompter(t, "ask", "external")
		server, client := net.Pipe()
		finished := make(chan struct{})
		go func() { defer close(finished); defer server.Close(); p.serveExternal("one", newControlConn(server)) }()
		c := newControlConn(client)
		var r controlResponse
		_ = c.receive(&r)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		done := make(chan proxy.Decision, 1)
		go func() { _, d, _ := p.sessionPolicy(ctx, "one", "outside.example"); done <- d }()
		if e := c.receive(&r); e != nil || r.Question == nil {
			t.Fatal("missing question")
		}
		q := r.Question
		a := externalAnswer{Version: 1, ID: q.ID, SessionID: q.SessionID, PolicyID: q.PolicyID, Host: q.Host, Deadline: q.Deadline, Decision: "once"}
		mutate(&a)
		_ = c.send(a)
		select {
		case d := <-done:
			if d != proxy.DecisionDeny {
				t.Fatal("malformed reply granted")
			}
		case <-time.After(time.Second):
			t.Fatal("malformed reply not denied")
		}
		_ = client.Close()
		cancel()
		<-finished
	}
}
func TestControlFrameBound(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go func() { _, _ = b.Write([]byte(strings.Repeat("x", (64<<10)+1) + "\n")) }()
	var v any
	if newControlConn(a).receive(&v) == nil {
		t.Fatal("oversized control frame accepted")
	}
}
func TestScopedPromptStatesLimitedBlastRadius(t *testing.T) {
	q := controlQuestion{PolicyID: "policy"}
	if strings.Contains(approvalChoice(q, "host.example"), "every session") {
		t.Fatal("scoped prompt advertises global grant")
	}
}

func TestHerdrCannotConsumeExternalPolicyQuestions(t *testing.T) {
	p := scopedPrompter(t, "ask", "external")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	row, _ := p.session("one")
	done := make(chan egress.Answer, 1)
	go func() { done <- p.broker.AskScoped(ctx, "one", "outside.example", row.EgressPolicy.Identity) }()
	for i := 0; i < 100 && len(p.broker.Pending("one")) == 0; i++ {
		time.Sleep(time.Millisecond)
	}
	server, client := net.Pipe()
	defer client.Close()
	ended := make(chan struct{})
	go func() { defer close(ended); defer server.Close(); p.servePrompt("one", newControlConn(server)) }()
	var response controlResponse
	if err := newControlConn(client).receive(&response); err != nil || response.Error == "" || response.Question != nil {
		t.Fatal("herdr transport accepted external policy")
	}
	<-ended
	pending := p.broker.Pending("one")
	if len(pending) != 1 {
		t.Fatal("rejected herdr connection consumed external question")
	}
	if !p.broker.Answer(pending[0], egress.AnswerDeny) || <-done != egress.AnswerDeny {
		t.Fatal("pending external question changed")
	}
}
func TestExternalAnswerRejectsAmbiguousJSON(t *testing.T) {
	for _, raw := range []string{`{}`, `{"version":1,"version":1}`, `{"extra":true}`, `null`, `[]`} {
		var a externalAnswer
		if a.UnmarshalJSON([]byte(raw)) == nil {
			t.Fatal("ambiguous reply accepted")
		}
	}
}
func TestConcurrentDifferentSessionPolicies(t *testing.T) {
	p := scopedPrompter(t, "deny", "none")
	a, _ := store.NewEgressPolicy("deny", "none", []string{"one.example"})
	b, _ := store.NewEgressPolicy("deny", "none", []string{"two.example"})
	p.session = func(id string) (store.Session, bool) {
		policy := a
		if id == "two" {
			policy = b
		}
		return store.Session{ID: id, Network: "isolated-" + id, EgressPolicy: policy}, true
	}
	done := make(chan bool, 2)
	for _, id := range []string{"one", "two"} {
		go func(id string) {
			_, allow, _ := p.sessionPolicy(context.Background(), id, id+".example")
			other := "one"
			if id == "one" {
				other = "two"
			}
			_, deny, _ := p.sessionPolicy(context.Background(), id, other+".example")
			done <- allow == proxy.DecisionAllow && deny == proxy.DecisionDeny
		}(id)
	}
	if !<-done || !<-done {
		t.Fatal("session policies interfered")
	}
}
