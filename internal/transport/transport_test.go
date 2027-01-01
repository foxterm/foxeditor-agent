package transport

import (
	"context"
	"crypto/tls"
	"errors"
	"testing"
	"time"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/tlsidentity"
)

func testListener(t *testing.T, token string) (*Listener, *tlsidentity.Identity) {
	t.Helper()
	identity, err := tlsidentity.LoadOrCreate(t.TempDir())
	if err != nil {
		t.Fatalf("create TLS identity: %v", err)
	}
	listener, err := Listen("127.0.0.1:0", ServerOptions{
		Token:     token,
		TLSConfig: identity.TLSConfig(),
	})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener, identity
}

func TestAuthenticatedMessageRoundTrip(t *testing.T) {
	const token = "fxe_test_token_0123456789"
	listener, _ := testListener(t, token)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	serverDone := make(chan *Conn, 1)
	serverErr := make(chan error, 1)
	go func() {
		conn, err := listener.Accept(ctx)
		if err != nil {
			serverErr <- err
			return
		}
		serverDone <- conn
	}()

	client, err := Dial(ctx, listener.Addr().String(), ClientOptions{
		Token:     token,
		TLSConfig: PinnedTLSConfig(listener.Fingerprint()),
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	var server *Conn
	select {
	case server = <-serverDone:
	case err := <-serverErr:
		t.Fatalf("accept: %v", err)
	case <-ctx.Done():
		t.Fatal("timed out waiting for accept")
	}
	t.Cleanup(func() { _ = server.Close() })

	clientStream, err := client.OpenStreamSync(ctx)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	request := &protocol.Message{
		Type:    protocol.MessageTypeRequest,
		ID:      "request-1",
		Channel: protocol.ChannelSystem,
		Action:  "ping",
		Payload: []byte(`{"ok":true}`),
	}
	if err := clientStream.WriteMessage(request); err != nil {
		t.Fatalf("write request: %v", err)
	}
	if err := clientStream.Close(); err != nil {
		t.Fatalf("close write side: %v", err)
	}

	serverStream, err := server.AcceptStream(ctx)
	if err != nil {
		t.Fatalf("accept stream: %v", err)
	}
	received, err := serverStream.ReadMessage()
	if err != nil {
		t.Fatalf("read request: %v", err)
	}
	if received.Type != protocol.MessageTypeRequest || received.ID != "request-1" ||
		received.Channel != protocol.ChannelSystem || received.Action != "ping" {
		t.Fatalf("unexpected request: %+v", received)
	}
	if string(received.Payload) != `{"ok":true}` {
		t.Fatalf("unexpected payload: %q", received.Payload)
	}

	response := &protocol.Message{
		Type:    protocol.MessageTypeResponse,
		ID:      received.ID,
		Channel: protocol.ChannelSystem,
		Action:  received.Action,
		OK:      true,
		Payload: []byte(`{"ok":true,"time":"now"}`),
	}
	if err := serverStream.WriteMessage(response); err != nil {
		t.Fatalf("write response: %v", err)
	}
	if err := serverStream.Close(); err != nil {
		t.Fatalf("close server stream: %v", err)
	}

	got, err := clientStream.ReadMessage()
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if got.Type != protocol.MessageTypeResponse || got.ID != "request-1" || !got.OK {
		t.Fatalf("unexpected response: %+v", got)
	}
}

func TestWrongTokenIsRejected(t *testing.T) {
	listener, _ := testListener(t, "fxe_correct_token_0123456789")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	serverErr := make(chan error, 1)
	go func() {
		_, err := listener.Accept(ctx)
		serverErr <- err
	}()

	client, err := Dial(ctx, listener.Addr().String(), ClientOptions{
		Token:     "fxe_wrong_token_0123456789",
		TLSConfig: PinnedTLSConfig(listener.Fingerprint()),
	})
	if err == nil {
		_ = client.Close()
		t.Fatal("dial with wrong token unexpectedly succeeded")
	}
	select {
	case serverError := <-serverErr:
		if !errors.Is(serverError, ErrAuthFailed) {
			t.Fatalf("server error = %v, want ErrAuthFailed", serverError)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for server rejection")
	}
}

func TestTokenOnlyTLSConfigRequiresTLS13(t *testing.T) {
	// The helper must not weaken the QUIC requirement.
	config := InsecureTokenOnlyTLSConfig()
	if config.MinVersion != tls.VersionTLS13 {
		t.Fatalf("MinVersion = %x, want TLS 1.3", config.MinVersion)
	}
	if len(config.NextProtos) != 1 || config.NextProtos[0] != protocol.ALPN {
		t.Fatalf("NextProtos = %v", config.NextProtos)
	}
}
