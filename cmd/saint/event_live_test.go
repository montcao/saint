package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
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

func TestJournalDiskFailureEmitsLiveGapAndRetainsDropCount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal")
	j := newJournalWriter(path, 1<<20, 2)
	defer j.closeFile()
	sub, err := j.events.subscribe("a")
	if err != nil {
		t.Fatal(err)
	}
	rec := journalRecord{SessionID: "a", Kind: journalKindRequest}
	j.write(rec)
	if (<-sub.events).Gap {
		t.Fatal("first record failed")
	}
	// Closing the handle injects a write failure without touching unrelated files.
	j.file.Close()
	j.write(rec)
	if !(<-sub.events).Gap {
		t.Fatal("disk failure hidden from live observer")
	}
	if j.dropped.Load() != 1 {
		t.Fatal("loss not retained for replay")
	}
	j.write(rec)
	if !(<-sub.events).Gap {
		t.Fatal("recovered journal omitted drop record")
	}
	if (<-sub.events).Gap {
		t.Fatal("recovered event missing")
	}
	if j.dropped.Load() != 0 {
		t.Fatal("loss count did not drain")
	}
}
func TestJournalOpenFailureRetainsLossAcrossRepeatedDropFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	j := newJournalWriter(path, 1<<20, 2)
	defer j.closeFile()
	sub, _ := j.events.subscribe("a")
	rec := journalRecord{SessionID: "a", Kind: journalKindRequest}
	j.write(rec)
	if !(<-sub.events).Gap {
		t.Fatal("missing open failure gap")
	}
	j.write(rec)
	if j.dropped.Load() != 2 {
		t.Fatalf("lost count=%d", j.dropped.Load())
	}
	os.Remove(path)
	j.write(rec)
	records := readAllRecords(t, path, 2)
	if len(records) != 2 || records[1].Dropped != 2 {
		t.Fatalf("recovered records=%+v", records)
	}
}

func TestJournalRotationFailureEmitsGap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal")
	j := newJournalWriter(path, 1, 2)
	defer j.closeFile()
	sub, _ := j.events.subscribe("a")
	rec := journalRecord{SessionID: "a", Kind: journalKindRequest}
	j.write(rec)
	<-sub.events
	// A nonempty directory blocks retirement of the current file.
	os.Mkdir(path+".1", 0700)
	os.WriteFile(filepath.Join(path+".1", "held"), []byte("x"), 0600)
	j.write(rec)
	if !(<-sub.events).Gap || j.dropped.Load() != 1 {
		t.Fatal("rotation failure omitted gap")
	}
}
