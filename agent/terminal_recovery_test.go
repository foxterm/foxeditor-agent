package agent

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

type terminalCaptureHandler struct {
	mu     sync.Mutex
	output strings.Builder
	notify chan struct{}
}

func newTerminalCaptureHandler() *terminalCaptureHandler {
	return &terminalCaptureHandler{notify: make(chan struct{}, 1)}
}

func (h *terminalCaptureHandler) OnEvent(event *Event) {
	if event.Channel != "terminal" || event.SessionID != "term-dedup" {
		return
	}
	if event.Action == "output" {
		h.mu.Lock()
		h.output.Write(event.Data)
		h.mu.Unlock()
	}
	select {
	case h.notify <- struct{}{}:
	default:
	}
}

func (h *terminalCaptureHandler) OnClosed(string) {}

func (h *terminalCaptureHandler) text() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.output.String()
}

func (h *terminalCaptureHandler) waitContains(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(h.text(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %q, output: %q", want, h.text())
		}
		select {
		case <-h.notify:
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// TestTerminalInputSequenceDeduplicates verifies that repeating a terminal
// input sequence number does not write the bytes to the PTY twice.
func TestTerminalInputSequenceDeduplicates(t *testing.T) {
	ts := newClientTestServer(t, nil)
	handler := newTerminalCaptureHandler()
	session := connectLocalForTest(t, NewClient(clientTestToken), portFromURL(t, ts.URL), handler)

	args := &StringList{}
	args.Add("-c")
	args.Add("stty -echo; printf 'ready\\n'; cat")
	if _, err := session.CreateTerminal(&TerminalOptions{
		SessionID: "term-dedup",
		Shell:     "/bin/sh",
		Args:      args,
	}); err != nil {
		t.Fatalf("CreateTerminal: %v", err)
	}
	handler.waitContains(t, "ready")

	send := func(seq uint64, data string) error {
		return session.doRequestTyped(&requestOptions{
			Channel:   protocol.ChannelTerminal,
			Action:    "input",
			SessionID: "term-dedup",
			payload:   &protocol.TerminalRequest{Data: []byte(data)},
			seq:       seq,
		}, nil)
	}
	if err := send(1, "abc\n"); err != nil {
		t.Fatalf("first input: %v", err)
	}
	if err := send(1, "abc\n"); err != nil {
		t.Fatalf("duplicate input: %v", err)
	}
	handler.waitContains(t, "abc")
	time.Sleep(200 * time.Millisecond)
	if count := strings.Count(handler.text(), "abc"); count != 1 {
		t.Fatalf("duplicate sequence was written %d times, output: %q", count, handler.text())
	}
	if err := session.CloseTerminal("term-dedup"); err != nil {
		t.Fatalf("CloseTerminal: %v", err)
	}
}
