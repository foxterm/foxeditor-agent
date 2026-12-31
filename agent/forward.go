package agent

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/transport"
	"github.com/foxterm/foxeditor-agent/internal/tunnel"
)

// Forward is a local TCP listener whose connections are tunnelled through the
// QUIC session to a target reachable by the agent.
type Forward struct {
	session  *Session
	tunnelID string
	listener net.Listener

	closeOnce sync.Once
	localOnce sync.Once
	done      chan struct{}

	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	closed bool
	wg     sync.WaitGroup
}

// ForwardTCP opens a tunnel on the agent and starts a local TCP listener.
//
// remoteHost and remotePort name the target as seen from the agent. An empty
// remoteHost means 127.0.0.1. localHost defaults to 127.0.0.1; localPort zero
// asks the operating system for a free port. The agent's forward allowlist is
// enforced before the tunnel is created.
func (s *Session) ForwardTCP(remoteHost string, remotePort int, localHost string, localPort int) (*Forward, error) {
	if s == nil || s.current.Load() == nil {
		return nil, errors.New("session is not connected")
	}
	if strings.TrimSpace(remoteHost) == "" {
		remoteHost = "127.0.0.1"
	}
	if remotePort < 1 || remotePort > 65535 {
		return nil, fmt.Errorf("remote port must be between 1 and 65535, got %d", remotePort)
	}
	if localPort < 0 || localPort > 65535 {
		return nil, fmt.Errorf("local port must be between 0 and 65535, got %d", localPort)
	}
	if strings.TrimSpace(localHost) == "" {
		localHost = "127.0.0.1"
	}
	var opened protocol.ForwardOpenResult
	if err := s.doRequestTyped(&requestOptions{
		Channel: protocol.ChannelForward,
		Action:  "open",
		payload: &protocol.ForwardRequest{Host: remoteHost, Port: remotePort},
	}, &opened); err != nil {
		return nil, err
	}
	if strings.TrimSpace(opened.TunnelID) == "" {
		return nil, errors.New("agent did not return a tunnel id")
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(localHost, strconv.Itoa(localPort)))
	if err != nil {
		_ = s.closeTunnel(opened.TunnelID)
		return nil, fmt.Errorf("listen on local forward address: %w", err)
	}
	forward := &Forward{
		session:  s,
		tunnelID: opened.TunnelID,
		listener: listener,
		done:     make(chan struct{}),
		conns:    make(map[net.Conn]struct{}),
	}
	s.addForward(forward)
	forward.wg.Add(1)
	go forward.acceptLoop()
	return forward, nil
}

// LocalAddress returns the listener address, for example 127.0.0.1:51234.
func (f *Forward) LocalAddress() string {
	if f == nil || f.listener == nil {
		return ""
	}
	return f.listener.Addr().String()
}

// LocalPort returns the actual local TCP port.
func (f *Forward) LocalPort() int {
	if f == nil || f.listener == nil {
		return 0
	}
	if addr, ok := f.listener.Addr().(*net.TCPAddr); ok {
		return addr.Port
	}
	return 0
}

// Close stops accepting local connections, closes active local connections and
// asks the agent to remove the tunnel. It is idempotent.
func (f *Forward) Close() error {
	if f == nil {
		return nil
	}
	f.closeOnce.Do(func() {
		f.shutdownLocal()
		if f.session != nil && !f.session.IsClosed() {
			_ = f.session.closeTunnel(f.tunnelID)
		}
	})
	return nil
}

func (f *Forward) closeLocal() {
	f.localOnce.Do(func() {
		f.shutdownLocal()
	})
}

func (f *Forward) shutdownLocal() {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return
	}
	f.closed = true
	close(f.done)
	listener := f.listener
	conns := make([]net.Conn, 0, len(f.conns))
	for conn := range f.conns {
		conns = append(conns, conn)
	}
	f.mu.Unlock()
	if listener != nil {
		_ = listener.Close()
	}
	for _, conn := range conns {
		_ = conn.Close()
	}
	f.wg.Wait()
	if f.session != nil {
		f.session.removeForward(f)
	}
}

func (f *Forward) acceptLoop() {
	defer f.wg.Done()
	for {
		conn, err := f.listener.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		if f.closed {
			f.mu.Unlock()
			_ = conn.Close()
			return
		}
		f.conns[conn] = struct{}{}
		f.wg.Add(1)
		f.mu.Unlock()
		go func() {
			defer f.wg.Done()
			defer func() {
				f.mu.Lock()
				delete(f.conns, conn)
				f.mu.Unlock()
			}()
			f.handleConn(conn)
		}()
	}
}

func (f *Forward) handleConn(conn net.Conn) {
	stream, err := f.session.openTunnelStream()
	if err != nil {
		_ = conn.Close()
		return
	}
	defer stream.Close()
	id := protocol.NewID()
	connect := protocol.Message{
		Type:      protocol.MessageTypeRequest,
		ID:        id,
		Channel:   protocol.ChannelForward,
		Action:    "connect",
		SessionID: f.tunnelID,
		Payload:   []byte("{}"),
	}
	if err := stream.WriteMessage(&connect); err != nil {
		_ = conn.Close()
		return
	}
	response, err := stream.ReadMessage()
	if err != nil || response.Type != protocol.MessageTypeResponse || !response.OK {
		_ = conn.Close()
		return
	}
	_ = tunnel.Bridge(stream, conn, id)
}

func (s *Session) openTunnelStream() (*transport.Stream, error) {
	if s == nil {
		return nil, errors.New("session is not connected")
	}
	state := s.current.Load()
	if state == nil {
		return nil, errors.New("session is not connected")
	}
	stream, err := state.qconn.OpenStreamSync(state.qconn.Context())
	if err != nil {
		if state.qconn.Context().Err() != nil {
			s.handleTransportLoss(state, err)
		}
		return nil, fmt.Errorf("open tunnel stream: %w", err)
	}
	return stream, nil
}

func (s *Session) addForward(forward *Forward) {
	s.forwardMu.Lock()
	if s.forwards == nil {
		s.forwards = make(map[*Forward]struct{})
	}
	s.forwards[forward] = struct{}{}
	s.forwardMu.Unlock()
}

func (s *Session) removeForward(forward *Forward) {
	s.forwardMu.Lock()
	delete(s.forwards, forward)
	s.forwardMu.Unlock()
}

func (s *Session) closeTunnel(tunnelID string) error {
	if s == nil || s.current.Load() == nil || strings.TrimSpace(tunnelID) == "" {
		return errors.New("session or tunnel is not available")
	}
	return s.doRequestTyped(&requestOptions{
		Channel: protocol.ChannelForward,
		Action:  "close",
		payload: &protocol.ForwardRequest{TunnelID: tunnelID},
	}, nil)
}

func (s *Session) closeForwards() {
	s.forwardMu.Lock()
	forwards := make([]*Forward, 0, len(s.forwards))
	for forward := range s.forwards {
		forwards = append(forwards, forward)
	}
	s.forwardMu.Unlock()
	for _, forward := range forwards {
		forward.closeLocal()
	}
}
