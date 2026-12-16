package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestReplaySessionCursorAndMissingHistory(t *testing.T) {
	p := filepath.Join(t.TempDir(), "journal")
	rows := []journalRecord{{EventID: "11111111111111111111111111111111", SessionID: "a", Kind: journalKindRequest, Path: "secret"}, {EventID: "22222222222222222222222222222222", SessionID: "b", Kind: journalKindRequest}, {EventID: "33333333333333333333333333333333", SessionID: "a", Kind: journalKindRequest}}
	var data bytes.Buffer
	for _, r := range rows {
		json.NewEncoder(&data).Encode(r)
	}
	os.WriteFile(p, data.Bytes(), 0600)
	var out bytes.Buffer
	if err := replayJournal(&out, p, 1, "a", "", 1); err != nil {
		t.Fatal(err)
	}
	var first replayPage
	json.Unmarshal(out.Bytes(), &first)
	if len(first.Events) != 1 || bytes.Contains(out.Bytes(), []byte("secret")) {
		t.Fatal(out.String())
	}
	out.Reset()
	if err := replayJournal(&out, p, 1, "a", first.Cursor, 10); err != nil {
		t.Fatal(err)
	}
	var second replayPage
	json.Unmarshal(out.Bytes(), &second)
	if len(second.Events) != 1 || second.Gap || second.Cursor == first.Cursor {
		t.Fatal(out.String())
	}
	if err := replayJournal(&out, p, 1, "b", first.Cursor, 10); err == nil {
		t.Fatal("cross session cursor accepted")
	}
	os.WriteFile(p, nil, 0600)
	out.Reset()
	replayJournal(&out, p, 1, "a", first.Cursor, 10)
	json.Unmarshal(out.Bytes(), &second)
	if !second.Gap {
		t.Fatal("missing cursor not reported")
	}
}

func TestReplayDropsMalformedAndLegacyReportGaps(t *testing.T) {
	p := filepath.Join(t.TempDir(), "journal")
	os.WriteFile(p, []byte("{bad\n{\"kind\":\"drop\",\"dropped\":1}\n{\"kind\":\"req\",\"session\":\"a\"}\n"), 0600)
	var out bytes.Buffer
	if err := replayJournal(&out, p, 1, "a", "", 10); err != nil {
		t.Fatal(err)
	}
	var page replayPage
	json.Unmarshal(out.Bytes(), &page)
	if !page.Gap {
		t.Fatal(out.String())
	}
}
func TestReplayRejectsSpecialFilesAndOversizedCursor(t *testing.T) {
	p := filepath.Join(t.TempDir(), "journal")
	if err := syscall.Mkfifo(p, 0600); err != nil {
		t.Fatal(err)
	}
	if err := replayJournal(io.Discard, p, 1, "a", "", 1); err == nil {
		t.Fatal("fifo accepted")
	}
	os.Remove(p)
	os.Symlink("missing", p)
	if err := replayJournal(io.Discard, p, 1, "a", "", 1); err == nil {
		t.Fatal("symlink accepted")
	}
	if err := replayJournal(io.Discard, p, 1, "a", strings.Repeat("a", 513), 1); err == nil {
		t.Fatal("long cursor accepted")
	}
}
func TestReplaySnapshotPinsRotatedFiles(t *testing.T) {
	p := filepath.Join(t.TempDir(), "journal")
	os.WriteFile(p, []byte("original"), 0600)
	files, err := openReplayFiles(p, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, f := range files {
			if f.file != nil {
				f.file.Close()
			}
		}
	}()
	os.Rename(p, p+".1")
	os.WriteFile(p, []byte("replacement"), 0600)
	b, err := io.ReadAll(files[1].file)
	if err != nil || string(b) != "original" {
		t.Fatalf("%q %v", b, err)
	}
}
func TestReplayCursorSurvivesWriterRestartAndRotation(t *testing.T) {
	p := filepath.Join(t.TempDir(), "journal")
	j := newJournal(p, 1<<20, 2)
	j.record(journalRecord{SessionID: "a", Kind: journalKindRequest})
	j.Close()
	var out bytes.Buffer
	replayJournal(&out, p, 2, "a", "", 1)
	var first replayPage
	json.Unmarshal(out.Bytes(), &first)
	os.Rename(p, p+".1")
	j = newJournal(p, 1<<20, 2)
	j.record(journalRecord{SessionID: "a", Kind: journalKindRequest})
	j.Close()
	out.Reset()
	if err := replayJournal(&out, p, 2, "a", first.Cursor, 10); err != nil {
		t.Fatal(err)
	}
	var second replayPage
	json.Unmarshal(out.Bytes(), &second)
	if second.Gap || len(second.Events) != 1 || second.Cursor == first.Cursor {
		t.Fatal(out.String())
	}
}

type pausedReplayWriter struct{ entered, release chan struct{} }

func (w pausedReplayWriter) Write(p []byte) (int, error) {
	close(w.entered)
	<-w.release
	return len(p), nil
}
func TestReplaySlowConsumerDoesNotBlockJournal(t *testing.T) {
	p := filepath.Join(t.TempDir(), "journal")
	j := newJournal(p, 1<<20, 2)
	defer j.Close()
	w := pausedReplayWriter{make(chan struct{}), make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- replayJournal(w, p, 2, "a", "", 10) }()
	<-w.entered
	j.record(journalRecord{SessionID: "a", Kind: journalKindRequest})
	closed := make(chan struct{})
	go func() { j.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		close(w.release)
		t.Fatal("observer blocked journal")
	}
	close(w.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
