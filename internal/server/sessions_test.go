package server

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tinylib/msgp/msgp"

	"github.com/foxterm/foxeditor-agent/agent"
	"github.com/foxterm/foxeditor-agent/internal/config"
	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/transport"
)

// TestSessionLSPHelperProcess is a fake language server used by the session
// lifecycle tests. It stays alive until Stop closes its stdin or signals it.
func TestSessionLSPHelperProcess(t *testing.T) {
	if os.Getenv("FOX_SERVER_LSP_HELPER") != "1" {
		return
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

func sessionLSPConfig() map[string]config.LSPConfig {
	return map[string]config.LSPConfig{
		"go": {
			Command: os.Args[0],
			Args:    []string{"-test.run=TestSessionLSPHelperProcess"},
			Env:     map[string]string{"FOX_SERVER_LSP_HELPER": "1"},
		},
	}
}

// rawSessionConn is a minimal protocol client that exposes individual streams.
// The public SDK intentionally keeps a session stream open until its Session is
// closed, so these tests need the raw transport to close only the owning stream
// while the connection stays alive.
func rawSessionDial(t *testing.T, port int) *transport.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := transport.Dial(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), transport.ClientOptions{
		Token:       serverTestToken,
		TLSConfig:   transport.InsecureTokenOnlyTLSConfig(),
		QUICConfig:  transport.DefaultQUICConfig(),
		AuthTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial raw session client: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func rawSessionOpenStream(t *testing.T, conn *transport.Conn) *transport.Stream {
	t.Helper()
	stream, err := conn.OpenStreamSync(context.Background())
	if err != nil {
		t.Fatalf("open raw stream: %v", err)
	}
	return stream
}

func rawSessionRequest(t *testing.T, stream *transport.Stream, env protocol.Envelope, payload msgp.Marshaler) *protocol.Message {
	t.Helper()
	raw, err := payload.MarshalMsg(nil)
	if err != nil {
		t.Fatalf("encode %s/%s payload: %v", env.Channel, env.Action, err)
	}
	env.Payload = raw
	env.PayloadFormat = protocol.PayloadFormatMsgp
	if env.ID == "" {
		env.ID = protocol.NewID()
	}
	request := protocol.RequestMessage(env)
	if err := stream.WriteMessage(&request); err != nil {
		t.Fatalf("write %s/%s request: %v", env.Channel, env.Action, err)
	}
	_ = stream.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		message, err := stream.ReadMessage()
		if err != nil {
			t.Fatalf("read %s/%s response: %v", env.Channel, env.Action, err)
		}
		if message.Type == protocol.MessageTypeResponse && message.ID == env.ID {
			_ = stream.SetReadDeadline(time.Time{})
			return message
		}
	}
}

func rawSessionStartLSP(t *testing.T, conn *transport.Conn, sessionID, workspace string) (*transport.Stream, int) {
	t.Helper()
	stream := rawSessionOpenStream(t, conn)
	response := rawSessionRequest(t, stream, protocol.Envelope{
		Channel:       protocol.ChannelLSP,
		Action:        "start",
		SessionID:     sessionID,
		Language:      "go",
		WorkspaceRoot: workspace,
	}, &protocol.LSPRequest{Language: "go", WorkspaceRoot: workspace})
	if !response.OK {
		t.Fatalf("lsp start failed: %s: %s", response.ErrorCode, response.ErrorMessage)
	}
	var result protocol.LSPStartResult
	if _, err := result.UnmarshalMsg(response.Payload); err != nil {
		t.Fatalf("decode lsp start result: %v", err)
	}
	if result.SessionID != sessionID || result.PID <= 0 {
		t.Fatalf("unexpected lsp start result: %+v", result)
	}
	return stream, result.PID
}

func rawSessionStopLSP(t *testing.T, stream *transport.Stream, sessionID string) *protocol.Message {
	t.Helper()
	return rawSessionRequest(t, stream, protocol.Envelope{
		Channel:   protocol.ChannelLSP,
		Action:    "stop",
		SessionID: sessionID,
	}, &protocol.LSPRequest{})
}

func sessionBinding(service *Server, id string) (*connection, *transport.Stream) {
	state := service.lookupSession(id)
	if state == nil {
		return nil, nil
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.conn, state.stream
}

func waitSessionDetached(t *testing.T, service *Server, id string) {
	t.Helper()
	waitForSessionCondition(t, 5*time.Second, "session "+id+" to detach", func() bool {
		conn, stream := sessionBinding(service, id)
		return conn == nil && stream == nil
	})
}

func waitForSessionCondition(t *testing.T, timeout time.Duration, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if condition() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func poolHasSession(service *Server, id string) bool {
	for _, session := range service.pool.List().Sessions {
		if session.SessionID == id {
			return true
		}
	}
	return false
}

func processRunning(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func waitLSPProcessReaped(t *testing.T, service *Server, id string, pid int) {
	t.Helper()
	waitForSessionCondition(t, 5*time.Second, "LSP session "+id+" to be reaped", func() bool {
		return !poolHasSession(service, id) && !processRunning(pid)
	})
}

// TestOwnerStreamCloseDetachesAndNewConnectionCanStop verifies that closing the
// stream that owns an LSP session, while its QUIC connection stays alive,
// releases the binding, lets a new connection stop the orphan, and lets the
// session identifier be reused.
func TestOwnerStreamCloseDetachesAndNewConnectionCanStop(t *testing.T) {
	service, port := startServerForTest(t, func(cfg *config.Config) {
		cfg.LSP = sessionLSPConfig()
		cfg.SessionResumeSeconds = 60
	})
	workspace := t.TempDir()
	const sessionID = "lsp-owner-stream-close"

	connA := rawSessionDial(t, port)
	ownerStream, pid := rawSessionStartLSP(t, connA, sessionID, workspace)
	if !poolHasSession(service, sessionID) || !processRunning(pid) {
		t.Fatalf("LSP session was not started: pool=%v pid=%d", poolHasSession(service, sessionID), pid)
	}

	// Close only the owning session stream; the QUIC connection remains open.
	if err := ownerStream.Close(); err != nil {
		t.Fatalf("close owning stream: %v", err)
	}
	waitSessionDetached(t, service, sessionID)

	// The connection is still usable through another stream, proving the
	// detachment came from the stream close, not connection teardown.
	listResponse := rawSessionRequest(t, rawSessionOpenStream(t, connA), protocol.Envelope{
		Channel: protocol.ChannelLSP,
		Action:  "list",
	}, &protocol.LSPRequest{})
	if !listResponse.OK {
		t.Fatalf("lsp list on the still-open connection failed: %s: %s", listResponse.ErrorCode, listResponse.ErrorMessage)
	}
	if !processRunning(pid) {
		t.Fatal("LSP process must survive for the resume window after its stream closes")
	}

	// A brand-new connection can stop the now-detached session. Before the
	// fix this failed with invalid_request: session ... belongs to another stream.
	sessionB, err := agent.NewClient(serverTestToken).ConnectLocal(port, nil)
	if err != nil {
		t.Fatalf("connect second client: %v", err)
	}
	defer sessionB.Close()
	if err := sessionB.StopLSP(sessionID); err != nil {
		t.Fatalf("StopLSP from a new connection after the owner stream closed: %v", err)
	}
	waitLSPProcessReaped(t, service, sessionID, pid)

	// The same identifier can be reopened from the new connection.
	reopened, err := sessionB.StartLSP(workspace, "go", sessionID)
	if err != nil {
		t.Fatalf("reopen LSP session from new connection: %v", err)
	}
	if reopened.PID <= 0 || !poolHasSession(service, sessionID) || !processRunning(reopened.PID) {
		t.Fatalf("reopened LSP session is not running: %+v", reopened)
	}
	if err := sessionB.StopLSP(sessionID); err != nil {
		t.Fatalf("stop reopened LSP session: %v", err)
	}
	waitLSPProcessReaped(t, service, sessionID, reopened.PID)
}

// TestActiveOwnerIsProtected verifies that another stream cannot stop a session
// whose owning stream is still alive, while the owner itself still can.
func TestActiveOwnerIsProtected(t *testing.T) {
	service, port := startServerForTest(t, func(cfg *config.Config) {
		cfg.LSP = sessionLSPConfig()
		cfg.SessionResumeSeconds = 60
	})
	workspace := t.TempDir()
	const sessionID = "lsp-active-owner"

	connA := rawSessionDial(t, port)
	ownerStream, pid := rawSessionStartLSP(t, connA, sessionID, workspace)

	sessionB, err := agent.NewClient(serverTestToken).ConnectLocal(port, nil)
	if err != nil {
		t.Fatalf("connect second client: %v", err)
	}
	defer sessionB.Close()

	err = sessionB.StopLSP(sessionID)
	if err == nil {
		t.Fatal("a new connection must not stop a session with an active owner")
	}
	if !strings.Contains(err.Error(), "belongs to another stream") {
		t.Fatalf("unexpected error stopping an actively owned session: %v", err)
	}
	if !poolHasSession(service, sessionID) || !processRunning(pid) {
		t.Fatal("active-owner protection must leave the LSP process running")
	}

	// A second stream on the same connection is also a different owner.
	otherStream := rawSessionOpenStream(t, connA)
	otherStop := rawSessionStopLSP(t, otherStream, sessionID)
	if otherStop.OK || !strings.Contains(otherStop.ErrorMessage, "belongs to another stream") {
		t.Fatalf("another stream must not stop an actively owned session: %+v", otherStop)
	}
	_ = otherStream.Close()

	// The owning stream can still stop its own session.
	stopResponse := rawSessionStopLSP(t, ownerStream, sessionID)
	if !stopResponse.OK {
		t.Fatalf("owner failed to stop its own session: %s: %s", stopResponse.ErrorCode, stopResponse.ErrorMessage)
	}
	waitLSPProcessReaped(t, service, sessionID, pid)
}

// TestConnectionCloseDetachesAndNewConnectionCanStop verifies the connection
// lifecycle: the process survives a transport loss for the resume window, and
// a new connection can stop the detached session.
func TestConnectionCloseDetachesAndNewConnectionCanStop(t *testing.T) {
	service, port := startServerForTest(t, func(cfg *config.Config) {
		cfg.LSP = sessionLSPConfig()
		cfg.SessionResumeSeconds = 60
	})
	workspace := t.TempDir()
	const sessionID = "lsp-connection-close"

	connA := rawSessionDial(t, port)
	_, pid := rawSessionStartLSP(t, connA, sessionID, workspace)

	// Close the whole QUIC connection without stopping the language server.
	if err := connA.Close(); err != nil {
		t.Fatalf("close first connection: %v", err)
	}
	waitSessionDetached(t, service, sessionID)
	if !poolHasSession(service, sessionID) || !processRunning(pid) {
		t.Fatal("LSP process must survive for the resume window after its connection closes")
	}

	sessionB, err := agent.NewClient(serverTestToken).ConnectLocal(port, nil)
	if err != nil {
		t.Fatalf("connect second client: %v", err)
	}
	defer sessionB.Close()
	if err := sessionB.StopLSP(sessionID); err != nil {
		t.Fatalf("StopLSP from a new connection after the owner connection closed: %v", err)
	}
	waitLSPProcessReaped(t, service, sessionID, pid)
}

// TestOwnerStreamCloseOrphanIsReapedAfterResumeWindow verifies that a session
// orphaned by a closed owner stream is terminated automatically once the
// resume window elapses, even while the QUIC connection that owned it stays
// open.
func TestOwnerStreamCloseOrphanIsReapedAfterResumeWindow(t *testing.T) {
	service, port := startServerForTest(t, func(cfg *config.Config) {
		cfg.LSP = sessionLSPConfig()
		cfg.SessionResumeSeconds = 1
	})
	workspace := t.TempDir()
	const sessionID = "lsp-orphan-reap"

	connA := rawSessionDial(t, port)
	ownerStream, pid := rawSessionStartLSP(t, connA, sessionID, workspace)
	if err := ownerStream.Close(); err != nil {
		t.Fatalf("close owning stream: %v", err)
	}
	waitSessionDetached(t, service, sessionID)
	if !poolHasSession(service, sessionID) || !processRunning(pid) {
		t.Fatal("LSP process must survive until the resume timeout expires")
	}

	// The owning connection is still open; only the resume timeout should reap.
	if connA.Context().Err() != nil {
		t.Fatal("owning connection should still be open")
	}
	waitLSPProcessReaped(t, service, sessionID, pid)
}

// TestExplicitResumeTakesOverAfterOwnerStreamClose verifies that explicit
// session resumption still works after the owning stream or connection is gone,
// and that a late stream close from the old owner cannot clear the new binding.
func TestExplicitResumeTakesOverAfterOwnerStreamClose(t *testing.T) {
	service, port := startServerForTest(t, func(cfg *config.Config) {
		cfg.LSP = sessionLSPConfig()
		cfg.SessionResumeSeconds = 60
	})
	workspace := t.TempDir()
	const sessionID = "lsp-explicit-resume"

	connA := rawSessionDial(t, port)
	ownerStreamA, pid := rawSessionStartLSP(t, connA, sessionID, workspace)
	originalConn, originalStream := sessionBinding(service, sessionID)

	// Explicit resume from a brand-new connection is intentional takeover.
	connB := rawSessionDial(t, port)
	resumeStream := rawSessionOpenStream(t, connB)
	resumeResponse := rawSessionRequest(t, resumeStream, protocol.Envelope{
		Channel:   protocol.ChannelSystem,
		Action:    "resume",
		SessionID: sessionID,
	}, &protocol.SessionResumeRequest{SessionID: sessionID})
	if !resumeResponse.OK {
		t.Fatalf("explicit resume failed: %s: %s", resumeResponse.ErrorCode, resumeResponse.ErrorMessage)
	}
	var result protocol.SessionResumeResult
	if _, err := result.UnmarshalMsg(resumeResponse.Payload); err != nil {
		t.Fatalf("decode resume result: %v", err)
	}
	if !result.Accepted {
		t.Fatalf("resume was not accepted: %+v", result)
	}
	boundConn, boundStream := sessionBinding(service, sessionID)
	if boundConn == nil || boundConn == originalConn || boundStream == originalStream ||
		boundStream.StreamID() != resumeStream.StreamID() {
		t.Fatal("resume did not move the session binding to the new stream")
	}
	resumedConn, resumedStream := boundConn, boundStream

	// The old owner closing its stream after takeover must not detach the new
	// binding.
	if err := ownerStreamA.Close(); err != nil {
		t.Fatalf("close old owner stream: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	boundConn, boundStream = sessionBinding(service, sessionID)
	if boundConn != resumedConn || boundStream != resumedStream {
		t.Fatal("closing the previous owner stream cleared the resumed binding")
	}

	// Another connection still cannot stop the active resumed session.
	sessionC, err := agent.NewClient(serverTestToken).ConnectLocal(port, nil)
	if err != nil {
		t.Fatalf("connect third client: %v", err)
	}
	defer sessionC.Close()
	if err := sessionC.StopLSP(sessionID); err == nil {
		t.Fatal("a third connection must not stop the actively resumed session")
	}

	// The resumed stream can stop it.
	stopResponse := rawSessionStopLSP(t, resumeStream, sessionID)
	if !stopResponse.OK {
		t.Fatalf("resumed owner failed to stop its session: %s: %s", stopResponse.ErrorCode, stopResponse.ErrorMessage)
	}
	waitLSPProcessReaped(t, service, sessionID, pid)
}
