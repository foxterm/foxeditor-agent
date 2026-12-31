package discovery

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"sync"
	"time"
)

// minQueryInterval is the minimum interval between replies to the same source IP.
const minQueryInterval = 100 * time.Millisecond

// ServerOptions configures a discovery responder.
type ServerOptions struct {
	// Token is the shared access token used to derive discovery MAC keys.
	Token string
	// Version is the agent version reported in responses.
	Version string
	// Hostname is reported in responses.
	Hostname string
	// TLSPort is the LAN TLS WebSocket port reported in responses.
	TLSPort int
	// Fingerprint is the SHA-256 fingerprint of the LAN TLS certificate.
	Fingerprint [FingerprintSize]byte
	// Logger receives unexpected write errors; nil discards output.
	Logger *log.Logger
}

// Server answers authenticated LAN discovery queries over UDP.
type Server struct {
	version     string
	hostname    string
	tlsPort     uint16
	fingerprint [FingerprintSize]byte
	logger      *log.Logger
	keys        keys

	mu   sync.Mutex
	last map[string]time.Time
}

// NewServer creates a discovery responder.
func NewServer(opts ServerOptions) (*Server, error) {
	if opts.Token == "" {
		return nil, errors.New("discovery token must not be empty")
	}
	if opts.TLSPort < 1 || opts.TLSPort > 65535 {
		return nil, fmt.Errorf("invalid discovery TLS port %d", opts.TLSPort)
	}
	logger := opts.Logger
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	return &Server{
		version:     opts.Version,
		hostname:    opts.Hostname,
		tlsPort:     uint16(opts.TLSPort),
		fingerprint: opts.Fingerprint,
		logger:      logger,
		keys:        deriveKeys(opts.Token),
		last:        make(map[string]time.Time),
	}, nil
}

// Listen binds a UDP socket on host:port. Port 0 selects an ephemeral port.
func Listen(host string, port int) (*net.UDPConn, error) {
	address := net.JoinHostPort(host, strconv.Itoa(port))
	udpAddr, err := net.ResolveUDPAddr("udp4", address)
	if err != nil {
		return nil, fmt.Errorf("resolve discovery address %s: %w", address, err)
	}
	conn, err := net.ListenUDP("udp4", udpAddr)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", address, err)
	}
	return conn, nil
}

// Serve processes discovery queries until ctx is canceled.
func (s *Server) Serve(ctx context.Context, conn *net.UDPConn) error {
	if conn == nil {
		return errors.New("discovery connection must not be nil")
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()
	defer close(done)

	buf := make([]byte, 2048)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("read discovery packet: %w", err)
		}
		s.handle(conn, from, buf[:n])
	}
}

func (s *Server) handle(conn *net.UDPConn, from *net.UDPAddr, packet []byte) {
	nonce, ok := decodeQuery(s.keys, packet)
	if !ok || !s.allow(from) {
		return
	}
	reply := encodeResponse(s.keys, responseMessage{
		Nonce:       nonce,
		TLSPort:     s.tlsPort,
		Fingerprint: s.fingerprint,
		Version:     s.version,
		Hostname:    s.hostname,
	})
	if _, err := conn.WriteToUDP(reply, from); err != nil {
		s.logger.Printf("discovery reply to %s failed: %v", from, err)
	}
}

func (s *Server) allow(from *net.UDPAddr) bool {
	if from == nil {
		return false
	}
	key := from.IP.String()
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if last, ok := s.last[key]; ok && now.Sub(last) < minQueryInterval {
		return false
	}
	if len(s.last) > 1024 {
		for ip, last := range s.last {
			if now.Sub(last) > time.Minute {
				delete(s.last, ip)
			}
		}
	}
	s.last[key] = now
	return true
}
