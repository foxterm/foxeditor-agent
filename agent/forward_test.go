package agent

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

func startEchoServer(t *testing.T) (int, func()) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo server: %v", err)
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port, func() { _ = listener.Close() }
}

func TestTCPForwardRoundTrip(t *testing.T) {
	ts := newClientTestServer(t, nil)
	session := connectLocalForTest(t, NewClient(clientTestToken), portFromURL(t, ts.URL), newClientTestHandler())
	echoPort, closeEcho := startEchoServer(t)
	defer closeEcho()

	forward, err := session.ForwardTCP("127.0.0.1", echoPort, "127.0.0.1", 0)
	if err != nil {
		t.Fatalf("ForwardTCP: %v", err)
	}
	defer forward.Close()
	if forward.LocalPort() == 0 {
		t.Fatalf("forward did not expose a local port")
	}

	conn, err := net.DialTimeout("tcp", forward.LocalAddress(), 3*time.Second)
	if err != nil {
		t.Fatalf("dial local forward: %v", err)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("hello-forward")); err != nil {
		t.Fatalf("write through forward: %v", err)
	}
	response := make([]byte, len("hello-forward"))
	if _, err := io.ReadFull(conn, response); err != nil {
		t.Fatalf("read through forward: %v", err)
	}
	if string(response) != "hello-forward" {
		t.Fatalf("forward response = %q", response)
	}
	_ = conn.Close()

	if err := forward.Close(); err != nil {
		t.Fatalf("close forward: %v", err)
	}
	if conn, err := net.DialTimeout("tcp", forward.LocalAddress(), 200*time.Millisecond); err == nil {
		_ = conn.Close()
		t.Fatalf("closed forward still accepts local connections")
	}
}

func TestForwardRequestPayloadUsesMsgp(t *testing.T) {
	payload, format, err := requestPayloadBytes(&requestOptions{
		Channel: protocol.ChannelForward,
		Action:  "open",
		payload: &protocol.ForwardRequest{Host: "127.0.0.1", Port: 8080},
	})
	if err != nil {
		t.Fatalf("requestPayloadBytes: %v", err)
	}
	if format != protocol.PayloadFormatMsgp {
		t.Fatalf("payload format = %d, want msgp", format)
	}
	var decoded protocol.ForwardRequest
	if _, err := decoded.UnmarshalMsg(payload); err != nil {
		t.Fatalf("decode msgp request: %v", err)
	}
	if decoded.Host != "127.0.0.1" || decoded.Port != 8080 {
		t.Fatalf("unexpected decoded request: %+v", decoded)
	}
}

func TestTCPForwardRejectsDisallowedTarget(t *testing.T) {
	ts := newClientTestServer(t, nil)
	session := connectLocalForTest(t, NewClient(clientTestToken), portFromURL(t, ts.URL), newClientTestHandler())
	_, err := session.ForwardTCP("192.0.2.10", 80, "127.0.0.1", 0)
	requireProtocolError(t, err, protocol.CodePermissionDenied)
}
