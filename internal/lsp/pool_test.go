package lsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/foxterm/foxeditor-agent/internal/config"
)

// TestReadLSPFrame verifies exact Content-Length reads and header tolerance.
func TestReadLSPFrame(t *testing.T) {
	first := []byte(`{"jsonrpc":"2.0","id":1,"result":{"text":"Grüße, LSP"}}`)
	second := []byte(`{"jsonrpc":"2.0","method":"window/logMessage","params":{"message":"ok"}}`)
	input := fmt.Sprintf("Content-Type: application/vscode-jsonrpc; charset=utf-8\r\nContent-Length: %d\r\nX-Extra: yes\r\n\r\n", len(first)) +
		string(first) +
		fmt.Sprintf("content-length: %d\n\n", len(second)) +
		string(second)
	reader := bufio.NewReader(strings.NewReader(input))
	gotFirst, err := readLSPFrame(reader)
	if err != nil {
		t.Fatalf("read first: %v", err)
	}
	if !bytes.Equal(gotFirst, first) {
		t.Fatalf("first frame mismatch:\n got=%q\nwant=%q", gotFirst, first)
	}
	gotSecond, err := readLSPFrame(reader)
	if err != nil {
		t.Fatalf("read second: %v", err)
	}
	if !bytes.Equal(gotSecond, second) {
		t.Fatalf("second frame mismatch:\n got=%q\nwant=%q", gotSecond, second)
	}
	if _, err := readLSPFrame(reader); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF after the final frame, got %v", err)
	}
}

// TestEnqueueDropsCancelledQueuedRequest verifies latest-wins at the outbound
// queue: a cancellation removes a request that has not been written yet.
func TestEnqueueDropsCancelledQueuedRequest(t *testing.T) {
	session := &Session{}
	session.outCond = sync.NewCond(&session.outMu)
	request := []byte(`{"jsonrpc":"2.0","id":7,"method":"textDocument/inlayHint","params":{}}`)
	if err := session.enqueueMessage(request); err != nil {
		t.Fatalf("enqueue request: %v", err)
	}
	cancel := []byte(`{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":7}}`)
	if err := session.enqueueMessage(cancel); err != nil {
		t.Fatalf("enqueue cancel: %v", err)
	}

	session.outMu.Lock()
	defer session.outMu.Unlock()
	if len(session.outNormal) != 0 {
		t.Fatalf("cancelled queued request was not removed: %d left", len(session.outNormal))
	}
	if len(session.outHigh) != 0 {
		t.Fatalf("cancel for an unsent request should not be queued: %d", len(session.outHigh))
	}
	if session.outNormalLen != 0 {
		t.Fatalf("queued byte count = %d, want 0", session.outNormalLen)
	}
}

// TestEnqueuePrioritizesCancellationForInFlightRequest verifies that a cancel
// for a request already on the wire uses the priority lane while normal
// requests remain FIFO.
func TestEnqueuePrioritizesCancellationForInFlightRequest(t *testing.T) {
	session := &Session{}
	session.outCond = sync.NewCond(&session.outMu)
	request := []byte(`{"jsonrpc":"2.0","id":8,"method":"textDocument/inlayHint","params":{}}`)
	if err := session.enqueueMessage(request); err != nil {
		t.Fatalf("enqueue request: %v", err)
	}
	cancel := []byte(`{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":7}}`)
	if err := session.enqueueMessage(cancel); err != nil {
		t.Fatalf("enqueue cancel: %v", err)
	}

	session.outMu.Lock()
	defer session.outMu.Unlock()
	if len(session.outHigh) != 1 || len(session.outNormal) != 1 {
		t.Fatalf("queues = high:%d normal:%d, want 1/1", len(session.outHigh), len(session.outNormal))
	}
}

// TestReadLSPFrameRejectsMalformedHeaders covers missing length, invalid
// length, oversized payloads, and oversized headers.
func TestReadLSPFrameRejectsMalformedHeaders(t *testing.T) {
	cases := map[string]string{
		"missing":     "Content-Type: x\r\n\r\n{}",
		"bad-number":  "Content-Length: abc\r\n\r\n{}",
		"negative":    "Content-Length: -5\r\n\r\n{}",
		"zero":        "Content-Length: 0\r\n\r\n",
		"too-large":   fmt.Sprintf("Content-Length: %d\r\n\r\n", MaxLSPMessageBytes+1),
		"bad-header":  "not-a-header\r\n\r\n{}",
		"header-over": "X-Pad: " + strings.Repeat("a", maxLSPHeaderBytes+10) + "\r\nContent-Length: 2\r\n\r\n{}",
	}
	for name, input := range cases {
		reader := bufio.NewReader(strings.NewReader(input))
		if _, err := readLSPFrame(reader); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
	}
	// A declared length larger than the actual content must return an EOF-like
	// error rather than truncated JSON.
	reader := bufio.NewReader(strings.NewReader("Content-Length: 20\r\n\r\n{}"))
	if _, err := readLSPFrame(reader); err == nil {
		t.Fatalf("truncated payload should return an error")
	}
	// A frame with a valid length but invalid JSON payload must also fail so
	// invalid content is not forwarded to the client.
	reader = bufio.NewReader(strings.NewReader("Content-Length: 5\r\n\r\n{bad}"))
	if _, err := readLSPFrame(reader); err == nil {
		t.Fatalf("invalid JSON payload should return an error")
	}
}

// TestSessionWriteMessage verifies that the written header byte count matches
// the payload and Content-Length.
func TestSessionWriteMessage(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	defer reader.Close()
	session := &Session{stdin: writer}
	// Leading and trailing whitespace must be preserved as-is; Content-Length
	// uses the original byte count.
	payload := []byte("  {\"jsonrpc\":\"2.0\",\"id\":7,\"method\":\"prüfen\"}\n")
	go func() {
		_ = session.writeMessage(payload)
		_ = writer.Close()
	}()
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	wantPrefix := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(payload))
	if !bytes.HasPrefix(data, []byte(wantPrefix)) {
		t.Fatalf("wrong frame header: %q", data[:minInt(len(data), len(wantPrefix))])
	}
	if !bytes.Equal(data[len(wantPrefix):], payload) {
		t.Fatalf("frame payload is not exact: %q", data[len(wantPrefix):])
	}
	for name, invalid := range map[string][]byte{
		"empty":   {0},
		"array":   []byte(`[]`),
		"invalid": []byte(`{"jsonrpc":`),
	} {
		if err := session.writeMessage(invalid); err == nil {
			t.Fatalf("%s payload should be rejected", name)
		}
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// TestPoolHelperProcess is a fake LSP server controlled by an environment
// variable, used by the pool tests. It runs only in the child process selected
// by -test.run; it returns immediately during regular test runs.
func TestPoolHelperProcess(t *testing.T) {
	if os.Getenv("FOX_LSP_HELPER") != "1" {
		return
	}
	reader := bufio.NewReader(os.Stdin)
	write := func(value any) {
		payload, err := json.Marshal(value)
		if err != nil {
			os.Exit(2)
		}
		if _, err := fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n", len(payload)); err != nil {
			os.Exit(2)
		}
		if _, err := os.Stdout.Write(payload); err != nil {
			os.Exit(2)
		}
	}
	for {
		payload, err := readLSPFrame(reader)
		if err != nil {
			os.Exit(0)
		}
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(payload, &request); err != nil {
			os.Exit(2)
		}
		switch request.Method {
		case "initialize":
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      request.ID,
				"result":  map[string]any{"capabilities": map[string]any{"hoverProvider": true}},
			})
		case "echo":
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      request.ID,
				"result":  request.Params,
			})
		case "__stderr":
			_, _ = fmt.Fprintln(os.Stderr, "helper-stderr-marker")
			write(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": map[string]any{"ok": true}})
		case "shutdown":
			write(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": nil})
		case "exit":
			os.Exit(0)
		default:
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      request.ID,
				"error":   map[string]any{"code": -32601, "message": "method not found"},
			})
		}
	}
}

// poolHelperConfig returns a user configuration pointing at the current test
// binary.
func poolHelperConfig() map[string]config.LSPConfig {
	return map[string]config.LSPConfig{
		"go": {
			Command: os.Args[0],
			Args:    []string{"-test.run=TestPoolHelperProcess"},
			Env:     map[string]string{"FOX_LSP_HELPER": "1"},
		},
	}
}

// waitPoolEvent waits for a pool event matching the predicate.
func waitPoolEvent(t *testing.T, events <-chan Event, timeout time.Duration, predicate func(Event) bool) Event {
	t.Helper()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		select {
		case event := <-events:
			if event.Type == EventError {
				t.Fatalf("pool returned an error event: %s", event.Error)
			}
			if predicate(event) {
				return event
			}
		case <-deadline.C:
			t.Fatal("timed out waiting for an LSP event")
		}
	}
}

// messageHasID reports whether the event payload is a JSON-RPC response with the
// given id.
func messageHasID(event Event, id string) bool {
	if event.Type != EventMessage {
		return false
	}
	var message struct {
		ID json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(event.Payload, &message); err != nil {
		return false
	}
	return string(message.ID) == id
}

func TestPoolForwardsLSPMessages(t *testing.T) {
	root := t.TempDir()
	workspace := t.TempDir()
	resolver := NewResolver(filepath.Join(root, "lsp"), poolHelperConfig())
	events := make(chan Event, 128)
	pool := NewPool(resolver, func(event Event) { events <- event }, 1)
	defer pool.Close()

	started, err := pool.Start(context.Background(), StartOptions{
		SessionID:     "session-1",
		Language:      "go",
		WorkspaceRoot: workspace,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !started.OK || started.Source != SourceConfig || started.PID <= 0 {
		t.Fatalf("unexpected Start result: %+v", started)
	}
	if started.Language != "go" || started.WorkspaceRoot == "" {
		t.Fatalf("unexpected Start metadata: %+v", started)
	}
	if len(pool.List().Sessions) != 1 {
		t.Fatalf("List should return 1 session")
	}

	// 1. initialize request and response.
	initialize := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"processId":null}}`)
	if err := pool.Send("session-1", initialize); err != nil {
		t.Fatalf("Send initialize: %v", err)
	}
	initializeEvent := waitPoolEvent(t, events, 5*time.Second, func(event Event) bool {
		return messageHasID(event, "1")
	})
	if initializeEvent.SessionID != "session-1" || initializeEvent.Language != "go" {
		t.Fatalf("wrong message event metadata: %+v", initializeEvent)
	}
	var initializeResponse struct {
		Result struct {
			Capabilities struct {
				HoverProvider bool `json:"hoverProvider"`
			} `json:"capabilities"`
		} `json:"result"`
	}
	if err := json.Unmarshal(initializeEvent.Payload, &initializeResponse); err != nil {
		t.Fatalf("failed to parse initialize response: %v", err)
	}
	if !initializeResponse.Result.Capabilities.HoverProvider {
		t.Fatalf("initialize response content is missing: %s", initializeEvent.Payload)
	}

	// 2. A payload with Unicode and special characters must reach the child
	// process and return unchanged.
	echo := []byte(`{"jsonrpc":"2.0","id":2,"method":"echo","params":{"text":"Grüße\u0000<&>\n","n":42}}`)
	if err := pool.Send("session-1", echo); err != nil {
		t.Fatalf("Send echo: %v", err)
	}
	echoEvent := waitPoolEvent(t, events, 5*time.Second, func(event Event) bool {
		return messageHasID(event, "2")
	})
	var echoMessage struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(echoEvent.Payload, &echoMessage); err != nil {
		t.Fatalf("failed to parse echo response: %v", err)
	}
	var echoResult struct {
		Text string `json:"text"`
		N    int    `json:"n"`
	}
	if err := json.Unmarshal(echoMessage.Result, &echoResult); err != nil {
		t.Fatalf("failed to parse echo result: %v", err)
	}
	if echoResult.Text != "Grüße\x00<&>\n" || echoResult.N != 42 {
		t.Fatalf("echo payload was mangled: %+v", echoResult)
	}

	// 3. stderr text event.
	if err := pool.Send("session-1", []byte(`{"jsonrpc":"2.0","id":3,"method":"__stderr","params":{}}`)); err != nil {
		t.Fatalf("Send __stderr: %v", err)
	}
	// stderr and stdout are separate pipes, so event order is not guaranteed;
	// collect the stderr event and the id=3 response in the same loop to avoid
	// dropping whichever arrives first.
	stderrTimer := time.NewTimer(5 * time.Second)
	seenStderr, seenResponse := false, false
	for !seenStderr || !seenResponse {
		select {
		case event := <-events:
			if event.Type == EventError {
				t.Fatalf("pool returned an error event: %s", event.Error)
			}
			if event.Type == EventStderr && strings.Contains(event.Text, "helper-stderr-marker") {
				if event.SessionID != "session-1" {
					t.Fatalf("wrong sessionId on stderr event: %+v", event)
				}
				seenStderr = true
			}
			if messageHasID(event, "3") {
				seenResponse = true
			}
		case <-stderrTimer.C:
			t.Fatalf("timed out waiting for stderr or the id=3 response (stderr=%v response=%v)", seenStderr, seenResponse)
		}
	}
	stderrTimer.Stop()

	// 4. Non-object or invalid JSON payloads must be rejected.
	if err := pool.Send("session-1", []byte(`[]`)); err == nil {
		t.Fatalf("array payload should be rejected")
	} else {
		var lspErr *Error
		if !errors.As(err, &lspErr) || lspErr.Code != CodeInvalidRequest {
			t.Fatalf("expected invalid_request, got %v", err)
		}
	}

	// 5. Exceeding the concurrency limit must return pool_limit_reached.
	if _, err := pool.Start(context.Background(), StartOptions{SessionID: "session-2", Language: "go", WorkspaceRoot: workspace}); err == nil {
		t.Fatalf("exceeding the LSP concurrency limit should fail")
	} else {
		var lspErr *Error
		if !errors.As(err, &lspErr) || lspErr.Code != CodePoolLimit {
			t.Fatalf("expected pool_limit_reached, got %v", err)
		}
	}

	// 6. An exit notification makes the child exit with code 0, emit an exit
	// event, and remove the session.
	if err := pool.Send("session-1", []byte(`{"jsonrpc":"2.0","method":"exit"}`)); err != nil {
		t.Fatalf("Send exit: %v", err)
	}
	exitEvent := waitPoolEvent(t, events, 5*time.Second, func(event Event) bool {
		return event.Type == EventExit && event.SessionID == "session-1"
	})
	if exitEvent.ExitCode != 0 || exitEvent.Signal != "" {
		t.Fatalf("wrong normal-exit event: %+v", exitEvent)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(pool.List().Sessions) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("session was not removed from the pool after the process exited")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestPoolStopTerminatesProcessGroup verifies that stop terminates a running
// session.
func TestPoolStopTerminatesProcessGroup(t *testing.T) {
	root := t.TempDir()
	resolver := NewResolver(filepath.Join(root, "lsp"), poolHelperConfig())
	events := make(chan Event, 64)
	pool := NewPool(resolver, func(event Event) { events <- event }, 0)
	defer pool.Close()
	if _, err := pool.Start(context.Background(), StartOptions{SessionID: "stop-me", Language: "go", WorkspaceRoot: t.TempDir()}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := pool.Stop(context.Background(), "stop-me", 2*time.Second); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	exitEvent := waitPoolEvent(t, events, 5*time.Second, func(event Event) bool {
		return event.Type == EventExit && event.SessionID == "stop-me"
	})
	// SIGTERM is sent before stdin is closed, so the child may exit with 143 or
	// 0; either means the process has been reaped.
	if exitEvent.ExitCode != 143 && exitEvent.ExitCode != 0 {
		t.Fatalf("unexpected exit code after stop: %+v", exitEvent)
	}
	if err := pool.Stop(context.Background(), "stop-me", time.Second); err == nil {
		t.Fatalf("stopping a nonexistent session should fail")
	}
}
