package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"github.com/montcao/saint/internal/egress"
	"github.com/montcao/saint/internal/proxy"
	"github.com/montcao/saint/internal/store"
)

func (p *egressPrompter) sessionPolicy(ctx context.Context, id, host string) (bool, proxy.Decision, string) {
	row, ok := p.session(id)
	if !ok {
		return true, proxy.DecisionDeny, "session_unavailable"
	}
	policy := row.EgressPolicy
	if policy == nil {
		return false, proxy.DecisionDeny, ""
	}
	if policy.Validate() != nil || row.Network == "" {
		return true, proxy.DecisionDeny, "session_policy_invalid"
	}
	if policy.Allows(host) {
		return true, proxy.DecisionAllow, "session_policy_allow"
	}
	if policy.Denies(host) || policy.Unknown == "deny" {
		return true, proxy.DecisionDeny, "session_policy_deny"
	}
	decision := proxy.DecisionDeny
	if policy.Provider == "external" {
		p.mu.Lock()
		providerContext := p.external[id]
		p.mu.Unlock()
		if providerContext == nil {
			return true, proxy.DecisionDeny, "approval_provider_absent"
		}
		deadline, ok := providerContext.Deadline()
		if !ok {
			return true, proxy.DecisionDeny, "approval_provider_invalid"
		}
		requestContext, cancel := context.WithDeadline(ctx, deadline)
		stop := context.AfterFunc(providerContext, cancel)
		defer stop()
		defer cancel()
		switch p.broker.AskScoped(requestContext, id, host, policy.Identity) {
		case egress.AnswerOnce:
			if providerContext.Err() == nil && requestContext.Err() == nil {
				decision = proxy.DecisionAllow
			}
		}
	} else {
		decision = p.ask(ctx, id, host, policy.Identity)
	}
	if ctx.Err() != nil || decision != proxy.DecisionAllow {
		return true, proxy.DecisionDeny, "session_approval_denied"
	}
	return true, decision, "session_approval_once"
}

type externalAnswer struct {
	Version   int       `json:"version"`
	ID        uint64    `json:"id"`
	SessionID string    `json:"session_id"`
	PolicyID  string    `json:"policy_id"`
	Host      string    `json:"host"`
	Deadline  time.Time `json:"deadline"`
	Decision  string    `json:"decision"`
}

// serveExternal leases one owner-only host connection to one session. No
// provider means immediate denial. Closing/malformed/expired connections deny
// all outstanding decisions; replies cannot persist installation-wide grants.
func (p *egressPrompter) serveExternal(id string, c *controlConn) {
	row, ok := p.session(id)
	if !ok || row.EgressPolicy == nil || row.EgressPolicy.Validate() != nil || row.EgressPolicy.Provider != "external" {
		_ = c.sendExternal(controlResponse{Error: "session has no external approval policy"})
		return
	}
	policyID := row.EgressPolicy.Identity
	p.mu.Lock()
	if p.external == nil {
		p.external = map[string]context.Context{}
	}
	if p.external[id] != nil {
		p.mu.Unlock()
		_ = c.sendExternal(controlResponse{Error: "approval provider already connected"})
		return
	}
	providerContext, cancelProvider := context.WithTimeout(context.Background(), egress.ApprovalTimeout)
	p.external[id] = providerContext
	p.mu.Unlock()
	defer p.releaseExternalLease(id, cancelProvider)
	deadline, _ := providerContext.Deadline()
	if c.conn.SetDeadline(deadline) != nil {
		return
	}
	if c.sendExternal(controlResponse{OK: true, ScopedPolicy: true, ProviderExpiresAt: &deadline}) != nil {
		return
	}
	replies := make(chan externalAnswer)
	closed := make(chan struct{})
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		defer close(closed)
		for {
			var a externalAnswer
			if c.receive(&a) != nil {
				return
			}
			select {
			case replies <- a:
			case <-stop:
				return
			}
		}
	}()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	sent := map[uint64]bool{}
	for {
		for _, q := range p.broker.Pending(id) {
			if !sent[q.ID] {
				if c.sendExternal(controlResponse{OK: true, Question: &controlQuestion{ID: q.ID, SessionID: id, PolicyID: q.PolicyID, Host: q.Host, Deadline: q.Deadline}}) != nil {
					return
				}
				sent[q.ID] = true
			}
		}
		// Bound memory by current pending work rather than connection duration.
		active := map[uint64]bool{}
		for _, q := range p.broker.Pending(id) {
			active[q.ID] = true
		}
		for key := range sent {
			if !active[key] {
				delete(sent, key)
			}
		}
		select {
		case <-closed:
			return
		case <-tick.C:
		case a := <-replies:
			if a.Version != 1 || a.SessionID != id || a.PolicyID != policyID || (a.Decision != "once" && a.Decision != "deny") {
				return
			}
			answer := egress.AnswerDeny
			if a.Decision == "once" {
				answer = egress.AnswerOnce
			}
			if !p.broker.Answer(egress.Question{ID: a.ID, SessionID: a.SessionID, PolicyID: a.PolicyID, Host: a.Host, Deadline: a.Deadline}, answer) {
				return
			}
		}
	}
}

// runApprovals bridges versioned JSON-lines over the host-private socket.
// stdin EOF means provider disconnect, not permission to continue waiting.
func runApprovals(ctx context.Context, st *store.Store, args []string) error {
	if len(args) != 1 || !store.ValidSessionID(args[0]) {
		return errors.New("usage: saint approvals SESSION_ID (JSON-lines on stdin/stdout)")
	}
	c, err := (&net.Dialer{}).DialContext(ctx, "unix", st.Paths().ControlSocket)
	if err != nil {
		return err
	}
	defer c.Close()
	conn := newControlConn(c)
	if err = conn.send(controlRequest{Op: controlOpExternal, Session: args[0]}); err != nil {
		return err
	}
	_ = c.SetReadDeadline(time.Now().Add(controlTimeout))
	var greeting controlResponse
	if err := conn.receive(&greeting); err != nil {
		return err
	}
	if !greeting.OK || greeting.Version != 1 || !greeting.ScopedPolicy {
		return errors.New("approval provider handshake refused or incompatible")
	}
	_ = c.SetReadDeadline(time.Time{})
	if err := json.NewEncoder(os.Stdout).Encode(greeting); err != nil {
		return err
	}
	done := make(chan error, 2)
	go func() { _, e := io.Copy(os.Stdout, conn.reader); done <- e }()
	go func() {
		reader := bufio.NewReaderSize(io.LimitReader(os.Stdin, 1<<20), 64<<10)
		for {
			var a externalAnswer
			if e := readControlJSON(reader, &a); e != nil {
				done <- e
				return
			}
			if e := conn.send(a); e != nil {
				done <- e
				return
			}
		}
	}()
	select {
	case e := <-done:
		if errors.Is(e, io.EOF) {
			return nil
		}
		return e
	case <-ctx.Done():
		return fmt.Errorf("approval provider disconnected: %w", ctx.Err())
	}
}

func runEgressPolicy(st *store.Store, args []string) error {
	if len(args) != 1 || !store.ValidSessionID(args[0]) {
		return errors.New("usage: saint network-policy SESSION_ID")
	}
	rows, err := st.LoadSessions()
	if err != nil {
		return err
	}
	var found *store.Session
	for i := range rows {
		if rows[i].ID == args[0] {
			if found != nil {
				return errors.New("duplicate session identity")
			}
			found = &rows[i]
		}
	}
	if found == nil {
		return errors.New("session unavailable")
	}
	if found.EgressPolicy == nil {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"scope": "legacy-installation"})
	}
	if err := found.EgressPolicy.Validate(); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(struct {
		Scope      string              `json:"scope"`
		Precedence string              `json:"precedence"`
		Policy     *store.EgressPolicy `json:"policy"`
	}{"session", "replaces installation and shipped destination rules before credential access", found.EgressPolicy})
}

func (c *controlConn) sendExternal(r controlResponse) error { r.Version = 1; return c.send(r) }

// Reject ambiguous or extended reply shapes rather than interpreting them as
// permission. The transport has already bounded the frame to 64 KiB.
func (a *externalAnswer) UnmarshalJSON(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return errors.New("approval reply must be an object")
	}
	allowed := map[string]bool{"version": true, "id": true, "session_id": true, "policy_id": true, "host": true, "deadline": true, "decision": true}
	seen := map[string]bool{}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return err
		}
		name, ok := key.(string)
		if !ok || !allowed[name] || seen[name] {
			return errors.New("unknown or duplicate approval field")
		}
		seen[name] = true
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return err
		}
	}
	if _, err := d.Token(); err != nil {
		return err
	}
	if len(seen) != len(allowed) {
		return errors.New("incomplete approval reply")
	}
	type plain externalAnswer
	return json.Unmarshal(data, (*plain)(a))
}

func (p *egressPrompter) releaseExternalLease(id string, cancel context.CancelFunc) {
	cancel()
	p.mu.Lock()
	defer p.mu.Unlock()
	// Withdraw the old lease before a replacement can claim the session slot.
	p.broker.DenyAll(id)
	delete(p.external, id)
}
