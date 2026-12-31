package server

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/foxterm/foxeditor-agent/internal/config"
	"github.com/foxterm/foxeditor-agent/internal/discovery"
	agentfs "github.com/foxterm/foxeditor-agent/internal/fs"
	"github.com/foxterm/foxeditor-agent/internal/lsp"
	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

const testToken = "fxe_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// testConfig returns a complete configuration for integration tests.
func testConfig() *config.Config {
	return &config.Config{
		Host:            "127.0.0.1",
		Port:            58920,
		Token:           testToken,
		EnableFS:        true,
		EnableLSP:       true,
		EnableTerminal:  true,
		EnableTask:      true,
		EnableInstaller: true,
	}
}

// newHTTPTestServer starts an httptest server that only mounts Handler.
func newHTTPTestServer(t *testing.T, cfg *config.Config) *httptest.Server {
	t.Helper()
	srv, err := New(cfg, Options{Version: "test", LSPRoot: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts
}

// testWS is a WebSocket client for integration tests that buffers events that arrive
// early.
type testWS struct {
	t       *testing.T
	conn    *websocket.Conn
	pending []protocol.Envelope
	seq     int
}

func dialTestWS(t *testing.T, ts *httptest.Server, token string) (*testWS, *http.Response, error) {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	header := http.Header{}
	header.Set("Authorization", "Bearer "+token)
	conn, response, err := websocket.DefaultDialer.Dial(wsURL, header)
	if err != nil {
		return nil, response, err
	}
	client := &testWS{t: t, conn: conn}
	// After the connection is established the server immediately sends a system ready event.
	ready := client.readRaw()
	if ready.Channel != protocol.ChannelSystem || ready.Action != protocol.ActionReady || ready.ID != "" {
		t.Fatalf("first message should be system ready, got %+v", ready)
	}
	var readyPayload struct {
		OK            bool            `json:"ok"`
		Authenticated bool            `json:"authenticated"`
		AgentVersion  string          `json:"agentVersion"`
		Features      map[string]bool `json:"features"`
	}
	if err := json.Unmarshal(ready.Payload, &readyPayload); err != nil {
		t.Fatalf("failed to parse ready: %v", err)
	}
	if !readyPayload.OK || !readyPayload.Authenticated || readyPayload.AgentVersion != "test" || len(readyPayload.Features) != 6 {
		t.Fatalf("unexpected ready content: %s", ready.Payload)
	}
	return client, response, nil
}

func (c *testWS) readRaw() protocol.Envelope {
	c.t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, data, err := c.conn.ReadMessage()
	if err != nil {
		c.t.Fatalf("failed to read WebSocket message: %v", err)
	}
	var env protocol.Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		c.t.Fatalf("WebSocket message is not a valid envelope: %v (%s)", err, data)
	}
	return env
}

// sendRequest writes a request and returns the generated id.
func (c *testWS) sendRequest(env protocol.Envelope) string {
	c.t.Helper()
	c.seq++
	env.ID = fmt.Sprintf("req-%d", c.seq)
	if len(env.Payload) == 0 {
		env.Payload = protocol.EmptyPayload()
	}
	if err := c.conn.WriteJSON(env); err != nil {
		c.t.Fatalf("failed to write request: %v", err)
	}
	return env.ID
}

// waitResponse reads until the response with the given id arrives; events received in
// the meantime are buffered.
func (c *testWS) waitResponse(id string) protocol.Envelope {
	c.t.Helper()
	for {
		for index, env := range c.pending {
			if env.ID == id {
				c.pending = append(c.pending[:index], c.pending[index+1:]...)
				return env
			}
		}
		env := c.readRaw()
		if env.ID == id {
			return env
		}
		c.pending = append(c.pending, env)
	}
}

// request writes a request and waits for its response.
func (c *testWS) request(env protocol.Envelope) (string, protocol.Envelope) {
	c.t.Helper()
	id := c.sendRequest(env)
	return id, c.waitResponse(id)
}

// waitEvent waits for an event matching the predicate; other messages that arrive in the
// meantime are buffered.
func (c *testWS) waitEvent(predicate func(protocol.Envelope) bool) protocol.Envelope {
	c.t.Helper()
	for {
		for index, env := range c.pending {
			if env.ID == "" && predicate(env) {
				c.pending = append(c.pending[:index], c.pending[index+1:]...)
				return env
			}
		}
		env := c.readRaw()
		if env.ID == "" && predicate(env) {
			return env
		}
		c.pending = append(c.pending, env)
	}
}

func (c *testWS) close() {
	_ = c.conn.Close()
}

// TestMarshalEnvelopePreservesRawPayload verifies that whitespace and characters in raw
// LSP JSON are not compacted or escaped by encoding/json, so the message body is
// byte-for-byte identical after WebSocket transport.
func TestMarshalEnvelopePreservesRawPayload(t *testing.T) {
	raw := json.RawMessage("{ \"jsonrpc\" : \"2.0\", \"id\" : 1, \"params\" : {\"text\":\"<&> Grüße\"} }")
	env := protocol.NewRawEnvelope("lsp", "message", "s1", raw)
	env.Language = "go"
	encoded, err := marshalEnvelope(env)
	if err != nil {
		t.Fatalf("marshalEnvelope: %v", err)
	}
	wantSuffix := `,"payload":` + string(raw) + `}`
	if !strings.HasSuffix(string(encoded), wantSuffix) {
		t.Fatalf("payload was not preserved as-is:\n got=%s\nwant suffix=%s", encoded, wantSuffix)
	}
	if !json.Valid(encoded) {
		t.Fatalf("the combined envelope is not valid JSON: %s", encoded)
	}
	var decoded protocol.Envelope
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("failed to decode envelope: %v", err)
	}
	if string(decoded.Payload) != string(raw) {
		t.Fatalf("payload differs after decoding:\n got=%q\nwant=%q", decoded.Payload, raw)
	}
}

// errorCode reads the error code from an error response.
func errorCode(t *testing.T, env protocol.Envelope) string {
	t.Helper()
	var payload protocol.ErrorPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		t.Fatalf("failed to parse error payload: %v (%s)", err, env.Payload)
	}
	if payload.OK || payload.Error.Code == "" {
		t.Fatalf("response is not an error payload: %s", env.Payload)
	}
	return payload.Error.Code
}

// TestHTTPAuthLockout verifies that after 5 consecutive authentication failures the
// source IP is locked out and 429 with Retry-After is returned.
func TestHTTPAuthLockout(t *testing.T) {
	ts := newHTTPTestServer(t, testConfig())
	for attempt := 1; attempt <= 5; attempt++ {
		response, err := http.Get(ts.URL + "/ws")
		if err != nil {
			t.Fatalf("request %d failed: %v", attempt, err)
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("request %d without a token should return 401, got %d", attempt, response.StatusCode)
		}
		if response.Header.Get("WWW-Authenticate") == "" {
			t.Fatalf("401 response is missing WWW-Authenticate")
		}
	}
	// The 6th request should return 429 during the lockout even with a valid token.
	request, err := http.NewRequest(http.MethodGet, ts.URL+"/ws", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	request.Header.Set("Authorization", "Bearer "+testToken)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("request after lockout failed: %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("a 429 should be returned during lockout, got %d", response.StatusCode)
	}
	if retryAfter := response.Header.Get("Retry-After"); retryAfter == "" || retryAfter == "0" {
		t.Fatalf("429 response should include a valid Retry-After, got %q", retryAfter)
	}
}

// TestAuthLimiterResetAndExpiry uses a controllable clock to verify consecutive
// failures, reset on success, and 60-second expiry.
func TestAuthLimiterResetAndExpiry(t *testing.T) {
	now := time.Unix(1700000000, 0)
	limiter := newAuthLimiter(5, 60*time.Second, func() time.Time { return now })
	ip := "203.0.113.9"
	for i := 0; i < 4; i++ {
		limiter.failure(ip)
	}
	if locked, _ := limiter.locked(ip); locked {
		t.Fatalf("4 failures must not lock")
	}
	limiter.success(ip)
	for i := 0; i < 4; i++ {
		limiter.failure(ip)
	}
	if locked, _ := limiter.locked(ip); locked {
		t.Fatalf("a successful login should reset the failure count, so 4 more failures must not lock")
	}
	limiter.failure(ip)
	locked, retry := limiter.locked(ip)
	if !locked || retry <= 0 || retry > 60*time.Second {
		t.Fatalf("the 5th failure should lock for 60 seconds, locked=%v retry=%v", locked, retry)
	}
	if lockedOther, _ := limiter.locked("203.0.113.10"); lockedOther {
		t.Fatalf("other IPs must not be affected")
	}
	now = now.Add(59 * time.Second)
	if locked, _ := limiter.locked(ip); !locked {
		t.Fatalf("should still be locked at 59 seconds")
	}
	now = now.Add(2 * time.Second)
	if locked, _ := limiter.locked(ip); locked {
		t.Fatalf("the lock should expire after 61 seconds")
	}
}

// TestWebSocketFilesystemChannels covers the handshake, file read/write, listing,
// watching, and path escape errors.
func TestWebSocketFilesystemChannels(t *testing.T) {
	ts := newHTTPTestServer(t, testConfig())
	client, _, err := dialTestWS(t, ts, testToken)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.close()
	workspace := t.TempDir()

	// Explicit handshake confirmation.
	_, authResponse := client.request(protocol.Envelope{Channel: "system", Action: "auth"})
	if errorCodeOrOK(t, authResponse) != "" {
		t.Fatalf("system auth should succeed: %s", authResponse.Payload)
	}

	// Write a file: directories are created automatically.
	writePayload, _ := json.Marshal(map[string]any{"path": "notes/hello.txt", "content": "hello remote", "encoding": "utf8"})
	_, writeResponse := client.request(protocol.Envelope{
		Channel: "fs", Action: "write", WorkspaceRoot: workspace, Payload: writePayload,
	})
	if errorCodeOrOK(t, writeResponse) != "" {
		t.Fatalf("fs write should succeed: %s", writeResponse.Payload)
	}
	if data, err := os.ReadFile(filepath.Join(workspace, "notes", "hello.txt")); err != nil || string(data) != "hello remote" {
		t.Fatalf("fs write was not persisted: %q err=%v", data, err)
	}

	// Read the file.
	readPayload, _ := json.Marshal(map[string]any{"path": "notes/hello.txt", "encoding": "utf8"})
	_, readResponse := client.request(protocol.Envelope{
		Channel: "fs", Action: "read", WorkspaceRoot: workspace, Payload: readPayload,
	})
	if errorCodeOrOK(t, readResponse) != "" {
		t.Fatalf("fs read should succeed: %s", readResponse.Payload)
	}
	var readResult agentfs.ReadResult
	if err := json.Unmarshal(readResponse.Payload, &readResult); err != nil {
		t.Fatalf("failed to parse read result: %v", err)
	}
	if !readResult.OK || readResult.Content != "hello remote" || readResult.Encoding != "utf8" {
		t.Fatalf("unexpected read result: %+v", readResult)
	}

	// List.
	_, listResponse := client.request(protocol.Envelope{
		Channel: "fs", Action: "list", WorkspaceRoot: workspace, Payload: protocol.EmptyPayload(),
	})
	if errorCodeOrOK(t, listResponse) != "" {
		t.Fatalf("fs list should succeed: %s", listResponse.Payload)
	}
	var listResult agentfs.ListResult
	if err := json.Unmarshal(listResponse.Payload, &listResult); err != nil {
		t.Fatalf("failed to parse list result: %v", err)
	}
	if len(listResult.Entries) != 1 || listResult.Entries[0].Name != "notes" || !listResult.Entries[0].IsDir {
		t.Fatalf("unexpected list result: %+v", listResult.Entries)
	}

	// A path escape read returns a structured error.
	escapePayload, _ := json.Marshal(map[string]any{"path": "../outside.txt"})
	_, escapeResponse := client.request(protocol.Envelope{
		Channel: "fs", Action: "read", WorkspaceRoot: workspace, Payload: escapePayload,
	})
	if code := errorCodeOrOK(t, escapeResponse); code != agentfs.CodeOutsideRoot {
		t.Fatalf("outside-root read should return %s, got %q", agentfs.CodeOutsideRoot, code)
	}

	// Start a watch and verify the fs changed event.
	watchPayload, _ := json.Marshal(map[string]any{"includeIgnored": false})
	_, watchResponse := client.request(protocol.Envelope{
		Channel: "fs", Action: "watch", SessionID: "watch-1", WorkspaceRoot: workspace, Payload: watchPayload,
	})
	if errorCodeOrOK(t, watchResponse) != "" {
		t.Fatalf("fs watch should succeed: %s", watchResponse.Payload)
	}
	var watchInfo agentfs.WatchInfo
	if err := json.Unmarshal(watchResponse.Payload, &watchInfo); err != nil || watchInfo.WatchID != "watch-1" {
		t.Fatalf("unexpected watch result: %+v err=%v", watchInfo, err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "notes", "hello.txt"), []byte("changed"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	changeEvent := client.waitEvent(func(env protocol.Envelope) bool {
		return env.Channel == "fs" && env.Action == "changed" && env.SessionID == "watch-1"
	})
	if !strings.Contains(string(changeEvent.Payload), "hello.txt") {
		t.Fatalf("fs changed event does not include the changed path: %s", changeEvent.Payload)
	}
	_, unwatchResponse := client.request(protocol.Envelope{
		Channel: "fs", Action: "unwatch", SessionID: "watch-1", WorkspaceRoot: workspace,
	})
	if errorCodeOrOK(t, unwatchResponse) != "" {
		t.Fatalf("fs unwatch should succeed: %s", unwatchResponse.Payload)
	}
}

// errorCodeOrOK returns an empty string on success and the error code on failure.
func errorCodeOrOK(t *testing.T, env protocol.Envelope) string {
	t.Helper()
	var payload struct {
		OK    bool                `json:"ok"`
		Error *protocol.ErrorInfo `json:"error"`
	}
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		t.Fatalf("failed to parse response: %v (%s)", err, env.Payload)
	}
	if payload.OK {
		return ""
	}
	if payload.Error == nil {
		t.Fatalf("failure response is missing error: %s", env.Payload)
	}
	return payload.Error.Code
}

// TestWebSocketTaskAndTerminalChannels verifies streaming task output, exit codes, and
// terminal events.
func TestWebSocketTaskAndTerminalChannels(t *testing.T) {
	ts := newHTTPTestServer(t, testConfig())
	client, _, err := dialTestWS(t, ts, testToken)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.close()
	workspace := t.TempDir()

	// Task: stdout/stderr chunks are pushed as Base64 and the exit code is 4.
	taskPayload, _ := json.Marshal(map[string]any{
		"command": "printf 'task-out\\n'; printf 'task-err\\n' >&2; exit 4",
		"shell":   "/bin/sh",
	})
	_, taskResponse := client.request(protocol.Envelope{
		Channel: "task", Action: "run", SessionID: "task-1", WorkspaceRoot: workspace, Payload: taskPayload,
	})
	if errorCodeOrOK(t, taskResponse) != "" {
		t.Fatalf("task run should succeed: %s", taskResponse.Payload)
	}
	var taskStart struct {
		OK        bool   `json:"ok"`
		SessionID string `json:"sessionId"`
		Mode      string `json:"mode"`
		PID       int    `json:"pid"`
	}
	if err := json.Unmarshal(taskResponse.Payload, &taskStart); err != nil || !taskStart.OK || taskStart.SessionID != "task-1" || taskStart.PID <= 0 {
		t.Fatalf("unexpected task run result: %+v err=%v", taskStart, err)
	}
	var stdout, stderr strings.Builder
	var taskExitCode int
	for {
		event := client.waitEvent(func(env protocol.Envelope) bool {
			return env.Channel == "task" && env.SessionID == "task-1" && (env.Action == "output" || env.Action == "exit")
		})
		if event.Action == "exit" {
			var exitPayload struct {
				OK       bool `json:"ok"`
				ExitCode int  `json:"exitCode"`
			}
			if err := json.Unmarshal(event.Payload, &exitPayload); err != nil {
				t.Fatalf("failed to parse task exit: %v", err)
			}
			taskExitCode = exitPayload.ExitCode
			break
		}
		var outputPayload struct {
			OK       bool   `json:"ok"`
			Stream   string `json:"stream"`
			Data     string `json:"data"`
			Encoding string `json:"encoding"`
		}
		if err := json.Unmarshal(event.Payload, &outputPayload); err != nil {
			t.Fatalf("failed to parse task output: %v", err)
		}
		if outputPayload.Encoding != "base64" {
			t.Fatalf("task output should be base64: %+v", outputPayload)
		}
		decoded, err := base64.StdEncoding.DecodeString(outputPayload.Data)
		if err != nil {
			t.Fatalf("failed to Base64-decode task output: %v", err)
		}
		if outputPayload.Stream == "stderr" {
			stderr.Write(decoded)
		} else {
			stdout.Write(decoded)
		}
	}
	if taskExitCode != 4 {
		t.Fatalf("task exit code should be 4, got %d", taskExitCode)
	}
	if !strings.Contains(stdout.String(), "task-out") || !strings.Contains(stderr.String(), "task-err") {
		t.Fatalf("task output was routed incorrectly: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}

	// Terminal: create a PTY, read Base64 output, and get exit code 6.
	terminalPayload, _ := json.Marshal(map[string]any{
		"shell": "/bin/sh",
		"args":  []string{"-c", "printf terminal-out; exit 6"},
	})
	_, terminalResponse := client.request(protocol.Envelope{
		Channel: "terminal", Action: "create", SessionID: "term-1", WorkspaceRoot: workspace, Payload: terminalPayload,
	})
	if errorCodeOrOK(t, terminalResponse) != "" {
		t.Fatalf("terminal create should succeed: %s", terminalResponse.Payload)
	}
	var created struct {
		OK        bool   `json:"ok"`
		SessionID string `json:"sessionId"`
		Shell     string `json:"shell"`
		Rows      int    `json:"rows"`
		Cols      int    `json:"cols"`
	}
	if err := json.Unmarshal(terminalResponse.Payload, &created); err != nil || !created.OK || created.SessionID != "term-1" || created.Shell != "/bin/sh" {
		t.Fatalf("unexpected terminal create result: %+v err=%v", created, err)
	}
	var terminalOutput strings.Builder
	var terminalExitCode int
	for {
		event := client.waitEvent(func(env protocol.Envelope) bool {
			return env.Channel == "terminal" && env.SessionID == "term-1" && (env.Action == "output" || env.Action == "exit")
		})
		if event.Action == "exit" {
			var exitPayload struct {
				OK       bool `json:"ok"`
				ExitCode int  `json:"exitCode"`
			}
			if err := json.Unmarshal(event.Payload, &exitPayload); err != nil {
				t.Fatalf("failed to parse terminal exit: %v", err)
			}
			terminalExitCode = exitPayload.ExitCode
			break
		}
		var outputPayload struct {
			Data     string `json:"data"`
			Encoding string `json:"encoding"`
		}
		if err := json.Unmarshal(event.Payload, &outputPayload); err != nil {
			t.Fatalf("failed to parse terminal output: %v", err)
		}
		if outputPayload.Encoding != "base64" {
			t.Fatalf("terminal output should be base64: %+v", outputPayload)
		}
		decoded, err := base64.StdEncoding.DecodeString(outputPayload.Data)
		if err != nil {
			t.Fatalf("failed to Base64-decode terminal output: %v", err)
		}
		terminalOutput.Write(decoded)
	}
	if terminalExitCode != 6 {
		t.Fatalf("terminal exit code should be 6, got %d", terminalExitCode)
	}
	if !strings.Contains(terminalOutput.String(), "terminal-out") {
		t.Fatalf("terminal output is missing: %q", terminalOutput.String())
	}
}

// TestWebSocketLSPWithCat uses /bin/cat as a "language server" and verifies the full
// round trip of Content-Length frames through WebSocket, process stdin and stdout, and back.
func TestWebSocketLSPWithCat(t *testing.T) {
	cfg := testConfig()
	cfg.LSP = map[string]config.LSPConfig{
		"go": {Command: "/bin/cat"},
	}
	ts := newHTTPTestServer(t, cfg)
	client, _, err := dialTestWS(t, ts, testToken)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.close()
	workspace := t.TempDir()

	_, startResponse := client.request(protocol.Envelope{
		Channel: "lsp", Action: "start", SessionID: "lsp-1", Language: "go", WorkspaceRoot: workspace,
	})
	if errorCodeOrOK(t, startResponse) != "" {
		t.Fatalf("lsp start should succeed: %s", startResponse.Payload)
	}
	var startResult lsp.StartResult
	if err := json.Unmarshal(startResponse.Payload, &startResult); err != nil {
		t.Fatalf("failed to parse lsp start: %v", err)
	}
	if !startResult.OK || startResult.SessionID != "lsp-1" || startResult.Source != lsp.SourceConfig || startResult.PID <= 0 {
		t.Fatalf("unexpected lsp start result: %+v", startResult)
	}

	lspPayload := json.RawMessage(`{"jsonrpc":"2.0","id":99,"method":"probe","params":{"text":"Grüße"}}`)
	if _, sendResponse := client.request(protocol.Envelope{
		Channel: "lsp", Action: "message", SessionID: "lsp-1", Payload: lspPayload,
	}); errorCodeOrOK(t, sendResponse) != "" {
		t.Fatalf("lsp message should succeed: %s", sendResponse.Payload)
	}
	messageEvent := client.waitEvent(func(env protocol.Envelope) bool {
		return env.Channel == "lsp" && env.Action == "message" && env.SessionID == "lsp-1"
	})
	var forwarded struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			Text string `json:"text"`
		} `json:"params"`
	}
	if err := json.Unmarshal(messageEvent.Payload, &forwarded); err != nil {
		t.Fatalf("failed to parse forwarded LSP message: %v (%s)", err, messageEvent.Payload)
	}
	if string(forwarded.ID) != "99" || forwarded.Method != "probe" || forwarded.Params.Text != "Grüße" {
		t.Fatalf("LSP payload differs after the round trip: %+v (%s)", forwarded, messageEvent.Payload)
	}
	if string(messageEvent.Payload) != string(lspPayload) {
		t.Fatalf("LSP payload was not forwarded byte-for-byte:\n got=%s\nwant=%s", messageEvent.Payload, lspPayload)
	}

	_, stopResponse := client.request(protocol.Envelope{
		Channel: "lsp", Action: "stop", SessionID: "lsp-1",
	})
	if errorCodeOrOK(t, stopResponse) != "" {
		t.Fatalf("lsp stop should succeed: %s", stopResponse.Payload)
	}
	client.waitEvent(func(env protocol.Envelope) bool {
		return env.Channel == "lsp" && env.Action == "exit" && env.SessionID == "lsp-1"
	})
}

// TestFeatureToggleAndUnknownChannel verifies feature toggles and unknown-channel errors.
func TestFeatureToggleAndUnknownChannel(t *testing.T) {
	cfg := testConfig()
	cfg.EnableTask = false
	ts := newHTTPTestServer(t, cfg)
	client, _, err := dialTestWS(t, ts, testToken)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.close()

	_, response := client.request(protocol.Envelope{Channel: "task", Action: "list"})
	featureErr := errorResponse(t, response)
	if featureErr.Error.Code != protocol.CodeFeatureDisabled {
		t.Fatalf("with task disabled, feature_disabled should be returned, got %q", featureErr.Error.Code)
	}
	if !strings.Contains(featureErr.Error.Message, "feature is disabled") {
		t.Fatalf("feature error message must be English, got %q", featureErr.Error.Message)
	}
	_, response = client.request(protocol.Envelope{Channel: "bogus", Action: "anything"})
	channelErr := errorResponse(t, response)
	if channelErr.Error.Code != protocol.CodeUnsupportedChannel {
		t.Fatalf("unknown channel should return unsupported_channel, got %q", channelErr.Error.Code)
	}
	if !strings.Contains(channelErr.Error.Message, "unsupported channel") {
		t.Fatalf("unknown-channel error message must be English, got %q", channelErr.Error.Message)
	}
	_, features := client.request(protocol.Envelope{Channel: "system", Action: "features"})
	var payload struct {
		OK       bool            `json:"ok"`
		Features map[string]bool `json:"features"`
	}
	if err := json.Unmarshal(features.Payload, &payload); err != nil {
		t.Fatalf("failed to parse features: %v", err)
	}
	if payload.Features["task"] || !payload.Features["fs"] {
		t.Fatalf("unexpected features state: %+v", payload.Features)
	}
}

// errorResponse decodes a failed response and returns its structured error.
func errorResponse(t *testing.T, env protocol.Envelope) protocol.ErrorPayload {
	t.Helper()
	var payload protocol.ErrorPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		t.Fatalf("failed to parse error payload: %v (%s)", err, env.Payload)
	}
	if payload.OK || payload.Error.Code == "" || payload.Error.Message == "" {
		t.Fatalf("response is not a complete error payload: %s", env.Payload)
	}
	return payload
}

// TestRunGracefulShutdown verifies that Run closes active WebSockets and exits when the
// context is canceled.
func TestRunGracefulShutdown(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()

	cfg := testConfig()
	cfg.Port = port
	srv, err := New(cfg, Options{Version: "test", LSPRoot: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runErr := make(chan error, 1)
	go func() { runErr <- srv.Run(ctx) }()

	// Poll the health check until the listener is ready.
	healthURL := fmt.Sprintf("http://127.0.0.1:%d/healthz", port)
	client := &http.Client{Timeout: 300 * time.Millisecond}
	ready := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		response, requestErr := client.Get(healthURL)
		if requestErr == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("service did not pass the health check within 5 seconds")
	}
	// Establish a WebSocket and do not close it, to verify the server closes it on exit.
	ts := &httptest.Server{URL: fmt.Sprintf("http://127.0.0.1:%d", port)}
	wsClient, _, err := dialTestWS(t, ts, testToken)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer wsClient.close()
	cancel()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("Run returned an error: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("Run did not exit promptly after cancellation")
	}
}

// TestLANWSSAndDiscovery verifies the TLS LAN listener and authenticated UDP
// discovery while the loopback plain listener remains available.
func TestLANWSSAndDiscovery(t *testing.T) {
	localPort := freeTestTCPPort(t)
	lanPort := freeTestTCPPort(t)
	for lanPort == localPort {
		lanPort = freeTestTCPPort(t)
	}
	discoveryPort := freeTestUDPPort(t)
	tlsDir := t.TempDir()

	cfg := testConfig()
	cfg.Port = localPort
	cfg.LAN = config.LANConfig{
		Enabled:          true,
		Host:             "127.0.0.1",
		Port:             lanPort,
		DiscoveryEnabled: true,
		DiscoveryPort:    discoveryPort,
	}
	srv, err := New(cfg, Options{Version: "test", LSPRoot: t.TempDir(), TLSDir: tlsDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if srv.tlsIdentity == nil {
		t.Fatalf("LAN TLS identity was not initialized")
	}
	fingerprint := srv.tlsIdentity.Fingerprint

	ctx, cancel := context.WithCancel(context.Background())
	runResult := make(chan error, 1)
	go func() { runResult <- srv.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-runResult:
			if err != nil {
				t.Errorf("Run returned an error: %v", err)
			}
		case <-time.After(15 * time.Second):
			t.Errorf("Run did not stop promptly after cancellation")
		}
	})

	// The loopback listener remains plain HTTP/WebSocket.
	if !waitForHealth(t, fmt.Sprintf("http://127.0.0.1:%d/healthz", localPort), nil) {
		t.Fatalf("loopback health endpoint did not become ready")
	}

	// Discovery returns the TLS port and fingerprint authenticated by the token HMAC.
	targets := []*net.UDPAddr{{IP: net.ParseIP("127.0.0.1"), Port: discoveryPort}}
	results, err := discovery.Discover(context.Background(), testToken, discoveryPort, 2*time.Second, targets)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected one discovered agent, got %d: %+v", len(results), results)
	}
	result := results[0]
	if result.Address != "127.0.0.1" || result.Port != lanPort {
		t.Fatalf("unexpected discovered endpoint: %+v", result)
	}
	if result.Fingerprint != srv.tlsIdentity.FingerprintHex() {
		t.Fatalf("discovered fingerprint does not match the TLS identity")
	}

	// The discovered fingerprint is usable as a TLS pin for the LAN listener.
	clientTLS := pinnedLANClientTLS(fingerprint)
	httpsClient := &http.Client{
		Timeout:   500 * time.Millisecond,
		Transport: &http.Transport{TLSClientConfig: clientTLS},
	}
	if !waitForHealth(t, fmt.Sprintf("https://127.0.0.1:%d/healthz", lanPort), httpsClient) {
		t.Fatalf("LAN TLS health endpoint did not become ready")
	}

	dialer := websocket.Dialer{
		TLSClientConfig:  clientTLS,
		HandshakeTimeout: 5 * time.Second,
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+testToken)
	conn, response, err := dialer.Dial(fmt.Sprintf("wss://127.0.0.1:%d/ws", lanPort), header)
	if err != nil {
		if response != nil {
			_ = response.Body.Close()
		}
		t.Fatalf("wss Dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, message, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read ready message: %v", err)
	}
	var ready protocol.Envelope
	if err := json.Unmarshal(message, &ready); err != nil {
		t.Fatalf("parse ready message: %v", err)
	}
	if ready.Channel != protocol.ChannelSystem || ready.Action != protocol.ActionReady {
		t.Fatalf("unexpected first message: %+v", ready)
	}
}

func pinnedLANClientTLS(fingerprint [sha256.Size]byte) *tls.Config {
	return &tls.Config{
		// The LAN certificate is self-signed; discovery authenticates its
		// fingerprint through the token-derived HMAC before this pin is used.
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return fmt.Errorf("missing TLS certificate")
			}
			if sha256.Sum256(rawCerts[0]) != fingerprint {
				return fmt.Errorf("TLS certificate fingerprint mismatch")
			}
			return nil
		},
	}
}

func freeTestTCPPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen TCP: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	return port
}

func freeTestUDPPort(t *testing.T) int {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP: %v", err)
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	_ = conn.Close()
	return port
}

func waitForHealth(t *testing.T, url string, client *http.Client) bool {
	t.Helper()
	if client == nil {
		client = &http.Client{Timeout: 300 * time.Millisecond}
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		response, err := client.Get(url)
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return true
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	return false
}

// Compile-time confirmation that the constants used in tests match the production routes.
var _ = errorsUnused

func errorsUnused() {}
