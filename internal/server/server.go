// Package server implements the FoxEditor Agent QUIC service. The transport
// package owns TLS, token authentication, and streams; this package owns
// connection resources, event routing, and the channel handlers.
package server

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/tinylib/msgp/msgp"

	"github.com/foxterm/foxeditor-agent/internal/config"
	agentfs "github.com/foxterm/foxeditor-agent/internal/fs"
	"github.com/foxterm/foxeditor-agent/internal/lan"
	"github.com/foxterm/foxeditor-agent/internal/lsp"
	"github.com/foxterm/foxeditor-agent/internal/mdns"
	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/shellenv"
	"github.com/foxterm/foxeditor-agent/internal/task"
	"github.com/foxterm/foxeditor-agent/internal/terminal"
	"github.com/foxterm/foxeditor-agent/internal/transport"
)

var errSessionBound = errors.New("session already bound to another stream")

// Options configures a server.
type Options struct {
	// Version is the agent version.
	Version string
	// Logger defaults to a discard logger when nil.
	Logger *log.Logger
	// LSPRoot is the managed language-server directory.
	LSPRoot string
	// TLSDir is the self-signed TLS identity directory.
	TLSDir string
	// MDNS configures advertisement behavior.
	MDNS mdns.Options
	// AdvertiseIPs overrides the addresses published by mDNS (tests).
	AdvertiseIPs []net.IP
	// ConfigStore enables reloading token rotations from the configuration
	// file. It may be nil in tests and embedded usage.
	ConfigStore *config.Store
}

// Server is the FoxEditor Agent QUIC service.
type Server struct {
	cfg          *config.Config
	version      string
	logger       *log.Logger
	lspRoot      string
	tlsIdentity  *lan.Identity
	started      time.Time
	limiter      *transport.Limiter
	mdnsOptions  mdns.Options
	advertiseIPs []net.IP
	configStore  *config.Store
	token        string

	resolver      *lsp.Resolver
	installer     *lsp.Installer
	pool          *lsp.Pool
	fsManager     *agentfs.Manager
	terminal      *terminal.Manager
	tasks         *task.Runner
	processCtx    context.Context
	processCancel context.CancelFunc

	sessionsMu    sync.Mutex
	sessionStates map[string]*sessionState

	mu             sync.Mutex
	localListener  *transport.Listener
	remoteListener *transport.Listener
	advertiser     *mdns.Advertiser
	connections    map[*connection]struct{}
	localAddr      net.Addr
	remoteAddr     net.Addr
	mdnsActive     bool
	running        bool
	runCtx         context.Context
	runCancel      context.CancelFunc
	wg             sync.WaitGroup

	stopOnce sync.Once
}

// New creates a service. cfg must already have passed Validate.
func New(cfg *config.Config, opts Options) (*Server, error) {
	if cfg == nil {
		return nil, errors.New("config must not be nil")
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	copied := *cfg
	logger := opts.Logger
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	version := strings.TrimSpace(opts.Version)
	if version == "" {
		version = "dev"
	}
	lspRoot := strings.TrimSpace(opts.LSPRoot)
	tlsDir := strings.TrimSpace(opts.TLSDir)
	if lspRoot == "" || tlsDir == "" {
		dir, err := config.Dir()
		if err != nil {
			return nil, err
		}
		if lspRoot == "" {
			lspRoot = filepath.Join(dir, "lsp")
		}
		if tlsDir == "" {
			tlsDir = filepath.Join(dir, "tls")
		}
	}
	identity, err := lan.LoadOrCreate(tlsDir)
	if err != nil {
		return nil, fmt.Errorf("prepare TLS identity: %w", err)
	}
	processCtx, processCancel := context.WithCancel(context.Background())
	server := &Server{
		cfg:           &copied,
		version:       version,
		logger:        logger,
		lspRoot:       lspRoot,
		tlsIdentity:   identity,
		started:       time.Now().UTC(),
		limiter:       transport.NewLimiter(5, 60*time.Second),
		mdnsOptions:   opts.MDNS,
		advertiseIPs:  append([]net.IP(nil), opts.AdvertiseIPs...),
		configStore:   opts.ConfigStore,
		token:         copied.Token,
		connections:   make(map[*connection]struct{}),
		processCtx:    processCtx,
		processCancel: processCancel,
		sessionStates: make(map[string]*sessionState),
	}
	server.resolver = lsp.NewResolver(lspRoot, copied.LSP)
	server.installer = lsp.NewInstaller(lspRoot)
	server.pool = lsp.NewPool(server.resolver, server.onLSPEvent, 0)
	server.fsManager = agentfs.NewManager(server.onFSChange, shellenv.Home())
	server.terminal = terminal.NewManager(server.onTerminalEvent)
	server.tasks = task.NewRunner(server.onTaskEvent)
	return server, nil
}

// Start binds the local and optional remote QUIC listeners, starts mDNS
// advertisement, and begins accepting connections. Run wraps Start and waits
// for cancellation.
func (s *Server) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return errors.New("server already started")
	}
	s.mu.Unlock()

	tlsConfig := s.tlsIdentity.TLSConfig()
	localAddress := net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port))
	localListener, err := transport.Listen(localAddress, transport.ServerOptions{
		Token:     s.cfg.Token,
		TLSConfig: tlsConfig,
		Limiter:   s.limiter,
		Logger:    s.logger,
	})
	if err != nil {
		return fmt.Errorf("start local QUIC listener: %w", err)
	}
	var remoteListener *transport.Listener
	if s.cfg.LAN.Enabled {
		remoteAddress := net.JoinHostPort(s.cfg.LAN.Host, strconv.Itoa(s.cfg.LAN.Port))
		remoteListener, err = transport.Listen(remoteAddress, transport.ServerOptions{
			Token:     s.cfg.Token,
			TLSConfig: tlsConfig,
			Limiter:   s.limiter,
			Logger:    s.logger,
		})
		if err != nil {
			_ = localListener.Close()
			return fmt.Errorf("start LAN QUIC listener: %w", err)
		}
	}
	runCtx, runCancel := context.WithCancel(ctx)
	var advertiser *mdns.Advertiser
	if remoteListener != nil && s.cfg.MDNS.Enabled {
		advertiser, err = s.startMDNS(runCtx, localListener, remoteListener)
		if err != nil {
			s.logger.Printf("mDNS advertisement unavailable: %v", err)
		}
	}

	s.mu.Lock()
	s.localListener = localListener
	s.remoteListener = remoteListener
	s.advertiser = advertiser
	s.localAddr = localListener.Addr()
	if remoteListener != nil {
		s.remoteAddr = remoteListener.Addr()
	}
	s.mdnsActive = advertiser != nil
	s.running = true
	s.runCtx = runCtx
	s.runCancel = runCancel
	s.mu.Unlock()

	s.startSessionReaper(runCtx)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.acceptLoop(runCtx, localListener)
	}()
	if remoteListener != nil {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.acceptLoop(runCtx, remoteListener)
		}()
	}
	if s.configStore != nil {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.watchConfig(runCtx)
		}()
	}
	// Ensure cancellation from any caller also closes listeners and resources.
	go func() {
		<-runCtx.Done()
		s.Stop()
	}()

	s.logger.Printf("foxeditor-agent %s local QUIC: %s", s.version, localListener.Addr())
	if remoteListener != nil {
		s.logger.Printf("foxeditor-agent %s remote QUIC: %s", s.version, remoteListener.Addr())
	}
	if advertiser != nil {
		s.logger.Printf("mDNS advertised as %s", s.advertisedInstance())
	}
	return nil
}

func (s *Server) startMDNS(ctx context.Context, localListener, remoteListener *transport.Listener) (*mdns.Advertiser, error) {
	serverID := localListener.ServerID()
	fingerprint := localListener.Fingerprint()
	shortID := hex.EncodeToString(serverID[:4])
	remoteAddr, ok := remoteListener.Addr().(*net.UDPAddr)
	if !ok {
		return nil, errors.New("remote listener is not a UDP address")
	}
	txt := mdns.TXTForKeyValue(map[string]string{
		"id":    hex.EncodeToString(serverID[:]),
		"proto": strconv.Itoa(int(protocol.ProtocolVersionNumber)),
		"alpn":  protocol.ALPN,
		"fp":    hex.EncodeToString(fingerprint[:]),
		"caps":  s.featureCapabilities(),
		"v":     s.version,
	})
	service := mdns.Service{
		Instance: "FoxEditor-" + shortID,
		Host:     "foxeditor-" + shortID,
		Port:     remoteAddr.Port,
		TXT:      txt,
		IPs:      s.advertiseIPs,
	}
	options := s.mdnsOptions
	if options.Logger == nil {
		options.Logger = s.logger
	}
	return mdns.StartAdvertiser(ctx, service, options)
}

// UpdateToken replaces the authentication token on both listeners and closes
// active connections authenticated with the previous token.
func (s *Server) UpdateToken(token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return errors.New("token must not be empty")
	}
	s.mu.Lock()
	if token == s.token {
		s.mu.Unlock()
		return nil
	}
	s.token = token
	localListener := s.localListener
	remoteListener := s.remoteListener
	connections := make([]*connection, 0, len(s.connections))
	for conn := range s.connections {
		connections = append(connections, conn)
	}
	s.mu.Unlock()
	if localListener != nil {
		localListener.SetToken(token)
	}
	if remoteListener != nil {
		remoteListener.SetToken(token)
	}
	for _, conn := range connections {
		s.removeSessionsForConnection(conn)
		conn.close()
	}
	if len(connections) > 0 {
		s.logger.Printf("authentication token rotated; closed %d active connection(s)", len(connections))
	}
	return nil
}

func (s *Server) currentToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token
}

func (s *Server) watchConfig(ctx context.Context) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		s.logger.Printf("config watcher unavailable: %v", err)
		return
	}
	defer watcher.Close()
	directory := filepath.Dir(s.configStore.Path())
	if err := watcher.Add(directory); err != nil {
		s.logger.Printf("config watcher cannot watch %s: %v", directory, err)
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}
			if filepath.Base(event.Name) != config.ConfigFileName {
				continue
			}
			if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename) == 0 {
				continue
			}
			cfg, err := s.configStore.Load()
			if err != nil {
				s.logger.Printf("config reload failed: %v", err)
				continue
			}
			if cfg.Token == "" || cfg.Token == s.currentToken() {
				continue
			}
			if err := s.UpdateToken(cfg.Token); err != nil {
				s.logger.Printf("token reload failed: %v", err)
			}
		case err, ok := <-watcher.Errors:
			if !ok {
				return
			}
			s.logger.Printf("config watcher error: %v", err)
		}
	}
}

func (s *Server) advertisedInstance() string {
	return "FoxEditor-" + hex.EncodeToString(s.tlsIdentity.Fingerprint[:4])
}

func (s *Server) featureCapabilities() string {
	features := s.cfg.Features()
	order := []string{
		protocol.ChannelSystem,
		protocol.ChannelFS,
		protocol.ChannelLSP,
		protocol.ChannelTerminal,
		protocol.ChannelTask,
		protocol.ChannelInstaller,
	}
	out := make([]string, 0, len(order))
	for _, name := range order {
		if features[name] {
			out = append(out, name)
		}
	}
	return strings.Join(out, ",")
}

func (s *Server) acceptLoop(ctx context.Context, listener *transport.Listener) {
	for {
		qconn, err := listener.Accept(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, transport.ErrAuthFailed) || errors.Is(err, transport.ErrRateLimited) {
				continue
			}
			s.logger.Printf("QUIC accept stopped: %v", err)
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.serveConn(qconn)
		}()
	}
}

func (s *Server) serveConn(qconn *transport.Conn) {
	conn := newConnection(s, qconn)
	s.mu.Lock()
	s.connections[conn] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.connections, conn)
		s.mu.Unlock()
		conn.close()
	}()
	if err := conn.sendReady(); err != nil {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		conn.controlLoop()
	}()
	for {
		stream, err := qconn.AcceptStream(conn.ctx)
		if err != nil {
			return
		}
		streamClient := &client{connection: conn, stream: stream}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			streamClient.run()
		}()
	}
}

// Stop closes listeners, advertisement, and active connections. It is
// idempotent.
func (s *Server) Stop() {
	s.stopOnce.Do(func() {
		s.mu.Lock()
		cancel := s.runCancel
		localListener := s.localListener
		remoteListener := s.remoteListener
		advertiser := s.advertiser
		connections := make([]*connection, 0, len(s.connections))
		for conn := range s.connections {
			connections = append(connections, conn)
		}
		runCtx := s.runCtx
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if localListener != nil {
			_ = localListener.Close()
		}
		if remoteListener != nil {
			_ = remoteListener.Close()
		}
		if advertiser != nil {
			_ = advertiser.Close()
		}
		for _, conn := range connections {
			conn.close()
		}
		if runCtx != nil {
			<-runCtx.Done()
		}
		if s.processCancel != nil {
			s.processCancel()
		}
		s.wg.Wait()
		s.closeAllSessions()
		s.terminal.Close()
		s.pool.Close()
		s.tasks.Close()
		s.fsManager.Close()
	})
}

// Run starts the server and blocks until ctx is canceled.
func (s *Server) Run(ctx context.Context) error {
	if err := s.Start(ctx); err != nil {
		return err
	}
	<-ctx.Done()
	s.Stop()
	return nil
}

// LocalAddr returns the local QUIC listener address.
func (s *Server) LocalAddr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.localAddr
}

// RemoteAddr returns the LAN QUIC listener address, or nil when disabled.
func (s *Server) RemoteAddr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.remoteAddr
}

// MDNSActive reports whether the mDNS advertiser started.
func (s *Server) MDNSActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mdnsActive
}

// ServerID returns the stable server identifier derived from the TLS identity.
func (s *Server) ServerID() [16]byte {
	fingerprint := s.tlsIdentity.Fingerprint
	var out [16]byte
	copy(out[:], fingerprint[:16])
	return out
}

// Fingerprint returns the TLS certificate fingerprint.
func (s *Server) Fingerprint() [32]byte { return s.tlsIdentity.Fingerprint }

// connection owns the resources shared by all streams of one QUIC connection.
type connection struct {
	server    *Server
	qconn     *transport.Conn
	ctx       context.Context
	cancel    context.CancelFunc
	logger    *log.Logger
	resolver  *lsp.Resolver
	installer *lsp.Installer
	pool      *lsp.Pool
	fsManager *agentfs.Manager
	terminal  *terminal.Manager
	tasks     *task.Runner

	mu        sync.Mutex
	tunnels   map[string]forwardTarget
	closeOnce sync.Once
}

func newConnection(server *Server, qconn *transport.Conn) *connection {
	ctx, cancel := context.WithCancel(qconn.Context())
	conn := &connection{
		server:  server,
		qconn:   qconn,
		ctx:     ctx,
		cancel:  cancel,
		logger:  server.logger,
		tunnels: make(map[string]forwardTarget),
	}
	conn.resolver = server.resolver
	conn.installer = server.installer
	conn.pool = server.pool
	conn.fsManager = server.fsManager
	conn.terminal = server.terminal
	conn.tasks = server.tasks
	return conn
}

func (c *connection) close() {
	c.closeOnce.Do(func() {
		c.server.detachConnection(c)
		c.cancel()
		_ = c.qconn.Close()
	})
}

func (c *connection) bindSession(sessionID string, stream *transport.Stream) error {
	if strings.TrimSpace(sessionID) == "" {
		return errors.New("session id must not be empty")
	}
	_, err := c.server.attachSession(c, stream, sessionID, false)
	return err
}

func (c *connection) sendEvent(channel, action, sessionID, language, workspaceRoot string, payload any) {
	if sessionID != "" {
		c.server.sendEvent(channel, action, sessionID, language, workspaceRoot, payload)
		return
	}
	raw, err := encodeEventPayload(payload)
	if err != nil {
		c.logger.Printf("failed to encode %s/%s event: %v", channel, action, err)
		return
	}
	c.writeControlEvent(channel, action, sessionID, language, workspaceRoot, raw, protocol.PayloadFormatMsgp)
}

func (c *connection) writeControlEvent(channel, action, sessionID, language, workspaceRoot string, payload []byte, format uint8) {
	env := protocol.NewRawEnvelope(channel, action, sessionID, payload)
	env.Language = language
	env.WorkspaceRoot = workspaceRoot
	env.PayloadFormat = format
	message := protocol.EventMessage(env)
	if err := c.qconn.Control().WriteMessage(&message); err != nil {
		c.logger.Printf("failed to write %s/%s event: %v", channel, action, err)
	}
}

// sendEvent sequences and buffers an event for a logical session, then
// delivers it to the currently attached stream (if any).
func (s *Server) sendEvent(channel, action, sessionID, language, workspaceRoot string, payload any) {
	if sessionID == "" {
		s.logger.Printf("dropping %s/%s event without a session id", channel, action)
		return
	}
	raw, err := encodeEventPayload(payload)
	if err != nil {
		s.logger.Printf("failed to encode %s/%s event: %v", channel, action, err)
		return
	}
	s.publishEvent(channel, action, sessionID, language, workspaceRoot, raw, protocol.PayloadFormatMsgp)
}

func (s *Server) sendEventRaw(channel, action, sessionID, language, workspaceRoot string, payload []byte) {
	if sessionID == "" {
		s.logger.Printf("dropping raw %s/%s event without a session id", channel, action)
		return
	}
	s.publishEvent(channel, action, sessionID, language, workspaceRoot, payload, protocol.PayloadFormatJSON)
}

func (s *Server) publishEvent(channel, action, sessionID, language, workspaceRoot string, payload []byte, format uint8) {
	env := protocol.NewRawEnvelope(channel, action, sessionID, payload)
	env.Language = language
	env.WorkspaceRoot = workspaceRoot
	env.PayloadFormat = format
	message := protocol.EventMessage(env)
	s.publishSessionMessage(sessionID, &message)
}

func (c *connection) sendReady() error {
	info := c.systemHostInfo(true)
	raw, err := info.MarshalMsg(nil)
	if err != nil {
		return err
	}
	env := protocol.NewRawEnvelope(protocol.ChannelSystem, protocol.ActionReady, "", raw)
	env.PayloadFormat = protocol.PayloadFormatMsgp
	message := protocol.EventMessage(env)
	return c.qconn.Control().WriteMessage(&message)
}

func (c *connection) controlLoop() {
	for {
		message, err := c.qconn.Control().ReadMessage()
		if err != nil {
			return
		}
		switch message.Type {
		case protocol.MessageTypePing:
			_ = c.qconn.Control().WriteMessage(&protocol.Message{Type: protocol.MessageTypePong, Seq: message.Seq})
		case protocol.MessageTypeGoAway:
			return
		}
	}
}

// systemHostInfo returns the typed host metadata used by system/ready,
// system/info, system/auth and system/hello.
func (c *connection) systemHostInfo(authenticated bool) protocol.HostInfo {
	hostname, _ := os.Hostname()
	return protocol.HostInfo{
		OK:              true,
		Authenticated:   authenticated,
		AgentVersion:    c.server.version,
		ProtocolVersion: protocol.ProtocolVersion,
		Hostname:        hostname,
		OS:              runtime.GOOS,
		Arch:            runtime.GOARCH,
		PID:             os.Getpid(),
		StartedAt:       c.server.started,
		UptimeSeconds:   int64(time.Since(c.server.started).Seconds()),
		Features:        c.server.cfg.Features(),
	}
}

func (s *Server) onFSChange(batch agentfs.ChangeBatch) {
	if batch.Error != "" {
		s.sendEvent(protocol.ChannelFS, protocol.ActionError, batch.WatchID, "", batch.WorkspaceRoot, &protocol.FSErrorEvent{
			Code:    protocol.CodeWatchError,
			Message: batch.Error,
		})
		return
	}
	changes := make([]protocol.FSChange, len(batch.Changes))
	for i, change := range batch.Changes {
		changes[i] = protocol.FSChange{
			Path:         change.Path,
			RelativePath: change.RelativePath,
			Op:           change.Op,
		}
	}
	payload := &protocol.FSChangedEvent{
		OK:            true,
		WatchID:       batch.WatchID,
		WorkspaceRoot: batch.WorkspaceRoot,
		Path:          batch.Path,
		Changes:       changes,
		Time:          batch.Time,
	}
	s.sendEvent(protocol.ChannelFS, protocol.ActionChanged, batch.WatchID, "", batch.WorkspaceRoot, payload)
}

func (s *Server) onLSPEvent(ev lsp.Event) {
	switch ev.Type {
	case lsp.EventMessage:
		s.sendEventRaw(protocol.ChannelLSP, protocol.ActionMessage, ev.SessionID, ev.Language, ev.WorkspaceRoot, []byte(ev.Payload))
	case lsp.EventStderr:
		s.sendEvent(protocol.ChannelLSP, protocol.ActionStderr, ev.SessionID, ev.Language, ev.WorkspaceRoot, &protocol.LSPStderrEvent{OK: true, Text: ev.Text})
	case lsp.EventExit:
		s.sendEvent(protocol.ChannelLSP, protocol.ActionExit, ev.SessionID, ev.Language, ev.WorkspaceRoot, &protocol.LSPExitEvent{OK: true, ExitCode: ev.ExitCode, Signal: ev.Signal})
	case lsp.EventError:
		s.sendEvent(protocol.ChannelLSP, protocol.ActionError, ev.SessionID, ev.Language, ev.WorkspaceRoot, &protocol.ErrorResponse{
			Code:    protocol.CodeLSPError,
			Message: ev.Error,
		})
	}
}

func (s *Server) onTerminalEvent(ev terminal.Event) {
	switch ev.Type {
	case terminal.EventOutput:
		s.sendEvent(protocol.ChannelTerminal, protocol.ActionOutput, ev.SessionID, "", "", &protocol.TerminalOutputEvent{
			OK:       true,
			Data:     ev.Data,
			Encoding: "binary",
		})
	case terminal.EventExit:
		s.sendEvent(protocol.ChannelTerminal, protocol.ActionExit, ev.SessionID, "", "", &protocol.TerminalExitEvent{OK: true, ExitCode: ev.ExitCode, Signal: ev.Signal})
	}
}

func (s *Server) onTaskEvent(ev task.Event) {
	switch ev.Type {
	case task.EventOutput:
		s.sendEvent(protocol.ChannelTask, protocol.ActionOutput, ev.SessionID, "", "", &protocol.TaskOutputEvent{
			OK:       true,
			Stream:   ev.Stream,
			Data:     ev.Data,
			Encoding: "binary",
		})
	case task.EventExit:
		s.sendEvent(protocol.ChannelTask, protocol.ActionExit, ev.SessionID, "", "", &protocol.TaskExitEvent{OK: true, ExitCode: ev.ExitCode, Signal: ev.Signal})
	}
}

// client handles one QUIC stream. Its requests run in stream order.
type client struct {
	*connection
	stream       *transport.Stream
	boundSession string
	sessionMu    sync.Mutex
}

func (c *client) run() {
	defer c.stream.Close()
	first, err := c.stream.ReadMessage()
	if err != nil {
		return
	}
	if first.Type == protocol.MessageTypeRequest &&
		first.Channel == protocol.ChannelForward &&
		first.Action == "connect" {
		c.serveTunnel(first)
		return
	}
	c.handleRequest(first)
	for {
		message, err := c.stream.ReadMessage()
		if err != nil {
			return
		}
		c.handleRequest(message)
	}
}

func (c *client) handleRequest(message *protocol.Message) {
	if message == nil || message.Type != protocol.MessageTypeRequest {
		return
	}
	env := message.Envelope()
	if strings.TrimSpace(env.Channel) == "" || strings.TrimSpace(env.Action) == "" {
		c.fail(env, protocol.CodeInvalidRequest, "channel and action must not be empty")
		return
	}
	env.Channel = strings.TrimSpace(env.Channel)
	env.Action = strings.TrimSpace(env.Action)
	if !(env.Channel == protocol.ChannelSystem && env.Action == "resume") {
		if err := c.checkStreamBinding(env); err != nil {
			c.fail(env, protocol.CodeInvalidRequest, err.Error())
			return
		}
	}
	c.execute(env)
}

func (c *client) checkStreamBinding(env protocol.Envelope) error {
	c.sessionMu.Lock()
	bound := c.boundSession
	c.sessionMu.Unlock()
	if bound != "" && env.SessionID != "" && env.SessionID != bound {
		return fmt.Errorf("stream is bound to session %s, got %s", bound, env.SessionID)
	}
	if env.SessionID != "" {
		boundConn, existing := c.server.sessionBinding(env.SessionID)
		if boundConn != nil && (boundConn != c.connection || existing != c.stream) {
			return fmt.Errorf("session %s belongs to another stream", env.SessionID)
		}
	}
	return nil
}

func (c *client) bindSession(sessionID string) error {
	if err := c.connection.bindSession(sessionID, c.stream); err != nil {
		return err
	}
	c.sessionMu.Lock()
	defer c.sessionMu.Unlock()
	if c.boundSession != "" && c.boundSession != sessionID {
		return fmt.Errorf("stream already bound to session %s", c.boundSession)
	}
	c.boundSession = sessionID
	return nil
}

func (c *client) execute(env protocol.Envelope) {
	defer func() {
		if recovered := recover(); recovered != nil {
			c.server.logger.Printf("panic while handling %s/%s: %v", env.Channel, env.Action, recovered)
			c.fail(env, protocol.CodeInternal, "The agent encountered an internal error while handling the request.")
		}
	}()
	switch env.Channel {
	case protocol.ChannelSystem, protocol.ChannelFS, protocol.ChannelLSP, protocol.ChannelInstaller, protocol.ChannelTerminal, protocol.ChannelTask, protocol.ChannelForward:
		if env.Channel != protocol.ChannelSystem && !c.server.cfg.Enabled(env.Channel) {
			c.fail(env, protocol.CodeFeatureDisabled, "feature is disabled by configuration: "+env.Channel)
			return
		}
	default:
		c.fail(env, protocol.CodeUnsupportedChannel, "unsupported channel: "+env.Channel)
		return
	}
	switch env.Channel {
	case protocol.ChannelSystem:
		c.handleSystem(env)
	case protocol.ChannelFS:
		c.handleFS(env)
	case protocol.ChannelLSP:
		c.handleLSP(env)
	case protocol.ChannelInstaller:
		c.handleInstaller(env)
	case protocol.ChannelTerminal:
		c.handleTerminal(env)
	case protocol.ChannelTask:
		c.handleTask(env)
	case protocol.ChannelForward:
		c.handleForward(env)
	}
}

func (c *client) respond(env protocol.Envelope, payload any) {
	marshaler, ok := payload.(msgp.Marshaler)
	if !ok {
		c.fail(env, protocol.CodeInternal, "response payload does not support msgp")
		return
	}
	raw, err := marshaler.MarshalMsg(nil)
	if err != nil {
		c.fail(env, protocol.CodeInternal, "failed to encode response payload")
		return
	}
	response := env
	response.PayloadFormat = protocol.PayloadFormatMsgp
	response.Payload = raw
	message := protocol.ResponseMessage(response)
	message.OK = true
	if err := c.stream.WriteMessage(&message); err != nil {
		c.logger.Printf("failed to write %s/%s response: %v", env.Channel, env.Action, err)
	}
}

func (c *client) fail(env protocol.Envelope, code, errorMessage string) {
	response := env
	if response.Channel == "" {
		response.Channel = protocol.ChannelSystem
	}
	if response.Action == "" {
		response.Action = protocol.ActionError
	}
	if errorMessage == "" {
		errorMessage = protocol.DefaultErrorMessage(code)
	}
	raw, _ := (&protocol.ErrorResponse{Code: code, Message: errorMessage}).MarshalMsg(nil)
	response.PayloadFormat = protocol.PayloadFormatMsgp
	response.Payload = raw
	responseMessage := protocol.ResponseMessage(response)
	responseMessage.ErrorCode = code
	responseMessage.ErrorMessage = errorMessage
	if err := c.stream.WriteMessage(&responseMessage); err != nil {
		c.logger.Printf("failed to write error response: %v", err)
	}
}

func (c *client) event(channel, action, sessionID, language, workspaceRoot string, payload any) {
	c.connection.sendEvent(channel, action, sessionID, language, workspaceRoot, payload)
}
