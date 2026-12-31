package agent

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/foxterm/foxeditor-agent/internal/config"
	"github.com/foxterm/foxeditor-agent/internal/discovery"
	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

const (
	// defaultConnectTimeoutMilliseconds is the default TCP, WebSocket handshake
	// and ready-event timeout used by Connect.
	defaultConnectTimeoutMilliseconds = 10000
	// defaultDiscoveryTimeoutMilliseconds is the default time spent waiting for
	// discovery replies when DiscoverServers is called with a non-positive timeout.
	defaultDiscoveryTimeoutMilliseconds = 3000
)

// Client is the entry point for FoxEditor Agent discovery and connections.
//
// A Client holds the access token and connection preferences. It performs no
// network I/O when created, is safe for concurrent use, and may open multiple
// independent Sessions. Creating a new Client is inexpensive; recreate it if
// the access token changes.
type Client struct {
	token            string
	connectTimeoutMS atomic.Int64
}

// NewClient creates a client using the supplied access token.
//
// An empty token is accepted so that a Swift initializer can always be
// generated, but discovery and connection methods return an unauthorized error
// when no token is available.
func NewClient(token string) *Client {
	c := &Client{token: strings.TrimSpace(token)}
	c.connectTimeoutMS.Store(defaultConnectTimeoutMilliseconds)
	return c
}

// SetConnectTimeoutMilliseconds configures the timeout used by Connect for the
// TCP connection, WebSocket handshake and initial system/ready event.
//
// A non-positive value restores the default of 10000 milliseconds. The setting
// applies to subsequent connections only; existing sessions keep the timeout
// that was active when they were created.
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

// DiscoverServers sends token-authenticated UDP discovery queries and returns
// the verified LAN agents that answered.
//
// A discoveryPort of zero uses 58920; a timeoutMilliseconds of zero or less
// uses 3000. Discovery requires an access token because both the query and the
// response are authenticated with token-derived HMAC keys. The token itself is
// never sent over UDP. The server's TLS port and certificate fingerprint are
// included in each returned Server.
func (c *Client) DiscoverServers(discoveryPort int, timeoutMilliseconds int) (*ServerList, error) {
	if c == nil {
		return nil, errors.New("client must not be nil")
	}
	if strings.TrimSpace(c.token) == "" {
		return nil, &ProtocolError{Code: protocol.CodeUnauthorized, Message: "the client has no access token"}
	}
	if discoveryPort <= 0 {
		discoveryPort = config.DefaultDiscoveryPort
	}
	if timeoutMilliseconds <= 0 {
		timeoutMilliseconds = defaultDiscoveryTimeoutMilliseconds
	}
	results, err := discovery.Discover(context.Background(), c.token, discoveryPort, time.Duration(timeoutMilliseconds)*time.Millisecond, nil)
	if err != nil {
		return nil, fmt.Errorf("discovery failed: %w", err)
	}
	servers := &ServerList{items: make([]Server, 0, len(results))}
	for _, result := range results {
		servers.items = append(servers.items, Server{
			Address:     result.Address,
			Port:        result.Port,
			Hostname:    result.Hostname,
			Version:     result.Version,
			Fingerprint: result.Fingerprint,
		})
	}
	return servers, nil
}

// Connect opens an authenticated WebSocket connection to a discovered or
// manually configured server.
//
// The connection uses wss:// with certificate fingerprint pinning when
// server.Fingerprint is set. An empty fingerprint selects plain ws:// and is
// accepted only for loopback addresses. The handler may be nil; when it is
// non-nil, it receives events until the session closes.
func (c *Client) Connect(server *Server, handler EventHandler) (*Session, error) {
	if server == nil {
		return nil, errors.New("server must not be nil")
	}
	copied := *server
	return c.connect(&copied, handler)
}

// ConnectEndpoint opens an authenticated connection to an explicit endpoint.
//
// When fingerprint is non-empty, the client connects with wss:// and accepts
// the TLS certificate only if its SHA-256 fingerprint matches. Colons and
// whitespace in the fingerprint are ignored. When fingerprint is empty, the
// client connects with plain ws:// and only allows loopback host addresses.
func (c *Client) ConnectEndpoint(host string, port int, fingerprint string, handler EventHandler) (*Session, error) {
	return c.connect(&Server{Address: host, Port: port, Fingerprint: fingerprint}, handler)
}

// ConnectLocal opens an authenticated plain ws:// connection to 127.0.0.1.
//
// A port of zero or less uses 58920. This is the normal path for an editor on
// the same machine as the agent. The handler may be nil.
func (c *Client) ConnectLocal(port int, handler EventHandler) (*Session, error) {
	if port <= 0 {
		port = config.DefaultPort
	}
	return c.connect(&Server{Address: "127.0.0.1", Port: port}, handler)
}

func (c *Client) connect(endpoint *Server, handler EventHandler) (*Session, error) {
	if c == nil {
		return nil, errors.New("client must not be nil")
	}
	if strings.TrimSpace(c.token) == "" {
		return nil, &ProtocolError{Code: protocol.CodeUnauthorized, Message: "the client has no access token"}
	}
	host := normalizeHost(endpoint.Address)
	if host == "" {
		return nil, errors.New("server address must not be empty")
	}
	if strings.ContainsAny(host, " \t\r\n/") || strings.Contains(host, "://") {
		return nil, fmt.Errorf("invalid server address: %q", endpoint.Address)
	}
	if endpoint.Port < 1 || endpoint.Port > 65535 {
		return nil, fmt.Errorf("port must be between 1 and 65535, got %d", endpoint.Port)
	}

	fingerprint := strings.TrimSpace(endpoint.Fingerprint)
	normalizedFingerprint := ""
	var expected [sha256.Size]byte
	if fingerprint != "" {
		var err error
		normalizedFingerprint, expected, err = normalizeFingerprint(fingerprint)
		if err != nil {
			return nil, err
		}
	} else if !isLoopbackHost(host) {
		return nil, errors.New("a TLS certificate fingerprint is required for non-loopback endpoints")
	}

	scheme := "ws"
	var tlsConfig *tls.Config
	if normalizedFingerprint != "" {
		scheme = "wss"
		tlsConfig = pinnedTLSConfig(expected)
	}

	endpointCopy := *endpoint
	endpointCopy.Address = host
	endpointCopy.Fingerprint = normalizedFingerprint
	endpointCopy.Port = endpoint.Port

	target := url.URL{
		Scheme: scheme,
		Host:   net.JoinHostPort(host, strconv.Itoa(endpoint.Port)),
		Path:   "/ws",
	}
	timeout := c.connectTimeout()
	dialer := websocket.Dialer{
		HandshakeTimeout: timeout,
		ReadBufferSize:   16 << 10,
		WriteBufferSize:  16 << 10,
		TLSClientConfig:  tlsConfig,
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+c.token)
	conn, response, err := dialer.Dial(target.String(), header)
	if err != nil {
		return nil, handshakeError(response, err)
	}

	session := newSession(conn, endpointCopy, handler)
	session.startReadLoop()
	if err := session.waitReady(timeout); err != nil {
		_ = session.Close()
		return nil, err
	}
	session.startDispatcher()
	return session, nil
}

// normalizeHost trims whitespace and IPv6 URL brackets from a host value.
func normalizeHost(host string) string {
	host = strings.TrimSpace(host)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	return host
}

// isLoopbackHost reports whether host names the local loopback interface.
func isLoopbackHost(host string) bool {
	if strings.EqualFold(strings.TrimSpace(host), "localhost") {
		return true
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && ip.IsLoopback()
}

// normalizeFingerprint validates and normalizes a SHA-256 certificate
// fingerprint. Colons and whitespace are ignored and hex digits are lowercased.
func normalizeFingerprint(value string) (string, [sha256.Size]byte, error) {
	var out [sha256.Size]byte
	normalized := strings.ToLower(strings.TrimSpace(value))
	normalized = strings.ReplaceAll(normalized, ":", "")
	normalized = strings.NewReplacer(" ", "", "\t", "", "\r", "", "\n", "").Replace(normalized)
	if len(normalized) != sha256.Size*2 {
		return "", out, fmt.Errorf("TLS fingerprint must be a 64-character SHA-256 hex string")
	}
	decoded, err := hex.DecodeString(normalized)
	if err != nil {
		return "", out, fmt.Errorf("invalid TLS fingerprint: %w", err)
	}
	copy(out[:], decoded)
	return normalized, out, nil
}

// pinnedTLSConfig returns a TLS configuration that accepts exactly the expected
// self-signed certificate fingerprint.
func pinnedTLSConfig(expected [sha256.Size]byte) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		// The LAN certificate is self-signed and not issued by a public CA.
		// Authentication comes from the token-authenticated discovery response,
		// which binds this exact SHA-256 fingerprint to the endpoint.
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 {
				return errors.New("the server did not present a TLS certificate")
			}
			actual := sha256.Sum256(state.PeerCertificates[0].Raw)
			if subtle.ConstantTimeCompare(actual[:], expected[:]) != 1 {
				return errors.New("TLS certificate fingerprint mismatch")
			}
			return nil
		},
	}
}

// handshakeError converts a WebSocket handshake failure into a useful error.
// The agent returns JSON protocol errors for authentication and rate limiting;
// those codes are preserved when possible.
func handshakeError(response *http.Response, err error) error {
	if response == nil {
		return fmt.Errorf("websocket handshake failed: %w", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(response.Body, 4096))
	_ = response.Body.Close()
	if readErr == nil && len(body) > 0 {
		var payload protocol.ErrorPayload
		if json.Unmarshal(body, &payload) == nil && payload.Error.Code != "" {
			message := payload.Error.Message
			if payload.Error.Code == protocol.CodeRateLimited {
				if retry := strings.TrimSpace(response.Header.Get("Retry-After")); retry != "" {
					message += " Retry after " + retry + " seconds."
				}
			}
			return &ProtocolError{Code: payload.Error.Code, Message: message}
		}
	}
	switch response.StatusCode {
	case http.StatusUnauthorized:
		return &ProtocolError{Code: protocol.CodeUnauthorized, Message: "Missing or invalid Bearer token."}
	case http.StatusTooManyRequests:
		return &ProtocolError{Code: protocol.CodeRateLimited, Message: "Too many failed authentication attempts. Try again later."}
	default:
		return fmt.Errorf("websocket handshake failed: HTTP %d: %w", response.StatusCode, err)
	}
}
