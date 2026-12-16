package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/montcao/saint/internal/store"
	"io"
	"os"
	"strings"
	"syscall"
	"time"
)

// Replay is a bounded snapshot. Consumers reconnect with the last cursor;
// neither a disconnected consumer nor its output writer touches proxy traffic.
type replayEvent struct {
	Version  int           `json:"version"`
	Cursor   string        `json:"cursor"`
	Observed time.Time     `json:"observed_at"`
	Type     string        `json:"type"`
	Session  string        `json:"session"`
	Status   int           `json:"status,omitempty"`
	Decision string        `json:"decision,omitempty"`
	Reason   string        `json:"reason,omitempty"`
	Usage    *journalUsage `json:"usage,omitempty"`
}
type replayPage struct {
	Version int           `json:"version"`
	Events  []replayEvent `json:"events"`
	Cursor  string        `json:"cursor"`
	Gap     bool          `json:"gap"`
}

func replayCursor(session, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(session + "\x00" + id))
}
func replayJournal(out io.Writer, path string, keep int, session, cursor string, limit int) error {
	if !store.ValidSessionID(session) || strings.ContainsRune(session, 0) {
		return fmt.Errorf("replay requires a session")
	}
	if limit < 1 || limit > 1000 {
		return fmt.Errorf("replay count must be 1..1000")
	}
	after := ""
	if len(cursor) > 512 {
		return fmt.Errorf("replay cursor too long")
	}
	if cursor != "" {
		b, err := base64.RawURLEncoding.DecodeString(cursor)
		parts := strings.Split(string(b), "\x00")
		if err != nil || len(parts) != 2 || parts[0] != session || len(parts[1]) != 32 {
			return fmt.Errorf("invalid session replay cursor")
		}
		after = parts[1]
	}
	page := replayPage{Version: 1, Events: []replayEvent{}, Cursor: cursor}
	if keep > 16 {
		keep = 16
		page.Gap = true
	}
	files, err := openReplayFiles(path, keep)
	if err != nil {
		return err
	}
	defer func() {
		for _, f := range files {
			if f.file != nil {
				f.file.Close()
			}
		}
	}()
	found := after == ""
	for _, source := range files {
		if source.file == nil {
			continue
		}
		f := source.file
		scan := bufio.NewScanner(io.LimitReader(f, source.info.Size()))
		scan.Buffer(make([]byte, 4096), 64<<10)
		for scan.Scan() {
			var r journalRecord
			if json.Unmarshal(scan.Bytes(), &r) != nil {
				page.Gap = true
				continue
			}
			if r.Kind == journalKindDrop {
				page.Gap = true
				continue
			}
			if r.SessionID != session {
				continue
			}
			if len(r.EventID) != 32 {
				page.Gap = true
				continue
			}
			if !found {
				if r.EventID == after {
					found = true
				}
				continue
			}
			if len(page.Events) == limit {
				break
			}
			switch r.Kind {
			case journalKindRequest, journalKindTunnel, journalKindUsage, journalKindEgress, journalKindUpstreamError:
			default:
				page.Gap = true
				continue
			}
			page.Cursor = replayCursor(session, r.EventID)
			page.Events = append(page.Events, safeReplayEvent(r))
		}
		if err := scan.Err(); err != nil {
			return err
		}
		if len(page.Events) == limit {
			break
		}
	}
	for _, source := range files {
		info, err := os.Lstat(source.name)
		if source.file == nil {
			if !os.IsNotExist(err) {
				page.Gap = true
			}
			continue
		}
		if err != nil || !os.SameFile(source.info, info) || info.Size() != source.info.Size() {
			page.Gap = true
		}
	}
	if !found {
		page.Gap = true
		page.Cursor = ""
	}
	return json.NewEncoder(out).Encode(page)
}

type replayFile struct {
	name string
	file *os.File
	info os.FileInfo
}

func openReplayFiles(path string, keep int) (files []replayFile, err error) {
	defer func() {
		if err != nil {
			for _, f := range files {
				if f.file != nil {
					f.file.Close()
				}
			}
		}
	}()
	for i := keep - 1; i >= 0; i-- {
		name := path
		if i > 0 {
			name = fmt.Sprintf("%s.%d", path, i)
		}
		fd, e := syscall.Open(name, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
		if os.IsNotExist(e) {
			files = append(files, replayFile{name: name})
			continue
		}
		if e != nil {
			return files, e
		}
		f := os.NewFile(uintptr(fd), name)
		info, e := f.Stat()
		if e != nil {
			f.Close()
			return files, e
		}
		if !info.Mode().IsRegular() || info.Size() > 8<<20 {
			f.Close()
			return files, fmt.Errorf("replay journal exceeds bounded regular-file input")
		}
		files = append(files, replayFile{name, f, info})
	}
	return files, nil
}

func safeReplayEvent(r journalRecord) replayEvent {
	e := replayEvent{Version: 1, Cursor: replayCursor(r.SessionID, r.EventID), Observed: r.Time, Type: r.Kind, Session: r.SessionID, Status: r.Status}
	if r.Kind == journalKindUsage && r.Usage != nil {
		u := *r.Usage
		if u.InputTokens >= 0 && u.OutputTokens >= 0 && u.CacheReadTokens >= 0 && u.CacheCreationTokens >= 0 {
			e.Usage = &u
		}
	}
	if r.Kind == journalKindEgress {
		switch r.Decision {
		case "allow", "deny":
			e.Decision = r.Decision
		}
		switch r.Reason {
		case "default", "rule", "answer", "unanswered", "observed":
			e.Reason = r.Reason
		}
	}
	return e
}
