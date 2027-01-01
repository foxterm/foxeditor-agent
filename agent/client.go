package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/foxterm/foxeditor-agent/internal/config"
	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/transport"
)

const (
	// defaultConnectTimeoutMilliseconds is the default QUIC handshake and
	// ready-event timeout used by ConnectLocal.
	defaultConnectTimeoutMilliseconds = 10000
)

// Client is the entry point for FoxEditor Agent connections.
//
// A Client holds the access token and connection preferences. It performs no
// network I/O when created, is safe for concurrent use, and may open multiple
// independent Sessions. The agent is a loopback-only companion; sessions are
// always opened to 127.0.0.1.
type Client struct {
	token            string
	connectTimeoutMS atomic.Int64
}

// NewClient creates a client using the supplied access token.
//
// An empty token is accepted so that a Swift initializer can always be
// generated, but connection methods return an unauthorized error when no token
// is available.
func NewClient(token string) *Client {
	c := &Client{token: strings.TrimSpace(token)}
	c.connectTimeoutMS.Store(defaultConnectTimeoutMilliseconds)
	return c
}

// SetConnectTimeoutMilliseconds configures the timeout used by ConnectLocal for
// the QUIC handshake, token proof and initial system/ready event.
//
// A non-positive value restores the default of 10000 milliseconds. The setting
// applies to subsequent connections only.
func (c *Client) SetConnectTimeoutMilliseconds(milliseconds int) {
	if c == nil {
		return
	}
	if milliseconds <= 0 {
		milliseconds = defaultConnectTimeoutMilliseconds
	}
	c.connectTimeoutMS.Store(int64(milliseconds))
}

func (c *Client) connectTimeout() time.Duration {
	if c == nil {
		return defaultConnectTimeoutMilliseconds * time.Millisecond
	}
	ms := c.connectTimeoutMS.Load()
	if ms <= 0 {
		ms = defaultConnectTimeoutMilliseconds
	}
	return time.Duration(ms) * time.Millisecond
}

// ConnectLocal opens an authenticated QUIC connection to 127.0.0.1.
//
// A port of zero or less uses 58920. The local listener is always TLS and
// token-authenticated; there is no plaintext local exception.
func (c *Client) ConnectLocal(port int, handler EventHandler) (*Session, error) {
	if c == nil {
		return nil, errors.New("client must not be nil")
	}
	if strings.TrimSpace(c.token) == "" {
		return nil, &ProtocolError{Code: protocol.CodeUnauthorized, Message: "the client has no access token"}
	}
	if port <= 0 {
		port = config.DefaultPort
	}
	if port > 65535 {
		return nil, fmt.Errorf("port must be between 1 and 65535, got %d", port)
	}

	timeout := c.connectTimeout()
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	tlsConfig := transport.InsecureTokenOnlyTLSConfig()
	dial := func() (*transport.Conn, error) {
		quicConfig := transport.DefaultQUICConfig()
		quicConfig.HandshakeIdleTimeout = timeout
		dialCtx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return transport.Dial(dialCtx, address, transport.ClientOptions{
			Token:       c.token,
			TLSConfig:   tlsConfig,
			QUICConfig:  quicConfig,
			AuthTimeout: timeout,
		})
	}
	qconn, err := dial()
	if err != nil {
		return nil, connectError(err)
	}
	session := newSession(qconn, handler)
	session.setDial(dial)
	session.connectTimeout = timeout
	state := session.current.Load()
	session.startConnectionWatcher(state)
	if err := session.prepareControlReady(state.control, timeout); err != nil {
		_ = session.Close()
		return nil, err
	}
	session.startControlReader(state)
	session.startDispatcher()
	return session, nil
}

func connectError(err error) error {
	var appErr *quic.ApplicationError
	if errors.As(err, &appErr) {
		if appErr.ErrorCode == transport.AppErrorAuthFailed {
			return &ProtocolError{Code: protocol.CodeUnauthorized, Message: "Missing or invalid Bearer token."}
		}
		if appErr.ErrorCode == transport.AppErrorRateLimited {
			return &ProtocolError{Code: protocol.CodeRateLimited, Message: "Too many failed authentication attempts. Try again later."}
		}
	}
	if errors.Is(err, transport.ErrAuthFailed) {
		return &ProtocolError{Code: protocol.CodeUnauthorized, Message: "Missing or invalid Bearer token."}
	}
	if errors.Is(err, transport.ErrRateLimited) {
		return &ProtocolError{Code: protocol.CodeRateLimited, Message: "Too many failed authentication attempts. Try again later."}
	}
	return fmt.Errorf("QUIC connection failed: %w", err)
}
