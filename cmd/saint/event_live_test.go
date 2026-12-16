package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"
)

func TestEventHubBoundsIsolationAndOverflow(t *testing.T) {
	var h eventHub
	a, _ := h.subscribe("a")
	b, _ := h.subscribe("b")
	h.publish(journalRecord{SessionID: "a", EventID: "x", Kind: journalKindRequest})
	if len(a.events) != 1 || len(b.events) != 0 {
		t.Fatal("session leak")
	}
	for i := 0; i < 100; i++ {
		h.publish(journalRecord{SessionID: "a", Kind: journalKindRequest})
	}
	p := <-a.events
	if !p.Gap {
		t.Fatal("missing overflow gap")
	}
	if _, ok := <-a.events; ok {
		t.Fatal("overflow subscriber retained")
	}
	for i := 0; i < 31; i++ {
		if _, err := h.subscribe(fmt.Sprintf("s%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.subscribe("excess"); err == nil {
		t.Fatal("unbounded observers")
	}
	h.close()
}
func TestSafeReplayDetailsExcludeUnknownText(t *testing.T) {
	e := safeReplayEvent(journalRecord{Kind: journalKindEgress, Decision: "secret", Reason: "secret", Path: "secret"})
	if e.Decision != "" || e.Reason != "" {
		t.Fatal("unknown text leaked")
	}
	e = safeReplayEvent(journalRecord{Kind: journalKindUsage, Usage: &journalUsage{InputTokens: 4}})
	if e.Usage == nil || e.Usage.InputTokens != 4 {
		t.Fatal("usage absent")
	}
}

func TestEventHubDisconnectAndShutdown(t *testing.T) {
	var h eventHub
	server, client := net.Pipe()
	done := make(chan struct{})
	go func() { h.serve("a", newControlConn(server)); close(done) }()
	var page replayPage
	if err := json.NewDecoder(client).Decode(&page); err != nil || !page.Gap {
		t.Fatalf("initial gap %v %v", page, err)
	}
	client.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("disconnected observer retained")
	}
	h.close()
	if _, err := h.subscribe("a"); err == nil {
		t.Fatal("subscription after shutdown")
	}
}

func TestFollowEventsRefusalIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "socket")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, e := listener.Accept()
		if e != nil {
			return
		}
		defer c.Close()
		var req controlRequest
		json.NewDecoder(c).Decode(&req)
		json.NewEncoder(c).Encode(controlResponse{Error: "unavailable"})
	}()
	if err := followEvents(io.Discard, path, "a"); err == nil {
		t.Fatal("refusal succeeded")
	}
	<-done
}
func TestEventHubRejectedSilentPeerIsBounded(t *testing.T) {
	var h eventHub
	h.close()
	server, client := net.Pipe()
	defer client.Close()
	done := make(chan struct{})
	go func() { h.serve("a", newControlConn(server)); server.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("rejection blocked indefinitely")
	}
}
