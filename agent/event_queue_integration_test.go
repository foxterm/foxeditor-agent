package agent

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

// reentrantFloodHandler blocks the dispatcher on the first terminal output and
// then calls a synchronous Session method on the terminal's own stream. That is
// the exact pattern that deadlocks if the event reader ever blocks on queue
// space.
type reentrantFloodHandler struct {
	session     atomic.Pointer[Session]
	terminalID  string
	callbackErr chan error
	exitSeen    chan *Event
	once        sync.Once
}

func (h *reentrantFloodHandler) OnEvent(event *Event) {
	if event.Channel == protocol.ChannelTerminal && event.Action == protocol.ActionOutput {
		h.once.Do(func() {
			// Let the terminal stream fill the deliberately tiny event queue.
			time.Sleep(250 * time.Millisecond)
			session := h.session.Load()
			if session == nil {
				h.callbackErr <- errNoTestSession
				return
			}
			h.callbackErr <- session.CloseTerminal(h.terminalID)
		})
		return
	}
	if event.Channel == protocol.ChannelTerminal && event.Action == protocol.ActionExit {
		select {
		case h.exitSeen <- event:
		default:
		}
	}
}

func (h *reentrantFloodHandler) OnClosed(reason string) {}

var errNoTestSession = &testError{"test session was not published"}

type testError struct{ message string }

func (e *testError) Error() string { return e.message }

func TestCallbackCanCallSessionWhileTerminalOutputFloodsBoundedQueue(t *testing.T) {
	ts := newClientTestServer(t, nil)
	handler := &reentrantFloodHandler{
		terminalID:  "term-reentrant",
		callbackErr: make(chan error, 1),
		exitSeen:    make(chan *Event, 1),
	}
	session := connectLocalForTest(t, NewClient(clientTestToken), portFromURL(t, ts.URL), handler)
	handler.session.Store(session)

	session.queue.mu.Lock()
	session.queue.maxItems = 2
	session.queue.maxBytes = 1 << 20
	session.queue.mu.Unlock()

	root := t.TempDir()
	args := &StringList{}
	args.Add("-c")
	args.Add("yes flood | head -n 20000; sleep 5")
	if _, err := session.CreateTerminal(&TerminalOptions{
		SessionID:     handler.terminalID,
		WorkspaceRoot: root,
		Shell:         "/bin/sh",
		Args:          args,
	}); err != nil {
		t.Fatalf("CreateTerminal: %v", err)
	}

	select {
	case err := <-handler.callbackErr:
		if err != nil {
			t.Fatalf("CloseTerminal from the event callback: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for the callback's synchronous Session call")
	}
	select {
	case <-handler.exitSeen:
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for the terminal exit after the callback")
	}
}
