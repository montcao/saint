package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/montcao/saint/internal/egress"
	"github.com/montcao/saint/internal/proxy"
	"net"
	"testing"
	"time"
)

func TestExternalPartialFrameDenies(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		t.Run(fmt.Sprintf("timeout-%v", timeout), func(t *testing.T) {
			p := scopedPrompter(t, "ask", "external")
			server, client := net.Pipe()
			defer client.Close()
			finished := make(chan struct{})
			go func() { defer close(finished); defer server.Close(); p.serveExternal("one", newControlConn(server)) }()
			c := newControlConn(client)
			var r controlResponse
			if err := c.receive(&r); err != nil || r.Version != 1 {
				t.Fatal("invalid versioned greeting")
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			done := make(chan proxy.Decision, 1)
			go func() { _, d, _ := p.sessionPolicy(ctx, "one", "outside.example"); done <- d }()
			if err := c.receive(&r); err != nil || r.Question == nil {
				t.Fatal("missing question")
			}
			q := r.Question
			data, _ := json.Marshal(externalAnswer{Version: 1, ID: q.ID, SessionID: q.SessionID, PolicyID: q.PolicyID, Host: q.Host, Deadline: q.Deadline, Decision: "once"})
			if _, err := client.Write(data); err != nil {
				t.Fatal(err)
			}
			if timeout {
				_ = server.SetReadDeadline(time.Now().Add(10 * time.Millisecond))
			} else {
				_ = client.Close()
			}
			select {
			case d := <-done:
				if d != proxy.DecisionDeny {
					t.Fatal("partial frame accepted on EOF/timeout")
				}
			case <-time.After(time.Second):
				t.Fatal("partial frame did not deny")
			}
			<-finished
		})
	}
}
func TestExternalLeaseWithdrawalBeforeReplacement(t *testing.T) {
	p := scopedPrompter(t, "ask", "external")
	withdrawal := make(chan struct{})
	release := make(chan struct{})
	asked := make(chan struct{})
	p.broker = egress.New(func(id string) {
		if len(p.broker.Pending(id)) > 0 {
			close(asked)
		} else {
			close(withdrawal)
			<-release
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan egress.Answer, 1)
	go func() { done <- p.broker.AskScoped(ctx, "one", "outside.example", "policy") }()
	<-asked
	p.external = map[string]context.Context{"one": context.Background()}
	oldDone := make(chan struct{})
	go func() { p.releaseExternalLease("one", func() {}); close(oldDone) }()
	<-withdrawal
	replacement := make(chan struct{})
	go func() { p.mu.Lock(); p.external["one"] = context.Background(); p.mu.Unlock(); close(replacement) }()
	select {
	case <-replacement:
		close(release)
		t.Fatal("replacement acquired slot before old withdrawal completed")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	<-oldDone
	<-replacement
	if <-done != egress.AnswerUnanswered {
		t.Fatal("withdrawal did not deny old request")
	}
}

func TestProviderStdinRequiresCompleteFrame(t *testing.T) {
	a := externalAnswer{Version: 1, ID: 1, SessionID: "one", PolicyID: "policy", Host: "target.example", Deadline: time.Now().Add(time.Minute), Decision: "once"}
	data, _ := json.Marshal(a)
	var got externalAnswer
	if readControlJSON(bufio.NewReaderSize(bytes.NewReader(data), 64<<10), &got) == nil {
		t.Fatal("stdin EOF normalized an incomplete frame")
	}
	if err := readControlJSON(bufio.NewReaderSize(bytes.NewReader(append(data, '\n')), 64<<10), &got); err != nil {
		t.Fatal(err)
	}
}
