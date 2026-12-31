package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/foxterm/foxeditor-agent/internal/config"
	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/server"
)

const clientTestToken = "fxe_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// clientTestConfig returns a complete loopback-only test configuration.
func clientTestConfig() *config.Config {
	return &config.Config{
		Host:            "127.0.0.1",
		Port:            58920,
		Token:           clientTestToken,
		EnableFS:        true,
		EnableLSP:       true,
		EnableTerminal:  true,
		EnableTask:      true,
		EnableInstaller: true,
	}
}

// newClientTestServer starts the agent HTTP handler in an httptest server.
func newClientTestServer(t *testing.T, configure func(*config.Config)) *httptest.Server {
	t.Helper()
	cfg := clientTestConfig()
	if configure != nil {
		configure(cfg)
	}
	service, err := server.New(cfg, server.Options{Version: "test", LSPRoot: t.TempDir()})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(service.Handler())
	t.Cleanup(ts.Close)
	return ts
}

// portFromURL extracts the TCP port from an http test server URL.
func portFromURL(t *testing.T, raw string) int {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse server URL %q: %v", raw, err)
	}
	_, portText, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		t.Fatalf("split server address %q: %v", parsed.Host, err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatalf("parse server port %q: %v", portText, err)
	}
	return port
}

// freeTCPPort reserves and releases a loopback TCP port for a test server.
func freeTCPPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate TCP port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("release TCP port: %v", err)
	}
	return port
}

// freeUDPPort reserves and releases a loopback UDP port for discovery tests.
func freeUDPPort(t *testing.T) int {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("allocate UDP port: %v", err)
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	if err := conn.Close(); err != nil {
		t.Fatalf("release UDP port: %v", err)
	}
	return port
}

// waitForTCP blocks until a TCP listener accepts connections or the timeout
// expires.
func waitForTCP(t *testing.T, address string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		conn, err := net.DialTimeout("tcp", address, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s: %v", address, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// clientTestHandler records events and close notifications. The event channel is
// buffered and tests consume events in the order they are delivered.
type clientTestHandler struct {
	events  chan *Event
	closed  chan string
	session atomic.Pointer[Session]
	onEvent func(*Event)
}

func newClientTestHandler() *clientTestHandler {
	return &clientTestHandler{
		events: make(chan *Event, 64),
		closed: make(chan string, 4),
	}
}

// OnEvent implements EventHandler.
func (h *clientTestHandler) OnEvent(event *Event) {
	h.events <- event
	if h.onEvent != nil {
		h.onEvent(event)
	}
}

// OnClosed implements EventHandler.
func (h *clientTestHandler) OnClosed(reason string) {
	h.closed <- reason
}

// waitEvent returns the next event matching predicate, discarding other events.
func (h *clientTestHandler) waitEvent(t *testing.T, predicate func(*Event) bool) *Event {
	t.Helper()
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case event := <-h.events:
			if predicate == nil || predicate(event) {
				return event
			}
		case <-timeout.C:
			t.Fatalf("timed out waiting for an event")
			return nil
		}
	}
}

// waitClosed waits for the unexpected-close notification.
func (h *clientTestHandler) waitClosed(t *testing.T) string {
	t.Helper()
	select {
	case reason := <-h.closed:
		return reason
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for OnClosed")
		return ""
	}
}

// expectNoClose fails if OnClosed is called within the duration.
func (h *clientTestHandler) expectNoClose(t *testing.T, duration time.Duration) {
	t.Helper()
	select {
	case reason := <-h.closed:
		t.Fatalf("OnClosed must not be called, got %q", reason)
	case <-time.After(duration):
	}
}

// connectLocalForTest opens a loopback session and closes it during cleanup.
func connectLocalForTest(t *testing.T, client *Client, port int, handler EventHandler) *Session {
	t.Helper()
	session, err := client.ConnectLocal(port, handler)
	if err != nil {
		t.Fatalf("ConnectLocal: %v", err)
	}
	if session == nil {
		t.Fatalf("ConnectLocal returned a nil session")
	}
	t.Cleanup(func() {
		_ = session.Close()
	})
	return session
}

// requireProtocolError asserts that err is a ProtocolError with the expected
// code. An empty expected code matches any protocol error.
func requireProtocolError(t *testing.T, err error, expectedCode string) *ProtocolError {
	t.Helper()
	if err == nil {
		t.Fatalf("expected an error with protocol code %q", expectedCode)
	}
	var protocolErr *ProtocolError
	if !errors.As(err, &protocolErr) {
		t.Fatalf("expected *ProtocolError, got %T: %v", err, err)
	}
	if expectedCode != "" && protocolErr.Code != expectedCode {
		t.Fatalf("unexpected protocol error code: got %q, want %q (%v)", protocolErr.Code, expectedCode, err)
	}
	return protocolErr
}

// requireAllFeatures asserts that every feature channel is enabled.
func requireAllFeatures(t *testing.T, features *FeatureSet) {
	t.Helper()
	if features == nil {
		t.Fatalf("feature set must not be nil")
	}
	if !features.System || !features.FS || !features.LSP || !features.Installer || !features.Terminal || !features.Task {
		t.Fatalf("all feature channels should be enabled: %+v", features)
	}
}

// startStubWebSocketServer starts a raw WebSocket endpoint for controlled
// protocol tests.
func startStubWebSocketServer(t *testing.T, serve func(*websocket.Conn)) *httptest.Server {
	t.Helper()
	upgrader := websocket.Upgrader{
		CheckOrigin: func(*http.Request) bool { return true },
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		serve(conn)
	}))
	t.Cleanup(ts.Close)
	return ts
}

// writeStubReady sends the initial system/ready event expected by Connect.
func writeStubReady(conn *websocket.Conn) error {
	payload, err := json.Marshal(map[string]any{
		"ok":              true,
		"authenticated":   true,
		"agentVersion":    "stub",
		"protocolVersion": protocol.ProtocolVersion,
		"hostname":        "stub-host",
		"os":              runtime.GOOS,
		"arch":            runtime.GOARCH,
		"pid":             1,
		"startedAt":       time.Now().UTC().Format(time.RFC3339),
		"uptimeSeconds":   0,
		"features": map[string]bool{
			protocol.ChannelSystem:    true,
			protocol.ChannelFS:        true,
			protocol.ChannelLSP:       true,
			protocol.ChannelInstaller: true,
			protocol.ChannelTerminal:  true,
			protocol.ChannelTask:      true,
		},
	})
	if err != nil {
		return err
	}
	return conn.WriteJSON(wireEnvelope{
		Channel: protocol.ChannelSystem,
		Action:  protocol.ActionReady,
		Payload: json.RawMessage(payload),
	})
}

// TestConnectLocalAndSystemChannel exercises loopback connection, host
// metadata, the system channel and raw requests.
func TestConnectLocalAndSystemChannel(t *testing.T) {
	ts := newClientTestServer(t, nil)
	port := portFromURL(t, ts.URL)
	handler := newClientTestHandler()
	client := NewClient(clientTestToken)
	client.SetConnectTimeoutMilliseconds(5000)
	session := connectLocalForTest(t, client, port, handler)
	if session.IsClosed() {
		t.Fatalf("a new session must be open")
	}

	endpoint := session.Server()
	if endpoint == nil || endpoint.Address != "127.0.0.1" || endpoint.Port != port || endpoint.Fingerprint != "" {
		t.Fatalf("unexpected session endpoint: %+v", endpoint)
	}

	host := session.Host()
	if host == nil {
		t.Fatalf("Host must be populated after Connect")
	}
	if !host.Authenticated || host.AgentVersion != "test" || host.ProtocolVersion != protocol.ProtocolVersion {
		t.Fatalf("unexpected host metadata: %+v", host)
	}
	if host.Hostname == "" || host.OS != runtime.GOOS || host.Arch != runtime.GOARCH || host.PID <= 0 {
		t.Fatalf("incomplete host metadata: %+v", host)
	}
	if _, err := time.Parse(time.RFC3339Nano, host.StartedAt); err != nil {
		t.Fatalf("StartedAt is not RFC 3339: %q (%v)", host.StartedAt, err)
	}
	if host.UptimeSeconds < 0 {
		t.Fatalf("uptime must not be negative: %d", host.UptimeSeconds)
	}
	requireAllFeatures(t, host.Features)

	info, err := session.Info()
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if info.AgentVersion != "test" || info.Hostname != host.Hostname {
		t.Fatalf("unexpected info result: %+v", info)
	}

	features, err := session.Features()
	if err != nil {
		t.Fatalf("Features: %v", err)
	}
	requireAllFeatures(t, features)

	ping, err := session.Ping()
	if err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if _, err := time.Parse(time.RFC3339Nano, ping.Time); err != nil {
		t.Fatalf("ping time is not RFC 3339: %q (%v)", ping.Time, err)
	}

	doctor, err := session.Doctor()
	if err != nil {
		t.Fatalf("Doctor: %v", err)
	}
	if !json.Valid([]byte(doctor.PayloadJSON)) || !strings.Contains(doctor.PayloadJSON, `"ok"`) {
		t.Fatalf("doctor report is not valid JSON: %s", doctor.PayloadJSON)
	}

	response, err := session.Request(&RequestOptions{Channel: protocol.ChannelSystem, Action: "ping"})
	if err != nil {
		t.Fatalf("raw ping request: %v", err)
	}
	if !response.OK || response.RequestID == "" || response.Channel != protocol.ChannelSystem || response.Action != "ping" {
		t.Fatalf("unexpected raw response: %+v", response)
	}
	if response.PayloadJSON == "" {
		t.Fatalf("raw response payload must not be empty")
	}

	response, err = session.Request(&RequestOptions{Channel: protocol.ChannelSystem, Action: "unsupported"})
	if err != nil {
		t.Fatalf("protocol failures must not be transport errors: %v", err)
	}
	if response.OK || response.ErrorCode != protocol.CodeUnsupportedAction || response.ErrorMessage == "" {
		t.Fatalf("unexpected protocol failure response: %+v", response)
	}

	if _, err := session.Request(nil); err == nil {
		t.Fatalf("nil request options must fail")
	}
	if _, err := session.Request(&RequestOptions{Channel: "", Action: "ping"}); err == nil {
		t.Fatalf("an empty channel must fail")
	}
	if _, err := session.Request(&RequestOptions{Channel: protocol.ChannelSystem, Action: "ping", PayloadJSON: "{invalid"}); err == nil {
		t.Fatalf("invalid payload JSON must fail before sending")
	}

	second, err := client.ConnectLocal(port, nil)
	if err != nil {
		t.Fatalf("second session: %v", err)
	}
	if second.Host() == nil {
		t.Fatalf("second session must be ready")
	}
	if _, err := second.Ping(); err != nil {
		t.Fatalf("second session ping: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("closing the second session: %v", err)
	}
	if !second.IsClosed() {
		t.Fatalf("second session must report closed")
	}
	if _, err := second.Ping(); err == nil {
		t.Fatalf("requests after Close must fail")
	}

	if err := session.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !session.IsClosed() {
		t.Fatalf("session must report closed after Close")
	}
	if err := session.Close(); err != nil {
		t.Fatalf("second Close should be a no-op: %v", err)
	}
	if _, err := session.Ping(); err == nil {
		t.Fatalf("requests after Close must fail")
	}
	handler.expectNoClose(t, 150*time.Millisecond)
}

// TestConnectValidation verifies authentication failures and input validation
// that happen before or during the handshake.
func TestConnectValidation(t *testing.T) {
	ts := newClientTestServer(t, nil)
	port := portFromURL(t, ts.URL)

	_, err := NewClient("fxe_wrong").ConnectLocal(port, newClientTestHandler())
	requireProtocolError(t, err, protocol.CodeUnauthorized)

	_, err = NewClient("").ConnectLocal(port, nil)
	requireProtocolError(t, err, protocol.CodeUnauthorized)

	_, err = NewClient("").DiscoverServers(0, 100)
	requireProtocolError(t, err, protocol.CodeUnauthorized)
}

// TestFilesystemMethods exercises the typed filesystem API end to end.
func TestFilesystemMethods(t *testing.T) {
	ts := newClientTestServer(t, nil)
	session := connectLocalForTest(t, NewClient(clientTestToken), portFromURL(t, ts.URL), newClientTestHandler())
	workspace := t.TempDir()

	list, err := session.ListFiles(workspace, "", false)
	if err != nil {
		t.Fatalf("ListFiles: %v", err)
	}
	if list.Count() != 0 || list.At(0) != nil || list.WorkspaceRoot == "" || list.Path == "" {
		t.Fatalf("unexpected empty listing: count=%d root=%q path=%q", list.Count(), list.WorkspaceRoot, list.Path)
	}

	if err := session.Mkdir(workspace, "nested/deep"); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	list, err = session.ListFiles(workspace, "", false)
	if err != nil {
		t.Fatalf("ListFiles after Mkdir: %v", err)
	}
	if list.Count() != 1 {
		t.Fatalf("expected one entry, got %d", list.Count())
	}
	entry := list.At(0)
	if entry.Name != "nested" || !entry.IsDir || entry.RelativePath != "nested" || entry.Path != filepath.Join(list.Path, "nested") {
		t.Fatalf("unexpected directory entry: %+v", entry)
	}
	if entry.ModTime == "" || entry.Mode == "" {
		t.Fatalf("entry metadata is incomplete: %+v", entry)
	}

	write, err := session.WriteTextFile(workspace, "nested/hello.txt", "hello world")
	if err != nil {
		t.Fatalf("WriteTextFile: %v", err)
	}
	if write.Size != 11 || write.Encoding != "utf8" || !strings.HasSuffix(write.Path, filepath.Join("nested", "hello.txt")) {
		t.Fatalf("unexpected text write result: %+v", write)
	}
	read, err := session.ReadFile(workspace, "nested/hello.txt", "")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(read.Content) != "hello world" || read.Encoding != "utf8" || read.Size != 11 {
		t.Fatalf("unexpected text read result: %+v", read)
	}
	if read.ModTime == "" || read.Mode == "" {
		t.Fatalf("read metadata is incomplete: %+v", read)
	}

	binaryContent := []byte{0x00, 0xff, 0x01, 0x02}
	if _, err := session.WriteFile(workspace, "nested/data.bin", binaryContent); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	readBinary, err := session.ReadFile(workspace, "nested/data.bin", "base64")
	if err != nil {
		t.Fatalf("ReadFile base64: %v", err)
	}
	if readBinary.Encoding != "base64" || !bytes.Equal(readBinary.Content, binaryContent) {
		t.Fatalf("binary content did not round trip: %+v", readBinary)
	}
	_, err = session.ReadFile(workspace, "nested/data.bin", "")
	requireProtocolError(t, err, protocol.CodeInvalidEncoding)

	list, err = session.ListFiles(workspace, "nested", false)
	if err != nil {
		t.Fatalf("ListFiles nested: %v", err)
	}
	names := make(map[string]bool)
	for index := 0; index < list.Count(); index++ {
		item := list.At(index)
		if item == nil {
			t.Fatalf("At(%d) returned nil", index)
		}
		names[item.Name] = true
		if item.ModTime == "" || item.Mode == "" || item.Size < 0 {
			t.Fatalf("incomplete nested entry: %+v", item)
		}
	}
	if list.Count() != 3 {
		t.Fatalf("expected three nested entries, got %d: %+v", list.Count(), names)
	}
	if !names["hello.txt"] || !names["data.bin"] || !names["deep"] {
		t.Fatalf("nested listing is missing files: %+v", names)
	}
	if list.At(-1) != nil || list.At(list.Count()) != nil {
		t.Fatalf("out-of-range ListFiles access must return nil")
	}

	if err := session.Rename(workspace, "nested/hello.txt", "nested/renamed.txt", false); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	_, err = session.ReadFile(workspace, "nested/hello.txt", "")
	requireProtocolError(t, err, protocol.CodeNotFound)
	renamed, err := session.ReadFile(workspace, "nested/renamed.txt", "")
	if err != nil || string(renamed.Content) != "hello world" {
		t.Fatalf("renamed file content: %+v err=%v", renamed, err)
	}

	_, err = session.ReadFile(workspace, "../outside.txt", "")
	requireProtocolError(t, err, protocol.CodeOutsideWorkspace)
	_, err = session.WriteTextFile(workspace, "../escape.txt", "nope")
	requireProtocolError(t, err, protocol.CodeOutsideWorkspace)

	if err := session.Delete(workspace, "nested/renamed.txt", false); err != nil {
		t.Fatalf("Delete file: %v", err)
	}
	_, err = session.ReadFile(workspace, "nested/renamed.txt", "")
	requireProtocolError(t, err, protocol.CodeNotFound)
	requireProtocolError(t, session.Delete(workspace, "nested", false), protocol.CodeIsDirectory)
	if err := session.Delete(workspace, "nested", true); err != nil {
		t.Fatalf("Delete directory: %v", err)
	}
	list, err = session.ListFiles(workspace, ".", false)
	if err != nil || list.Count() != 0 {
		t.Fatalf("workspace should be empty after cleanup: count=%d err=%v", list.Count(), err)
	}
}

// TestWatchAndUnwatch verifies watch lifecycle, change decoding and stable
// protocol errors.
func TestWatchAndUnwatch(t *testing.T) {
	ts := newClientTestServer(t, nil)
	handler := newClientTestHandler()
	session := connectLocalForTest(t, NewClient(clientTestToken), portFromURL(t, ts.URL), handler)
	workspace := t.TempDir()
	if _, err := session.WriteTextFile(workspace, "seed.txt", "seed"); err != nil {
		t.Fatalf("WriteTextFile: %v", err)
	}

	watch, err := session.Watch(workspace, ".", "watch-1")
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	if watch.WatchID != "watch-1" || watch.WorkspaceRoot == "" || watch.Path == "" {
		t.Fatalf("unexpected watch result: %+v", watch)
	}
	_, err = session.Watch(workspace, ".", "watch-1")
	requireProtocolError(t, err, protocol.CodeWatchExists)

	if _, err := session.WriteTextFile(workspace, "watched.txt", "changed"); err != nil {
		t.Fatalf("WriteTextFile watched: %v", err)
	}

	var changed *Event
	for changed == nil {
		event := handler.waitEvent(t, func(event *Event) bool {
			return event.Channel == protocol.ChannelFS
		})
		if event.Action != protocol.ActionChanged {
			t.Fatalf("unexpected filesystem event: channel=%s action=%s payload=%s", event.Channel, event.Action, event.PayloadJSON)
		}
		if event.WatchID != "watch-1" {
			continue
		}
		for index := 0; index < event.ChangeCount(); index++ {
			change := event.ChangeAt(index)
			if change == nil {
				t.Fatalf("ChangeAt(%d) returned nil", index)
			}
			if change.RelativePath == "watched.txt" {
				if change.Op == "" || change.Path == "" {
					t.Fatalf("incomplete filesystem change: %+v", change)
				}
				changed = event
				break
			}
		}
	}
	if !changed.OK || changed.WorkspaceRoot == "" || changed.Path == "" || changed.Time == "" {
		t.Fatalf("unexpected changed event metadata: %+v", changed)
	}
	if _, err := time.Parse(time.RFC3339Nano, changed.Time); err != nil {
		t.Fatalf("watch event time is not RFC 3339: %q (%v)", changed.Time, err)
	}
	if changed.ChangeAt(-1) != nil || changed.ChangeAt(changed.ChangeCount()) != nil {
		t.Fatalf("out-of-range ChangeAt must return nil")
	}

	if err := session.Unwatch("watch-1"); err != nil {
		t.Fatalf("Unwatch: %v", err)
	}
	requireProtocolError(t, session.Unwatch("watch-1"), protocol.CodeWatchNotFound)
}

// TestTaskAndTerminalStreaming verifies Base64 output decoding, exit codes,
// environment overrides and Session calls from inside a callback.
func TestTaskAndTerminalStreaming(t *testing.T) {
	ts := newClientTestServer(t, nil)
	handler := newClientTestHandler()
	pingResults := make(chan error, 1)
	var pingOnce atomic.Bool
	handler.onEvent = func(event *Event) {
		if event.Channel != protocol.ChannelTask || event.Action != protocol.ActionOutput {
			return
		}
		if !pingOnce.CompareAndSwap(false, true) {
			return
		}
		session := handler.session.Load()
		if session == nil {
			pingResults <- errors.New("the session was not published before the callback")
			return
		}
		_, err := session.Ping()
		pingResults <- err
	}
	session := connectLocalForTest(t, NewClient(clientTestToken), portFromURL(t, ts.URL), handler)
	handler.session.Store(session)
	workspace := t.TempDir()

	taskEnv := &Environment{}
	taskEnv.Set("FOXEDITOR_CLIENT_TASK", "task-env")
	taskInfo, err := session.RunTask(&TaskOptions{
		WorkspaceRoot: workspace,
		SessionID:     "task-1",
		Command:       `printf 'task-out:%s\n' "$FOXEDITOR_CLIENT_TASK"; printf 'task-err\n' >&2; exit 4`,
		Shell:         "/bin/sh",
		Env:           taskEnv,
	})
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if taskInfo.SessionID != "task-1" || taskInfo.Mode != "shell" || taskInfo.PID <= 0 || taskInfo.Cwd == "" || taskInfo.Command == "" {
		t.Fatalf("unexpected task info: %+v", taskInfo)
	}

	terminalEnv := &Environment{}
	terminalEnv.Set("FOXEDITOR_CLIENT_TERMINAL", "terminal-env")
	terminalArgs := &StringList{}
	terminalArgs.Add("-c")
	terminalArgs.Add(`printf 'terminal-out:%s' "$FOXEDITOR_CLIENT_TERMINAL"; exit 6`)
	terminalInfo, err := session.CreateTerminal(&TerminalOptions{
		WorkspaceRoot: workspace,
		SessionID:     "term-1",
		Shell:         "/bin/sh",
		Args:          terminalArgs,
		Env:           terminalEnv,
	})
	if err != nil {
		t.Fatalf("CreateTerminal: %v", err)
	}
	if terminalInfo.SessionID != "term-1" || terminalInfo.PID <= 0 || terminalInfo.Cwd == "" || terminalInfo.Cols <= 0 || terminalInfo.Rows <= 0 {
		t.Fatalf("unexpected terminal info: %+v", terminalInfo)
	}

	var stdout, stderr, terminalOutput strings.Builder
	taskExit, terminalExit := -1, -1
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	for taskExit < 0 || terminalExit < 0 {
		select {
		case event := <-handler.events:
			switch {
			case event.Channel == protocol.ChannelTask && event.SessionID == "task-1":
				switch event.Action {
				case protocol.ActionOutput:
					if !event.OK {
						t.Fatalf("task output event is not ok: %s", event.PayloadJSON)
					}
					if event.Stream == "stderr" {
						stderr.Write(event.Data)
					} else if event.Stream == "stdout" {
						stdout.Write(event.Data)
					} else {
						t.Fatalf("unexpected task output stream: %q", event.Stream)
					}
				case protocol.ActionExit:
					if !event.OK {
						t.Fatalf("task exit event is not ok: %s", event.PayloadJSON)
					}
					taskExit = event.ExitCode
				}
			case event.Channel == protocol.ChannelTerminal && event.SessionID == "term-1":
				switch event.Action {
				case protocol.ActionOutput:
					terminalOutput.Write(event.Data)
				case protocol.ActionExit:
					if !event.OK {
						t.Fatalf("terminal exit event is not ok: %s", event.PayloadJSON)
					}
					terminalExit = event.ExitCode
				}
			}
		case <-timeout.C:
			t.Fatalf("timed out waiting for task and terminal exits: task=%d terminal=%d", taskExit, terminalExit)
		}
	}
	if taskExit != 4 {
		t.Fatalf("task exit code should be 4, got %d", taskExit)
	}
	if terminalExit != 6 {
		t.Fatalf("terminal exit code should be 6, got %d", terminalExit)
	}
	if !strings.Contains(stdout.String(), "task-out:task-env") {
		t.Fatalf("task stdout is missing expected output: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "task-err") {
		t.Fatalf("task stderr is missing expected output: %q", stderr.String())
	}
	if !strings.Contains(terminalOutput.String(), "terminal-out:terminal-env") {
		t.Fatalf("terminal output is missing expected output: %q", terminalOutput.String())
	}

	select {
	case err := <-pingResults:
		if err != nil {
			t.Fatalf("Ping from inside the event callback failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for the callback Ping result")
	}
}

// TestTerminalAndTaskLifecycle covers listing, resizing, input, close and
// cancel.
func TestTerminalAndTaskLifecycle(t *testing.T) {
	ts := newClientTestServer(t, nil)
	handler := newClientTestHandler()
	session := connectLocalForTest(t, NewClient(clientTestToken), portFromURL(t, ts.URL), handler)
	workspace := t.TempDir()

	terminalArgs := &StringList{}
	terminalArgs.Add("30")
	terminalInfo, err := session.CreateTerminal(&TerminalOptions{
		WorkspaceRoot: workspace,
		SessionID:     "term-live",
		Shell:         "/bin/sleep",
		Args:          terminalArgs,
	})
	if err != nil {
		t.Fatalf("CreateTerminal: %v", err)
	}
	if terminalInfo.SessionID != "term-live" {
		t.Fatalf("unexpected terminal session: %+v", terminalInfo)
	}

	taskArgs := &StringList{}
	taskArgs.Add("30")
	taskInfo, err := session.RunTask(&TaskOptions{
		WorkspaceRoot: workspace,
		SessionID:     "task-live",
		Command:       "/bin/sleep",
		Args:          taskArgs,
	})
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if taskInfo.SessionID != "task-live" || taskInfo.Mode != "direct" {
		t.Fatalf("unexpected task info: %+v", taskInfo)
	}

	if err := session.ResizeTerminal("term-live", 120, 40); err != nil {
		t.Fatalf("ResizeTerminal: %v", err)
	}
	terminals, err := session.ListTerminals()
	if err != nil {
		t.Fatalf("ListTerminals: %v", err)
	}
	if terminals.Count() != 1 {
		t.Fatalf("expected one terminal, got %d", terminals.Count())
	}
	listedTerminal := terminals.At(0)
	if listedTerminal.SessionID != "term-live" || listedTerminal.Cols != 120 || listedTerminal.Rows != 40 || listedTerminal.PID <= 0 {
		t.Fatalf("unexpected terminal listing: %+v", listedTerminal)
	}
	if terminals.At(-1) != nil || terminals.At(terminals.Count()) != nil {
		t.Fatalf("out-of-range terminal access must return nil")
	}

	tasks, err := session.ListTasks()
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if tasks.Count() != 1 {
		t.Fatalf("expected one task, got %d", tasks.Count())
	}
	listedTask := tasks.At(0)
	if listedTask.SessionID != "task-live" || listedTask.Mode != "direct" || listedTask.PID <= 0 || listedTask.Cwd == "" {
		t.Fatalf("unexpected task listing: %+v", listedTask)
	}
	if tasks.At(-1) != nil || tasks.At(tasks.Count()) != nil {
		t.Fatalf("out-of-range task access must return nil")
	}

	if err := session.SendTerminalInput("term-live", []byte("a")); err != nil {
		t.Fatalf("SendTerminalInput: %v", err)
	}
	if err := session.SendTerminalText("term-live", "b"); err != nil {
		t.Fatalf("SendTerminalText: %v", err)
	}
	if err := session.CloseTerminal("term-live"); err != nil {
		t.Fatalf("CloseTerminal: %v", err)
	}
	if err := session.CancelTask("task-live"); err != nil {
		t.Fatalf("CancelTask: %v", err)
	}

	terminalExited, taskExited := false, false
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	for !terminalExited || !taskExited {
		select {
		case event := <-handler.events:
			if event.Action != protocol.ActionExit {
				continue
			}
			if event.Channel == protocol.ChannelTerminal && event.SessionID == "term-live" {
				terminalExited = true
			}
			if event.Channel == protocol.ChannelTask && event.SessionID == "task-live" {
				taskExited = true
			}
		case <-timeout.C:
			t.Fatalf("timed out waiting for exits: terminal=%v task=%v", terminalExited, taskExited)
		}
	}

	terminals, err = session.ListTerminals()
	if err != nil {
		t.Fatalf("ListTerminals after exit: %v", err)
	}
	if terminals.Count() != 0 {
		t.Fatalf("expected no terminals after close, got %d", terminals.Count())
	}
	tasks, err = session.ListTasks()
	if err != nil {
		t.Fatalf("ListTasks after exit: %v", err)
	}
	if tasks.Count() != 0 {
		t.Fatalf("expected no tasks after cancel, got %d", tasks.Count())
	}
}

// TestLSPMethods verifies language server start, raw message forwarding, list
// and stop using /bin/cat as a stand-in language server.
func TestLSPMethods(t *testing.T) {
	if _, err := os.Stat("/bin/cat"); err != nil {
		t.Skip("/bin/cat is required for the LSP round-trip test")
	}
	ts := newClientTestServer(t, func(cfg *config.Config) {
		cfg.LSP = map[string]config.LSPConfig{
			"go": {Command: "/bin/cat"},
		}
	})
	handler := newClientTestHandler()
	session := connectLocalForTest(t, NewClient(clientTestToken), portFromURL(t, ts.URL), handler)
	workspace := t.TempDir()

	started, err := session.StartLSP(workspace, "go", "lsp-1")
	if err != nil {
		t.Fatalf("StartLSP: %v", err)
	}
	if started.SessionID != "lsp-1" || started.Language != "go" || started.Command != "/bin/cat" || started.PID <= 0 {
		t.Fatalf("unexpected LSP start result: %+v", started)
	}
	if started.WorkspaceRoot == "" || started.Source == "" || started.Args == nil {
		t.Fatalf("incomplete LSP start result: %+v", started)
	}

	message := `{"jsonrpc":"2.0","id":99,"method":"probe","params":{"text":"Grüße"}}`
	if err := session.SendLSPMessage("lsp-1", message); err != nil {
		t.Fatalf("SendLSPMessage: %v", err)
	}
	if err := session.SendLSPMessage("lsp-1", "{invalid"); err == nil {
		t.Fatalf("invalid JSON must be rejected before sending")
	}

	event := handler.waitEvent(t, func(event *Event) bool {
		return event.Channel == protocol.ChannelLSP && event.Action == protocol.ActionMessage && event.SessionID == "lsp-1"
	})
	if event.PayloadJSON != message {
		t.Fatalf("raw LSP message was not forwarded byte-for-byte:\n got=%s\nwant=%s", event.PayloadJSON, message)
	}
	if event.Language != "go" {
		t.Fatalf("unexpected LSP event language: %q", event.Language)
	}
	if event.OK || event.ErrorCode != "" || event.Data != nil {
		t.Fatalf("raw LSP events must not be interpreted as agent payloads: %+v", event)
	}

	list, err := session.ListLSP()
	if err != nil {
		t.Fatalf("ListLSP: %v", err)
	}
	if list.Count() != 1 {
		t.Fatalf("expected one LSP session, got %d", list.Count())
	}
	info := list.At(0)
	if info.SessionID != "lsp-1" || info.Language != "go" || info.Command != "/bin/cat" || info.PID <= 0 {
		t.Fatalf("unexpected LSP session info: %+v", info)
	}
	if list.At(-1) != nil || list.At(list.Count()) != nil {
		t.Fatalf("out-of-range LSP access must return nil")
	}

	_, err = session.StartLSP(workspace, "not-a-language", "")
	requireProtocolError(t, err, protocol.CodeInvalidLanguage)

	if err := session.StopLSP("lsp-1"); err != nil {
		t.Fatalf("StopLSP: %v", err)
	}
	list, err = session.ListLSP()
	if err != nil {
		t.Fatalf("ListLSP after stop: %v", err)
	}
	if list.Count() != 0 {
		t.Fatalf("expected no LSP sessions after stop, got %d", list.Count())
	}
}

// TestInstallerListAndErrors verifies language metadata decoding and stable
// errors for unsupported languages without triggering network installs.
func TestInstallerListAndErrors(t *testing.T) {
	ts := newClientTestServer(t, nil)
	session := connectLocalForTest(t, NewClient(clientTestToken), portFromURL(t, ts.URL), newClientTestHandler())

	list, err := session.ListInstallerLanguages()
	if err != nil {
		t.Fatalf("ListInstallerLanguages: %v", err)
	}
	if list.Count() == 0 {
		t.Fatalf("the installer registry must not be empty")
	}
	foundGo := false
	for index := 0; index < list.Count(); index++ {
		language := list.At(index)
		if language == nil {
			t.Fatalf("At(%d) returned nil", index)
		}
		if language.Language == "" || language.Name == "" || language.Binary == "" || language.Summary == "" || language.Method == "" {
			t.Fatalf("incomplete language metadata: %+v", language)
		}
		if language.DefaultArgs == nil || language.Requirements == nil {
			t.Fatalf("string lists must be non-nil: %+v", language)
		}
		if language.Language == "go" {
			foundGo = true
			if language.Binary != "gopls" {
				t.Fatalf("unexpected Go language server binary: %q", language.Binary)
			}
		}
	}
	if !foundGo {
		t.Fatalf("the Go language should be registered")
	}
	if list.At(-1) != nil || list.At(list.Count()) != nil {
		t.Fatalf("out-of-range installer access must return nil")
	}

	_, err = session.InstallLanguage("not-a-language", "")
	requireProtocolError(t, err, protocol.CodeInvalidLanguage)
	_, err = session.UninstallLanguage("not-a-language")
	requireProtocolError(t, err, protocol.CodeInvalidLanguage)
}

// TestRequestTimeout verifies that request timeouts are surfaced without
// closing the session.
func TestRequestTimeout(t *testing.T) {
	ts := startStubWebSocketServer(t, func(conn *websocket.Conn) {
		if err := writeStubReady(conn); err != nil {
			return
		}
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	})
	handler := newClientTestHandler()
	client := NewClient(clientTestToken)
	client.SetConnectTimeoutMilliseconds(5000)
	session, err := client.ConnectEndpoint("127.0.0.1", portFromURL(t, ts.URL), "", handler)
	if err != nil {
		t.Fatalf("ConnectEndpoint: %v", err)
	}
	t.Cleanup(func() {
		_ = session.Close()
	})

	session.SetRequestTimeoutMilliseconds(50)
	started := time.Now()
	if _, err := session.Ping(); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected a timeout error, got %v", err)
	}
	elapsed := time.Since(started)
	if elapsed < 25*time.Millisecond || elapsed > 5*time.Second {
		t.Fatalf("unexpected timeout duration: %v", elapsed)
	}
	if session.IsClosed() {
		t.Fatalf("a request timeout must not close the session")
	}
}

// TestUnexpectedCloseDeliversQueuedEventsThenOnClosed verifies event ordering
// and the unexpected-close notification.
func TestUnexpectedCloseDeliversQueuedEventsThenOnClosed(t *testing.T) {
	ts := startStubWebSocketServer(t, func(conn *websocket.Conn) {
		if err := writeStubReady(conn); err != nil {
			return
		}
		_ = conn.WriteJSON(wireEnvelope{
			Channel:   protocol.ChannelTerminal,
			Action:    protocol.ActionOutput,
			SessionID: "term-1",
			Payload:   json.RawMessage(`{"ok":true,"data":"aGVsbG8=","encoding":"base64"}`),
		})
		_ = conn.WriteJSON(wireEnvelope{
			Channel:   protocol.ChannelFS,
			Action:    protocol.ActionChanged,
			SessionID: "watch-1",
			Payload: json.RawMessage(`{"ok":true,"watchId":"watch-1","path":"/tmp","time":"2026-01-01T00:00:00Z",` +
				`"changes":[{"path":"/tmp/a","relativePath":"a","op":"create|write"}]}`),
		})
		time.Sleep(25 * time.Millisecond)
		_ = conn.WriteControl(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseGoingAway, "stub shutdown"),
			time.Now().Add(time.Second),
		)
		time.Sleep(25 * time.Millisecond)
	})
	handler := newClientTestHandler()
	client := NewClient(clientTestToken)
	client.SetConnectTimeoutMilliseconds(5000)
	session, err := client.ConnectEndpoint("127.0.0.1", portFromURL(t, ts.URL), "", handler)
	if err != nil {
		t.Fatalf("ConnectEndpoint: %v", err)
	}
	t.Cleanup(func() {
		_ = session.Close()
	})

	output := handler.waitEvent(t, func(event *Event) bool {
		return event.Channel == protocol.ChannelTerminal
	})
	if output.Action != protocol.ActionOutput || output.SessionID != "term-1" || !output.OK {
		t.Fatalf("unexpected terminal event: %+v", output)
	}
	if string(output.Data) != "hello" {
		t.Fatalf("terminal event data was not Base64-decoded: %q", output.Data)
	}

	changed := handler.waitEvent(t, func(event *Event) bool {
		return event.Channel == protocol.ChannelFS
	})
	if changed.Action != protocol.ActionChanged || changed.WatchID != "watch-1" || changed.ChangeCount() != 1 {
		t.Fatalf("unexpected filesystem event: %+v", changed)
	}
	change := changed.ChangeAt(0)
	if change.Path != "/tmp/a" || change.RelativePath != "a" || change.Op != "create|write" {
		t.Fatalf("unexpected filesystem change: %+v", change)
	}
	if changed.ChangeAt(1) != nil {
		t.Fatalf("out-of-range ChangeAt must return nil")
	}

	reason := handler.waitClosed(t)
	if reason == "" || !strings.Contains(reason, "connection closed") {
		t.Fatalf("unexpected close reason: %q", reason)
	}
	if !session.IsClosed() {
		t.Fatalf("session must report closed after an unexpected disconnect")
	}
	if _, err := session.Ping(); err == nil {
		t.Fatalf("requests after an unexpected disconnect must fail")
	}
	if err := session.Close(); err != nil {
		t.Fatalf("Close after an unexpected disconnect: %v", err)
	}
	select {
	case duplicate := <-handler.closed:
		t.Fatalf("OnClosed must only be delivered once, got %q", duplicate)
	default:
	}
}

// TestCloseFromEventHandler verifies that an EventHandler callback can close
// the session synchronously without deadlocking and without an OnClosed
// notification.
func TestCloseFromEventHandler(t *testing.T) {
	sendEvent := make(chan struct{}, 1)
	ts := startStubWebSocketServer(t, func(conn *websocket.Conn) {
		if err := writeStubReady(conn); err != nil {
			return
		}
		select {
		case <-sendEvent:
		case <-time.After(5 * time.Second):
			return
		}
		_ = conn.WriteJSON(wireEnvelope{
			Channel:   protocol.ChannelTerminal,
			Action:    protocol.ActionOutput,
			SessionID: "term-1",
			Payload:   json.RawMessage(`{"ok":true,"data":"eA==","encoding":"base64"}`),
		})
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	})

	handler := newClientTestHandler()
	closeResults := make(chan error, 1)
	handler.onEvent = func(event *Event) {
		if event.Channel != protocol.ChannelTerminal || event.Action != protocol.ActionOutput {
			return
		}
		session := handler.session.Load()
		if session == nil {
			closeResults <- errors.New("the session was not published before the callback")
			return
		}
		closeResults <- session.Close()
	}

	client := NewClient(clientTestToken)
	client.SetConnectTimeoutMilliseconds(5000)
	session, err := client.ConnectEndpoint("127.0.0.1", portFromURL(t, ts.URL), "", handler)
	if err != nil {
		t.Fatalf("ConnectEndpoint: %v", err)
	}
	t.Cleanup(func() {
		_ = session.Close()
	})
	handler.session.Store(session)
	sendEvent <- struct{}{}

	select {
	case err := <-closeResults:
		if err != nil {
			t.Fatalf("Close from the event callback: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for Close from the event callback")
	}
	if !session.IsClosed() {
		t.Fatalf("session must be closed after Close from the callback")
	}
	handler.expectNoClose(t, 200*time.Millisecond)
}
