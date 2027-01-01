package agent

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tinylib/msgp/msgp"

	"github.com/foxterm/foxeditor-agent/internal/config"
	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/server"
	"github.com/foxterm/foxeditor-agent/internal/tlsidentity"
	"github.com/foxterm/foxeditor-agent/internal/transport"
)

const clientTestToken = "fxe_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// clientTestConfig returns a complete loopback-only test configuration.
func clientTestConfig() *config.Config {
	return &config.Config{
		Host:           "127.0.0.1",
		Port:           58920,
		Token:          clientTestToken,
		EnableLSP:      true,
		EnableTerminal: true,
	}
}

// testServer exposes a QUIC test server using the same URL field convention
// as the old HTTP test helper, so existing port extraction keeps working.
type testServer struct {
	URL   string
	Close func()
}

// newClientTestServer starts an agent QUIC server on a loopback port.
func newClientTestServer(t *testing.T, configure func(*config.Config)) *testServer {
	t.Helper()
	cfg := clientTestConfig()
	if configure != nil {
		configure(cfg)
	}
	cfg.Port = freeUDPPort(t)
	service, err := server.New(cfg, server.Options{Version: "test", LSPRoot: t.TempDir(), TLSDir: t.TempDir()})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := service.Start(ctx); err != nil {
		cancel()
		t.Fatalf("server.Start: %v", err)
	}
	ts := &testServer{
		URL: "http://" + service.LocalAddr().String(),
		Close: func() {
			cancel()
			service.Stop()
		},
	}
	t.Cleanup(ts.Close)
	return ts
}

// portFromURL extracts the TCP port from an http test server URL.
func portFromURL(t testing.TB, raw string) int {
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

// freeUDPPort reserves and releases a loopback UDP port for tests.
func freeUDPPort(t testing.TB) int {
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
	if !features.System || !features.LSP || !features.Terminal {
		t.Fatalf("all feature channels should be enabled: %+v", features)
	}
}

// startStubQUICServer starts a real authenticated QUIC endpoint for
// controlled protocol tests. The supplied function owns the connection and is
// called after the token handshake completes.
func startStubQUICServer(t *testing.T, serve func(*transport.Conn)) *testServer {
	t.Helper()
	identity, err := tlsidentity.LoadOrCreate(t.TempDir())
	if err != nil {
		t.Fatalf("create stub TLS identity: %v", err)
	}
	listener, err := transport.Listen("127.0.0.1:0", transport.ServerOptions{
		Token:     clientTestToken,
		TLSConfig: identity.TLSConfig(),
	})
	if err != nil {
		t.Fatalf("start stub QUIC listener: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		conn, err := listener.Accept(ctx)
		if err != nil {
			return
		}
		defer conn.Close()
		serve(conn)
	}()
	ts := &testServer{
		URL: "http://" + listener.Addr().String(),
		Close: func() {
			cancel()
			_ = listener.Close()
		},
	}
	t.Cleanup(ts.Close)
	return ts
}

// writeStubReady sends the initial system/ready event expected by Connect.
func writeStubReady(conn *transport.Conn) error {
	info := protocol.HostInfo{
		OK:              true,
		Authenticated:   true,
		AgentVersion:    "stub",
		ProtocolVersion: protocol.ProtocolVersion,
		Hostname:        "stub-host",
		OS:              runtime.GOOS,
		Arch:            runtime.GOARCH,
		PID:             1,
		StartedAt:       time.Now().UTC(),
		UptimeSeconds:   0,
		Features: map[string]bool{
			protocol.ChannelSystem:   true,
			protocol.ChannelLSP:      true,
			protocol.ChannelTerminal: true,
		},
	}
	payload, err := info.MarshalMsg(nil)
	if err != nil {
		return err
	}
	env := protocol.NewRawEnvelope(protocol.ChannelSystem, protocol.ActionReady, "", payload)
	env.PayloadFormat = protocol.PayloadFormatMsgp
	message := protocol.EventMessage(env)
	return conn.Control().WriteMessage(&message)
}

// writeStubEvent writes a typed msgp server-initiated event on the control
// stream. Tests use this only for controlled protocol behavior.
func writeStubEvent(conn *transport.Conn, channel, action, sessionID string, payload msgp.Marshaler) error {
	raw, err := payload.MarshalMsg(nil)
	if err != nil {
		return err
	}
	env := protocol.NewRawEnvelope(channel, action, sessionID, raw)
	env.PayloadFormat = protocol.PayloadFormatMsgp
	message := protocol.EventMessage(env)
	return conn.Control().WriteMessage(&message)
}

// TestConnectLocalAndSystemChannel exercises loopback connection, host
// metadata, the system channel and typed requests.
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
	if doctor.AgentVersion != "test" || doctor.Hostname == "" ||
		doctor.OS != runtime.GOOS || doctor.Arch != runtime.GOARCH {
		t.Fatalf("unexpected doctor report: %+v", doctor)
	}
	if _, err := time.Parse(time.RFC3339Nano, doctor.GeneratedAt); err != nil {
		t.Fatalf("doctor GeneratedAt is not RFC 3339: %q (%v)", doctor.GeneratedAt, err)
	}
	for i := 0; i < doctor.ToolCount(); i++ {
		if tool := doctor.ToolAt(i); tool == nil || tool.Name == "" {
			t.Fatalf("doctor tool %d is incomplete: %+v", i, tool)
		}
	}

	response, err := session.sendRequest(&requestOptions{
		Channel: protocol.ChannelSystem,
		Action:  "ping",
		payload: &protocol.SystemRequest{},
	})
	if err != nil {
		t.Fatalf("typed ping request: %v", err)
	}
	if !response.OK || response.ID == "" || response.Channel != protocol.ChannelSystem || response.Action != "ping" {
		t.Fatalf("unexpected response envelope: %+v", response)
	}
	if response.PayloadFormat != protocol.PayloadFormatMsgp {
		t.Fatalf("response payload format = %d, want msgp", response.PayloadFormat)
	}

	response, err = session.sendRequest(&requestOptions{
		Channel: protocol.ChannelSystem,
		Action:  "unsupported",
		payload: &protocol.SystemRequest{},
	})
	if err != nil {
		t.Fatalf("protocol failures must not be transport errors: %v", err)
	}
	if response.OK || response.ErrorCode != protocol.CodeUnsupportedAction || response.ErrorMessage == "" {
		t.Fatalf("unexpected protocol failure response: %+v", response)
	}
	var errorPayload protocol.ErrorResponse
	if _, err := errorPayload.UnmarshalMsg(response.Payload); err != nil {
		t.Fatalf("decode typed error payload: %v", err)
	}
	if errorPayload.Code != protocol.CodeUnsupportedAction || errorPayload.Message == "" {
		t.Fatalf("unexpected typed error payload: %+v", errorPayload)
	}

	response, err = session.sendRequest(&requestOptions{
		Channel: "unknown",
		Action:  "ping",
		payload: &protocol.SystemRequest{},
	})
	if err != nil {
		t.Fatalf("unknown channel transport error: %v", err)
	}
	if response.OK || response.ErrorCode != protocol.CodeUnsupportedChannel {
		t.Fatalf("unexpected unknown-channel response: %+v", response)
	}

	if _, err := session.sendRequest(nil); err == nil {
		t.Fatalf("nil request options must fail")
	}
	if _, err := session.sendRequest(&requestOptions{Channel: "", Action: "ping", payload: &protocol.SystemRequest{}}); err == nil {
		t.Fatalf("an empty channel must fail")
	}
	if _, err := session.sendRequest(&requestOptions{Channel: protocol.ChannelSystem, Action: "ping"}); err == nil {
		t.Fatalf("a missing typed payload must fail")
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
}

// TestTerminalLifecycle covers listing, resizing, input and close.
func TestTerminalLifecycle(t *testing.T) {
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

	if err := session.SendTerminalInput("term-live", []byte("a")); err != nil {
		t.Fatalf("SendTerminalInput: %v", err)
	}
	if err := session.SendTerminalText("term-live", "b"); err != nil {
		t.Fatalf("SendTerminalText: %v", err)
	}
	if err := session.CloseTerminal("term-live"); err != nil {
		t.Fatalf("CloseTerminal: %v", err)
	}

	terminalExited := false
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	for !terminalExited {
		select {
		case event := <-handler.events:
			if event.Action == protocol.ActionExit && event.Channel == protocol.ChannelTerminal && event.SessionID == "term-live" {
				terminalExited = true
			}
		case <-timeout.C:
			t.Fatal("timed out waiting for terminal exit")
		}
	}

	terminals, err = session.ListTerminals()
	if err != nil {
		t.Fatalf("ListTerminals after exit: %v", err)
	}
	if terminals.Count() != 0 {
		t.Fatalf("expected no terminals after close, got %d", terminals.Count())
	}
}

// TestTerminalStreamingAndCallback verifies terminal output decoding, exit
// codes, environment overrides and Session calls from inside a callback.
func TestTerminalStreamingAndCallback(t *testing.T) {
	ts := newClientTestServer(t, nil)
	handler := newClientTestHandler()
	pingResults := make(chan error, 1)
	var pingOnce atomic.Bool
	handler.onEvent = func(event *Event) {
		if event.Channel != protocol.ChannelTerminal || event.Action != protocol.ActionOutput {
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

	var terminalOutput strings.Builder
	terminalExit := -1
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	for terminalExit < 0 {
		select {
		case event := <-handler.events:
			if event.Channel != protocol.ChannelTerminal || event.SessionID != "term-1" {
				continue
			}
			switch event.Action {
			case protocol.ActionOutput:
				terminalOutput.Write(event.Data)
			case protocol.ActionExit:
				if !event.OK {
					t.Fatalf("terminal exit event is not ok: %s", event.PayloadJSON)
				}
				terminalExit = event.ExitCode
			}
		case <-timeout.C:
			t.Fatalf("timed out waiting for terminal exit: %d", terminalExit)
		}
	}
	if terminalExit != 6 {
		t.Fatalf("terminal exit code should be 6, got %d", terminalExit)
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
	foundBash := false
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
		if language.Aliases == nil {
			t.Fatalf("aliases must be non-nil: %+v", language)
		}
		if language.Language == "go" {
			foundGo = true
			if language.Binary != "gopls" {
				t.Fatalf("unexpected Go language server binary: %q", language.Binary)
			}
			foundAlias := false
			for aliasIndex := 0; aliasIndex < language.Aliases.Count(); aliasIndex++ {
				if language.Aliases.At(aliasIndex) == "golang" {
					foundAlias = true
				}
			}
			if !foundAlias {
				t.Fatalf("Go language must expose the golang alias: %+v", language.Aliases)
			}
		}
		if language.Language == "bash" {
			foundBash = true
			if language.Method != "npm" {
				t.Fatalf("bash should use the npm installation method: %q", language.Method)
			}
			foundAlias := false
			for aliasIndex := 0; aliasIndex < language.Aliases.Count(); aliasIndex++ {
				if language.Aliases.At(aliasIndex) == "sh" {
					foundAlias = true
				}
			}
			if !foundAlias {
				t.Fatalf("bash must expose the sh alias: %+v", language.Aliases)
			}
		}
	}
	if !foundGo {
		t.Fatalf("the Go language should be registered")
	}
	if !foundBash {
		t.Fatalf("the Bash language should be registered")
	}
	if list.At(-1) != nil || list.At(list.Count()) != nil {
		t.Fatalf("out-of-range installer access must return nil")
	}

	_, err = session.InstallLanguage("not-a-language", "")
	requireProtocolError(t, err, protocol.CodeInvalidLanguage)
	_, err = session.UninstallLanguage("not-a-language")
	requireProtocolError(t, err, protocol.CodeInvalidLanguage)
}

// TestRuntimeInfoReportsProcessLoad verifies the system/runtime snapshot used
// by clients to display the Agent's memory and session load.
func TestRuntimeInfoReportsProcessLoad(t *testing.T) {
	ts := newClientTestServer(t, nil)
	session := connectLocalForTest(t, NewClient(clientTestToken), portFromURL(t, ts.URL), newClientTestHandler())

	info, err := session.Runtime()
	if err != nil {
		t.Fatalf("Runtime: %v", err)
	}
	if info == nil {
		t.Fatalf("Runtime returned nil info")
	}
	if info.PID <= 0 || info.Processors <= 0 || info.MaxProcs <= 0 || info.Goroutines <= 0 {
		t.Fatalf("incomplete process metadata: %+v", info)
	}
	if info.SysBytes <= 0 || info.HeapSysBytes <= 0 {
		t.Fatalf("memory statistics must be populated: %+v", info)
	}
	if info.PeakRSSBytes <= 0 {
		t.Fatalf("peak RSS must be populated on supported platforms: %+v", info)
	}
	if info.Timestamp == "" || info.StartedAt == "" || info.GoVersion == "" {
		t.Fatalf("runtime metadata must include timestamps and Go version: %+v", info)
	}
	if info.ActiveConnections < 1 {
		t.Fatalf("runtime snapshot should count the active connection: %+v", info)
	}
}

// TestRequestTimeout verifies that request timeouts are surfaced without
// closing the session.
func TestRequestTimeout(t *testing.T) {
	ts := startStubQUICServer(t, func(conn *transport.Conn) {
		if err := writeStubReady(conn); err != nil {
			return
		}
		<-conn.Context().Done()
	})
	handler := newClientTestHandler()
	client := NewClient(clientTestToken)
	client.SetConnectTimeoutMilliseconds(5000)
	session, err := client.ConnectLocal(portFromURL(t, ts.URL), handler)
	if err != nil {
		t.Fatalf("ConnectLocal: %v", err)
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
	ts := startStubQUICServer(t, func(conn *transport.Conn) {
		if err := writeStubReady(conn); err != nil {
			return
		}
		_ = writeStubEvent(conn, protocol.ChannelTerminal, protocol.ActionOutput, "term-1",
			&protocol.TerminalOutputEvent{OK: true, Data: []byte("hello"), Encoding: "binary"})
		_ = writeStubEvent(conn, protocol.ChannelLSP, protocol.ActionStderr, "lsp-1",
			&protocol.LSPStderrEvent{OK: true, Text: "build failed"})
		time.Sleep(25 * time.Millisecond)
		_ = conn.CloseWithError(0, "stub shutdown")
		time.Sleep(25 * time.Millisecond)
	})
	handler := newClientTestHandler()
	client := NewClient(clientTestToken)
	client.SetConnectTimeoutMilliseconds(5000)
	session, err := client.ConnectLocal(portFromURL(t, ts.URL), handler)
	if err != nil {
		t.Fatalf("ConnectLocal: %v", err)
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

	stderr := handler.waitEvent(t, func(event *Event) bool {
		return event.Channel == protocol.ChannelLSP
	})
	if stderr.Action != protocol.ActionStderr || stderr.SessionID != "lsp-1" || stderr.Text != "build failed" {
		t.Fatalf("unexpected LSP stderr event: %+v", stderr)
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
	ts := startStubQUICServer(t, func(conn *transport.Conn) {
		if err := writeStubReady(conn); err != nil {
			return
		}
		select {
		case <-sendEvent:
		case <-time.After(5 * time.Second):
			return
		}
		_ = writeStubEvent(conn, protocol.ChannelTerminal, protocol.ActionOutput, "term-1",
			&protocol.TerminalOutputEvent{OK: true, Data: []byte("x"), Encoding: "binary"})
		<-conn.Context().Done()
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
	session, err := client.ConnectLocal(portFromURL(t, ts.URL), handler)
	if err != nil {
		t.Fatalf("ConnectLocal: %v", err)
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
