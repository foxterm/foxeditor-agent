package agent

import (
	"bytes"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/foxterm/foxeditor-agent/internal/config"
	"github.com/foxterm/foxeditor-agent/internal/transport"
)

type reconnectTestHandler struct {
	mu     sync.Mutex
	output bytes.Buffer
	closed chan string
	notify chan struct{}
}

func newReconnectTestHandler() *reconnectTestHandler {
	return &reconnectTestHandler{
		closed: make(chan string, 1),
		notify: make(chan struct{}, 1),
	}
}

func (h *reconnectTestHandler) OnEvent(event *Event) {
	if event.Channel != "terminal" || event.Action != "output" || event.SessionID != "term-reconnect" {
		return
	}
	h.mu.Lock()
	h.output.Write(event.Data)
	h.mu.Unlock()
	select {
	case h.notify <- struct{}{}:
	default:
	}
}

func (h *reconnectTestHandler) OnClosed(reason string) {
	select {
	case h.closed <- reason:
	default:
	}
}

func (h *reconnectTestHandler) text() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.output.String()
}

func (h *reconnectTestHandler) waitForTick(t *testing.T, atLeast int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		text := h.text()
		matches := tickPattern.FindAllStringSubmatch(text, -1)
		if len(matches) > 0 {
			last, _ := strconv.Atoi(matches[len(matches)-1][1])
			if last >= atLeast {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for tick %d, output: %q", atLeast, text)
		}
		select {
		case <-h.notify:
		case <-time.After(20 * time.Millisecond):
		}
	}
}

var tickPattern = regexp.MustCompile(`tick (\d+)`)

// TestSessionReconnectReplaysBufferedEvents verifies that a logical terminal
// session survives a transport loss, that buffered terminal output is replayed
// in order after reconnect, and that the same session stream can be reused.
func TestSessionReconnectReplaysBufferedEvents(t *testing.T) {
	ts := newClientTestServer(t, nil)
	handler := newReconnectTestHandler()
	session := connectLocalForTest(t, NewClient(clientTestToken), portFromURL(t, ts.URL), handler)

	args := &StringList{}
	args.Add("-c")
	args.Add("i=0; while true; do i=$((i+1)); echo tick $i; sleep 0.05; done")
	if _, err := session.CreateTerminal(&TerminalOptions{
		SessionID: "term-reconnect",
		Shell:     "/bin/sh",
		Args:      args,
	}); err != nil {
		t.Fatalf("CreateTerminal: %v", err)
	}

	handler.waitForTick(t, 3, 10*time.Second)
	before := handler.text()

	originalDial := session.currentDial()
	online := make(chan struct{})
	session.setDial(func() (*transport.Conn, error) {
		select {
		case <-online:
			return originalDial()
		default:
			return nil, errors.New("offline")
		}
	})
	session.handleTransportLoss(session.current.Load(), errors.New("simulated network loss"))
	if session.IsClosed() {
		t.Fatal("a transient transport loss must not close the session")
	}
	select {
	case reason := <-handler.closed:
		t.Fatalf("OnClosed called during transient loss: %q", reason)
	default:
	}

	// A terminal input sent while offline must wait for reconnect and then be
	// retried with the same sequence number.
	inputErr := make(chan error, 1)
	go func() {
		inputErr <- session.SendTerminalInput("term-reconnect", []byte("z"))
	}()
	select {
	case err := <-inputErr:
		t.Fatalf("terminal input returned during the outage: %v", err)
	case <-time.After(200 * time.Millisecond):
	}

	// Let the terminal keep producing output while the transport is offline.
	time.Sleep(200 * time.Millisecond)
	close(online)
	select {
	case err := <-inputErr:
		if err != nil {
			t.Fatalf("retried terminal input: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the retried terminal input")
	}

	handler.waitForTick(t, 20, 10*time.Second)
	if session.IsClosed() {
		t.Fatal("session must remain open after reconnect")
	}
	if _, err := session.Ping(); err != nil {
		t.Fatalf("Ping after reconnect: %v", err)
	}
	// This request must use the reattached session stream, not open an unbound
	// stream for the resumed session.
	if err := session.SendTerminalInput("term-reconnect", []byte("x")); err != nil {
		t.Fatalf("SendTerminalInput after reconnect: %v", err)
	}

	after := handler.text()
	if !strings.HasPrefix(after, before) {
		t.Fatalf("replayed output must extend the previously received prefix")
	}
	matches := tickPattern.FindAllStringSubmatch(after, -1)
	if len(matches) < 20 {
		t.Fatalf("expected at least 20 ticks, got %d", len(matches))
	}
	previous := 0
	for i, match := range matches {
		current, err := strconv.Atoi(match[1])
		if err != nil {
			t.Fatalf("parse tick %d: %v", i, err)
		}
		if current != previous+1 {
			t.Fatalf("tick gap or duplicate at index %d: got %d after %d", i, current, previous)
		}
		previous = current
	}

	if err := session.CloseTerminal("term-reconnect"); err != nil {
		t.Fatalf("CloseTerminal: %v", err)
	}
}

// TestDetachedSessionExpires verifies that a logical session is terminated when
// it is not reattached within the configured resume timeout.
func TestDetachedSessionExpires(t *testing.T) {
	ts := newClientTestServer(t, func(cfg *config.Config) {
		cfg.SessionResumeSeconds = 1
	})
	handler := newReconnectTestHandler()
	session := connectLocalForTest(t, NewClient(clientTestToken), portFromURL(t, ts.URL), handler)

	if _, err := session.CreateTerminal(&TerminalOptions{
		SessionID: "term-reconnect",
		Shell:     "/bin/sleep",
		Args:      stringListOf("30"),
	}); err != nil {
		t.Fatalf("CreateTerminal: %v", err)
	}

	originalDial := session.currentDial()
	online := make(chan struct{})
	session.setDial(func() (*transport.Conn, error) {
		select {
		case <-online:
			return originalDial()
		default:
			return nil, errors.New("offline")
		}
	})
	session.handleTransportLoss(session.current.Load(), errors.New("simulated network loss"))
	time.Sleep(2 * time.Second)
	close(online)

	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := session.Ping(); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for reconnect")
		}
		time.Sleep(20 * time.Millisecond)
	}
	terminals, err := session.ListTerminals()
	if err != nil {
		t.Fatalf("ListTerminals: %v", err)
	}
	if terminals.Count() != 0 {
		t.Fatalf("expired terminal session was not terminated, count=%d", terminals.Count())
	}
	if err := session.SendTerminalInput("term-reconnect", []byte("x")); err == nil {
		t.Fatal("input to an expired terminal session must fail")
	}
}

func stringListOf(values ...string) *StringList {
	list := &StringList{}
	for _, value := range values {
		list.Add(value)
	}
	return list
}
