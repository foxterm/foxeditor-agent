package server

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/foxterm/foxeditor-agent/agent"
	"github.com/foxterm/foxeditor-agent/internal/config"
	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

const serverTestToken = "fxe_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func freeServerUDPPort(t *testing.T) int {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("allocate UDP port: %v", err)
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	_ = conn.Close()
	return port
}

func startServerForTest(t *testing.T, configure func(*config.Config)) (*Server, int) {
	t.Helper()
	cfg := &config.Config{
		Host:           "127.0.0.1",
		Port:           freeServerUDPPort(t),
		Token:          serverTestToken,
		EnableLSP:      true,
		EnableTerminal: true,
	}
	if configure != nil {
		configure(cfg)
	}
	service, err := New(cfg, Options{
		Version: "test",
		LSPRoot: t.TempDir(),
		TLSDir:  t.TempDir(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := service.Start(ctx); err != nil {
		cancel()
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		service.Stop()
	})
	localAddr, ok := service.LocalAddr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("local address is not UDP: %T", service.LocalAddr())
	}
	return service, localAddr.Port
}

func TestServerServesAuthenticatedLocalQUIC(t *testing.T) {
	_, port := startServerForTest(t, nil)
	client := agent.NewClient(serverTestToken)
	session, err := client.ConnectLocal(port, nil)
	if err != nil {
		t.Fatalf("ConnectLocal: %v", err)
	}
	defer session.Close()
	if session.Host() == nil || session.Host().AgentVersion != "test" {
		t.Fatalf("unexpected host info: %+v", session.Host())
	}
	if _, err := session.Ping(); err != nil {
		t.Fatalf("Ping: %v", err)
	}
}

func TestServerFeatureToggleAndUnknownChannel(t *testing.T) {
	_, port := startServerForTest(t, func(cfg *config.Config) {
		cfg.EnableTerminal = false
	})
	session, err := agent.NewClient(serverTestToken).ConnectLocal(port, nil)
	if err != nil {
		t.Fatalf("ConnectLocal: %v", err)
	}
	defer session.Close()

	if _, err := session.CreateTerminal(nil); err == nil {
		t.Fatal("disabled terminal channel unexpectedly succeeded")
	} else {
		var protocolErr *agent.ProtocolError
		if !errors.As(err, &protocolErr) || protocolErr.Code != protocol.CodeFeatureDisabled {
			t.Fatalf("CreateTerminal error = %v, want feature_disabled", err)
		}
	}
}

// TestServerLocalOnlyChannels verifies that the public feature set is reduced to
// system/LSP/terminal and that removed channels are no longer dispatched.
func TestServerLocalOnlyChannels(t *testing.T) {
	_, port := startServerForTest(t, nil)
	session, err := agent.NewClient(serverTestToken).ConnectLocal(port, nil)
	if err != nil {
		t.Fatalf("ConnectLocal: %v", err)
	}
	defer session.Close()
	features := session.Host().Features
	if features == nil || !features.System || !features.LSP || !features.Terminal {
		t.Fatalf("unexpected local feature set: %+v", features)
	}

	conn := rawSessionDial(t, port)
	for _, channel := range []string{"fs", "task", "forward", "installer"} {
		response := rawSessionRequest(t, rawSessionOpenStream(t, conn), protocol.Envelope{
			Channel: channel,
			Action:  "list",
		}, &protocol.SystemRequest{})
		if response.OK || response.ErrorCode != protocol.CodeUnsupportedChannel {
			t.Fatalf("channel %q = ok:%v code:%q, want unsupported_channel", channel, response.OK, response.ErrorCode)
		}
	}
}

func TestServerStopIsIdempotent(t *testing.T) {
	service, _ := startServerForTest(t, nil)
	service.Stop()
	service.Stop()
}

func TestServerReloadsRotatedToken(t *testing.T) {
	cfg := &config.Config{
		Host:           "127.0.0.1",
		Port:           freeServerUDPPort(t),
		Token:          serverTestToken,
		EnableLSP:      true,
		EnableTerminal: true,
	}
	store, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	service, err := New(cfg, Options{
		Version:     "test",
		LSPRoot:     t.TempDir(),
		TLSDir:      t.TempDir(),
		ConfigStore: store,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := service.Start(ctx); err != nil {
		cancel()
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		service.Stop()
	})
	localAddr, ok := service.LocalAddr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("local address is not UDP: %T", service.LocalAddr())
	}
	oldSession, err := agent.NewClient(serverTestToken).ConnectLocal(localAddr.Port, nil)
	if err != nil {
		t.Fatalf("old-token connect: %v", err)
	}
	defer oldSession.Close()
	if _, err := oldSession.CreateTerminal(&agent.TerminalOptions{
		SessionID: "term-rotate",
		Shell:     "/bin/sleep",
		Args:      testStringList("30"),
	}); err != nil {
		t.Fatalf("create terminal before rotation: %v", err)
	}

	rotated, err := store.RotateToken()
	if err != nil {
		t.Fatalf("RotateToken: %v", err)
	}
	if rotated.Token == serverTestToken {
		t.Fatal("token did not change")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !oldSession.IsClosed() {
		if time.Now().After(deadline) {
			t.Fatal("old session was not closed after token rotation")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := agent.NewClient(serverTestToken).ConnectLocal(localAddr.Port, nil); err == nil {
		t.Fatal("old token still connects after rotation")
	}
	newSession, err := agent.NewClient(rotated.Token).ConnectLocal(localAddr.Port, nil)
	if err != nil {
		t.Fatalf("new-token connect: %v", err)
	}
	defer newSession.Close()
	if terminals, err := newSession.ListTerminals(); err != nil || terminals.Count() != 0 {
		t.Fatalf("token rotation must release old session resources: terminals=%v err=%v", terminals, err)
	}
	if _, err := newSession.Ping(); err != nil {
		t.Fatalf("new-token Ping: %v", err)
	}
}

func testStringList(values ...string) *agent.StringList {
	list := &agent.StringList{}
	for _, value := range values {
		list.Add(value)
	}
	return list
}
