package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/foxterm/foxeditor-agent/internal/config"
	"github.com/foxterm/foxeditor-agent/internal/mdns"
	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/transport"
)

const (
	// defaultConnectTimeoutMilliseconds is the default QUIC handshake and
	// ready-event timeout used by Connect.
	defaultConnectTimeoutMilliseconds = 10000
	// defaultDiscoveryTimeoutMilliseconds is the default mDNS browse timeout.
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
// generated, but connection methods return an unauthorized error when no token
// is available. Discovery does not require the token because mDNS is public.
func NewClient(token string) *Client {
	c := &Client{token: strings.TrimSpace(token)}
	c.connectTimeoutMS.Store(defaultConnectTimeoutMilliseconds)
	return c
}

// SetConnectTimeoutMilliseconds configures the timeout used by Connect for the
// QUIC handshake, token proof and initial system/ready event.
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

// DiscoverServers browses the LAN with mDNS/DNS-SD and returns the advertised
// agents. discoveryPort is the mDNS port (zero uses 5353). A non-positive
// timeout uses 3000 milliseconds. The access token is not required for
// discovery and is never sent in mDNS packets.
func (c *Client) DiscoverServers(discoveryPort int, timeoutMilliseconds int) (*ServerList, error) {
	if c == nil {
		return nil, errors.New("client must not be nil")
	}
	if discoveryPort <= 0 {
		discoveryPort = mdns.DefaultPort
	}
	if timeoutMilliseconds <= 0 {
		timeoutMilliseconds = defaultDiscoveryTimeoutMilliseconds
	}
	endpoints, err := mdns.Browse(context.Background(), time.Duration(timeoutMilliseconds)*time.Millisecond, mdns.Options{
		Port:            discoveryPort,
		IncludeLoopback: true,
	})
	if err != nil {
		return nil, fmt.Errorf("mDNS discovery failed: %w", err)
	}
	servers := &ServerList{items: make([]Server, 0, len(endpoints))}
	seen := make(map[string]struct{})
	for _, endpoint := range endpoints {
		addresses := endpoint.IPs
		if len(addresses) == 0 {
			addresses = []net.IP{net.ParseIP(endpoint.Host)}
		}
		for _, ip := range addresses {
			address := endpoint.Host
			if ip != nil {
				address = ip.String()
			}
			key := address + ":" + strconv.Itoa(endpoint.Port) + ":" + endpoint.TXTValue("fp")
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			servers.items = append(servers.items, Server{
				Address:     address,
				Port:        endpoint.Port,
				Hostname:    endpoint.Host,
				Version:     endpoint.TXTValue("v"),
				Fingerprint: endpoint.TXTValue("fp"),
			})
		}
	}
	return servers, nil
}

// Connect opens an authenticated QUIC connection to a discovered or manually
// configured server. When server.Fingerprint is set the TLS certificate is
// pinned to that SHA-256 fingerprint; otherwise the token challenge-response is
// the trust anchor and the self-signed certificate is accepted only for that
// connection. The handler may be nil.
func (c *Client) Connect(server *Server, handler EventHandler) (*Session, error) {
	if server == nil {
		return nil, errors.New("server must not be nil")
	}
	copied := *server
	return c.connect(&copied, handler)
}

// ConnectEndpoint opens an authenticated connection to an explicit endpoint.
//
// When fingerprint is non-empty, it is the lowercase or colon-separated
// SHA-256 certificate fingerprint to pin. An empty fingerprint uses the token
// handshake as the trust anchor. The host must be a DNS name or IP address.
func (c *Client) ConnectEndpoint(host string, port int, fingerprint string, handler EventHandler) (*Session, error) {
	return c.connect(&Server{Address: host, Port: port, Fingerprint: fingerprint}, handler)
}

// ConnectLocal opens an authenticated QUIC connection to 127.0.0.1.
//
// A port of zero or less uses 58920. The local listener is always TLS and
// token-authenticated; there is no plaintext local exception.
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
	var tlsConfig = transport.InsecureTokenOnlyTLSConfig()
	if fingerprint != "" {
		var expected [sha256.Size]byte
		var err error
		normalizedFingerprint, expected, err = normalizeFingerprint(fingerprint)
		if err != nil {
			return nil, err
		}
		tlsConfig = transport.PinnedTLSConfig(expected)
	}

	endpointCopy := *endpoint
	endpointCopy.Address = host
	endpointCopy.Fingerprint = normalizedFingerprint
	endpointCopy.Port = endpoint.Port

	timeout := c.connectTimeout()
	address := net.JoinHostPort(host, strconv.Itoa(endpoint.Port))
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
	session := newSession(qconn, endpointCopy, handler)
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

// normalizeHost trims whitespace and IPv6 brackets from a host value.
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
