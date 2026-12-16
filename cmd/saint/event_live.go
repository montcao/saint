package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"github.com/montcao/saint/internal/store"
	"io"
	"net"
	"sync"
	"time"
)

// eventHub is owned by the proxy. Its bounded queues never wait on consumers.
type eventHub struct {
	mu     sync.Mutex
	closed bool
	subs   map[*eventSubscriber]bool
}
type eventSubscriber struct {
	session string
	events  chan replayPage
}

func (h *eventHub) subscribe(session string) (*eventSubscriber, error) {
	if !store.ValidSessionID(session) {
		return nil, fmt.Errorf("invalid session")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, fmt.Errorf("event stream closed")
	}
	if len(h.subs) >= 32 {
		return nil, fmt.Errorf("observer capacity exhausted")
	}
	if h.subs == nil {
		h.subs = make(map[*eventSubscriber]bool)
	}
	s := &eventSubscriber{session, make(chan replayPage, 64)}
	h.subs[s] = true
	return s, nil
}
func (h *eventHub) unsubscribe(s *eventSubscriber) { h.mu.Lock(); delete(h.subs, s); h.mu.Unlock() }
func (h *eventHub) publish(r journalRecord) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		if r.SessionID != s.session && r.Kind != journalKindDrop {
			continue
		}
		page := replayPage{Version: 1, Events: []replayEvent{}, Gap: r.Kind == journalKindDrop}
		if !page.Gap {
			e := safeReplayEvent(r)
			page.Events = append(page.Events, e)
			page.Cursor = e.Cursor
		}
		select {
		case s.events <- page:
		default:
			// Disconnect with a gap instead of retaining an unbounded slow reader.
		drain:
			for {
				select {
				case <-s.events:
				default:
					break drain
				}
			}
			s.events <- replayPage{Version: 1, Gap: true, Events: []replayEvent{}}
			close(s.events)
			delete(h.subs, s)
		}
	}
}
func (h *eventHub) serve(session string, c *controlConn) {
	c.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	s, err := h.subscribe(session)
	if err != nil {
		c.send(controlResponse{Error: err.Error()})
		return
	}
	defer h.unsubscribe(s)
	c.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if c.send(replayPage{Version: 1, Gap: true, Events: []replayEvent{}}) != nil {
		return
	}
	done := make(chan struct{})
	go func() { io.Copy(io.Discard, c.conn); close(done) }()
	defer c.conn.Close()
	for {
		select {
		case <-done:
			return
		case page, ok := <-s.events:
			if !ok {
				return
			}
			c.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			if c.send(page) != nil {
				return
			}
		}
	}
}
func followEvents(out io.Writer, path, session string) error {
	if !store.ValidSessionID(session) {
		return fmt.Errorf("invalid session")
	}
	conn, err := net.DialTimeout("unix", path, 2*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()

	conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if err = json.NewEncoder(conn).Encode(controlRequest{Op: "events", Session: session}); err != nil {
		return err
	}
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	reader := bufio.NewScanner(conn)
	reader.Buffer(make([]byte, 4096), 64<<10)
	first := true
	for reader.Scan() {
		var envelope struct {
			Version int    `json:"version"`
			Error   string `json:"error"`
		}
		if err := json.Unmarshal(reader.Bytes(), &envelope); err != nil {
			return fmt.Errorf("malformed event frame")
		}
		if envelope.Error != "" {
			return fmt.Errorf("event subscription refused")
		}
		if envelope.Version != 1 {
			return fmt.Errorf("unsupported event version")
		}
		var page replayPage
		if err := json.Unmarshal(reader.Bytes(), &page); err != nil || len(page.Events) > 64 {
			return fmt.Errorf("invalid event frame")
		}
		for _, event := range page.Events {
			if event.Session != session {
				return fmt.Errorf("wrong event session")
			}
		}
		if first {
			conn.SetReadDeadline(time.Time{})
			first = false
		}
		if err := json.NewEncoder(out).Encode(page); err != nil {
			return err
		}
	}
	if err := reader.Err(); err != nil {
		return err
	}
	if first {
		return fmt.Errorf("event subscription closed before handshake")
	}
	return nil

}

func (h *eventHub) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for s := range h.subs {
		close(s.events)
		delete(h.subs, s)
	}
}
