// Package server implements the FoxEditor Agent HTTP/WebSocket service: Bearer token
// authentication, per-source-IP login brute-force rate limiting, multiplexing over a
// single connection, and routing for the six channels.
package server

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/foxterm/foxeditor-agent/internal/config"
	"github.com/foxterm/foxeditor-agent/internal/discovery"
	agentfs "github.com/foxterm/foxeditor-agent/internal/fs"
	"github.com/foxterm/foxeditor-agent/internal/lan"
	"github.com/foxterm/foxeditor-agent/internal/lsp"
	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/shellenv"
	"github.com/foxterm/foxeditor-agent/internal/task"
	"github.com/foxterm/foxeditor-agent/internal/terminal"
)

const (
	// maxWSMessageBytes is the maximum size of a single inbound WebSocket message. It must
	// accommodate the Base64 encoding of a 64 MiB file and raw LSP messages of up to 128 MiB.
	maxWSMessageBytes = 160 << 20
	// authMaxFailures is the number of consecutive authentication failures that triggers an IP lockout.
	authMaxFailures = 5
	// authLockDuration is how long access is blocked after a lockout is triggered.
	authLockDuration = 60 * time.Second
	// Heartbeat configuration: the client must reply with a pong within pongWait,
	// otherwise the connection is closed.
	pongWait     = 60 * time.Second
	pingPeriod   = 25 * time.Second
	writeWait    = 30 * time.Second
	clientOutBuf = 512
	laneBuf      = 512
	handlerWait  = 5 * time.Second
)

// Options contains optional parameters for creating a Server.
type Options struct {
	// Version is the agent version, injected at build time via -ldflags.
	Version string
	// Logger defaults to a logger that discards all output when nil.
	Logger *log.Logger
	// LSPRoot is the managed language server root directory; when empty, <config dir>/lsp is used.
	LSPRoot string
	// TLSDir is the directory holding the LAN TLS certificate and key; when
	// empty, <config dir>/tls is used.
	TLSDir string
}

// Server is the foxeditor-agent WebSocket service.
type Server struct {
	cfg         *config.Config
	version     string
	logger      *log.Logger
	lspRoot     string
	tlsIdentity *lan.Identity
	started     time.Time

	upgrader websocket.Upgrader
	limiter  *authLimiter
	handler  http.Handler

	mu      sync.Mutex
	clients map[*client]struct{}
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
	if lspRoot == "" || (copied.LAN.Enabled && tlsDir == "") {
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
	var tlsIdentity *lan.Identity
	if copied.LAN.Enabled {
		identity, err := lan.LoadOrCreate(tlsDir)
		if err != nil {
			return nil, fmt.Errorf("failed to prepare LAN TLS identity: %w", err)
		}
		tlsIdentity = identity
	}
	s := &Server{
		cfg:         &copied,
		version:     version,
		logger:      logger,
		lspRoot:     lspRoot,
		tlsIdentity: tlsIdentity,
		started:     time.Now().UTC(),
		clients:     make(map[*client]struct{}),
		upgrader: websocket.Upgrader{
			ReadBufferSize:  16 << 10,
			WriteBufferSize: 16 << 10,
			// Authentication relies on the Authorization header, which the browser WebSocket
			// API cannot set, so the native desktop client's own Origin is permitted here.
			CheckOrigin: func(*http.Request) bool { return true },
		},
		limiter: newAuthLimiter(authMaxFailures, authLockDuration, time.Now),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", s.handleWS)
	mux.HandleFunc("/healthz", s.handleHealth)
	s.handler = mux
	return s, nil
}

// Handler returns the HTTP routes, for tests or embedding.
func (s *Server) Handler() http.Handler { return s.handler }

// Run listens on the configured address and serves until ctx is canceled. On
// cancellation it stops accepting new connections, closes all WebSocket clients, and
// reaps terminal, task, and LSP child processes.
func (s *Server) Run(ctx context.Context) error {
	localAddr := net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port))
	localListener, err := net.Listen("tcp", localAddr)
	if err != nil {
		return fmt.Errorf("listen on %s failed: %w", localAddr, err)
	}

	var lanListener net.Listener
	if s.cfg.LAN.Enabled {
		if s.tlsIdentity == nil {
			_ = localListener.Close()
			return errors.New("LAN TLS identity is not initialized")
		}
		lanAddr := net.JoinHostPort(s.cfg.LAN.Host, strconv.Itoa(s.cfg.LAN.Port))
		rawLANListener, listenErr := net.Listen("tcp", lanAddr)
		if listenErr != nil {
			_ = localListener.Close()
			return fmt.Errorf("listen on LAN %s failed: %w", lanAddr, listenErr)
		}
		lanListener = tls.NewListener(rawLANListener, s.tlsIdentity.TLSConfig())
	}

	var discoveryConn *net.UDPConn
	var discoveryServer *discovery.Server
	if s.cfg.LAN.Enabled && s.cfg.LAN.DiscoveryEnabled {
		hostname, _ := os.Hostname()
		responder, newErr := discovery.NewServer(discovery.ServerOptions{
			Token:       s.cfg.Token,
			Version:     s.version,
			Hostname:    hostname,
			TLSPort:     s.cfg.LAN.Port,
			Fingerprint: s.tlsIdentity.Fingerprint,
			Logger:      s.logger,
		})
		if newErr != nil {
			if lanListener != nil {
				_ = lanListener.Close()
			}
			_ = localListener.Close()
			return fmt.Errorf("initialize LAN discovery: %w", newErr)
		}
		// Bind UDP discovery on all interfaces so IPv4 broadcast queries are
		// received even when the LAN TLS listener uses one specific interface.
		conn, listenErr := discovery.Listen("0.0.0.0", s.cfg.LAN.DiscoveryPort)
		if listenErr != nil {
			if lanListener != nil {
				_ = lanListener.Close()
			}
			_ = localListener.Close()
			return fmt.Errorf("start LAN discovery listener: %w", listenErr)
		}
		discoveryServer = responder
		discoveryConn = conn
	}

	httpServer := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	s.logger.Printf("foxeditor-agent %s started, listening on ws://%s/ws", s.version, localListener.Addr().String())
	if lanListener != nil {
		s.logger.Printf("LAN TLS listener: wss://%s/ws (TLS fingerprint %s)", lanListener.Addr().String(), s.tlsIdentity.FingerprintHex())
	}
	if discoveryConn != nil {
		s.logger.Printf("LAN discovery: UDP %s", discoveryConn.LocalAddr().String())
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	var wg sync.WaitGroup
	errCh := make(chan error, 3)
	start := func(name string, serve func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := serve(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				select {
				case errCh <- fmt.Errorf("%s: %w", name, err):
				default:
				}
			}
		}()
	}
	start("local listener", func() error { return httpServer.Serve(localListener) })
	if lanListener != nil {
		start("LAN listener", func() error { return httpServer.Serve(lanListener) })
	}
	if discoveryConn != nil && discoveryServer != nil {
		start("LAN discovery", func() error { return discoveryServer.Serve(runCtx, discoveryConn) })
	}

	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-errCh:
		cancelRun()
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	_ = httpServer.Shutdown(shutdownCtx)
	cancelShutdown()
	s.closeClients()
	cancelRun()
	if discoveryConn != nil {
		_ = discoveryConn.Close()
	}
	wg.Wait()
	return runErr
}

// closeClients closes all active WebSocket connections and triggers their resource cleanup.
func (s *Server) closeClients() {
	s.mu.Lock()
	clients := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.Unlock()
	for _, c := range clients {
		c.shutdown()
	}
}

func (s *Server) register(c *client) {
	s.mu.Lock()
	s.clients[c] = struct{}{}
	s.mu.Unlock()
}

func (s *Server) unregister(c *client) {
	s.mu.Lock()
	delete(s.clients, c)
	s.mu.Unlock()
}

// handleHealth serves a lightweight health check that requires no authentication and
// leaks no secrets or host details.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	body, _ := json.Marshal(map[string]any{
		"ok":      true,
		"service": "foxeditor-agent",
		"version": s.version,
		"time":    time.Now().UTC(),
	})
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(body)
}

// validAuthorization strictly validates a single Authorization: Bearer <token> header.
func (s *Server) validAuthorization(r *http.Request) bool {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return false
	}
	parts := strings.Fields(values[0])
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(parts[1]), []byte(s.cfg.Token)) == 1
}

// handleWS performs authentication, rate limiting, and the WebSocket upgrade.
func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	ip := sourceIP(r)
	if locked, retryAfter := s.limiter.locked(ip); locked {
		writeHTTPError(w, http.StatusTooManyRequests, protocol.CodeRateLimited, "Too many failed authentication attempts. Try again later.", retryAfter, true)
		return
	}
	if !s.validAuthorization(r) {
		s.limiter.failure(ip)
		writeHTTPError(w, http.StatusUnauthorized, protocol.CodeUnauthorized, "Missing or invalid Bearer token.", 0, true)
		return
	}
	s.limiter.success(ip)

	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		// Upgrade has already written the error to the response, so no additional HTTP response is needed.
		return
	}
	c := newClient(s, conn)
	s.register(c)
	defer s.unregister(c)
	c.run()
}

// writeHTTPError returns a JSON error before the WebSocket upgrade and sets
// rate-limit/authentication headers.
func writeHTTPError(w http.ResponseWriter, status int, code, message string, retryAfter time.Duration, unauthorized bool) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if unauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	if retryAfter > 0 {
		seconds := int(math.Ceil(retryAfter.Seconds()))
		if seconds < 1 {
			seconds = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(protocol.NewErrorPayload(code, message))
}

// sourceIP returns the TCP peer IP. X-Forwarded-For is deliberately not trusted, so
// attackers cannot spoof their source address and bypass the per-IP login limiter.
func sourceIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

// authLimiter records the consecutive failure count and lockout deadline for each source IP.
type authLimiter struct {
	maxFailures  int
	lockDuration time.Duration
	now          func() time.Time

	mu      sync.Mutex
	entries map[string]*authAttempt
}

type authAttempt struct {
	failures    int
	lockedUntil time.Time
}

func newAuthLimiter(maxFailures int, lockDuration time.Duration, now func() time.Time) *authLimiter {
	if now == nil {
		now = time.Now
	}
	return &authLimiter{
		maxFailures:  maxFailures,
		lockDuration: lockDuration,
		now:          now,
		entries:      make(map[string]*authAttempt),
	}
}

// locked reports whether the IP is locked out and returns the remaining duration.
// Expired entries are removed.
func (l *authLimiter) locked(ip string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	attempt, ok := l.entries[ip]
	if !ok {
		return false, 0
	}
	now := l.now()
	if attempt.lockedUntil.IsZero() {
		return false, 0
	}
	if now.Before(attempt.lockedUntil) {
		return true, attempt.lockedUntil.Sub(now)
	}
	delete(l.entries, ip)
	return false, 0
}

// failure increments the failure count; once the threshold is reached it locks the IP
// and resets the count.
func (l *authLimiter) failure(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	attempt, ok := l.entries[ip]
	if !ok {
		attempt = &authAttempt{}
		l.entries[ip] = attempt
	}
	// If a previous lockout has expired, counting restarts from zero.
	if !attempt.lockedUntil.IsZero() && !now.Before(attempt.lockedUntil) {
		attempt.lockedUntil = time.Time{}
		attempt.failures = 0
	}
	attempt.failures++
	if attempt.failures >= l.maxFailures {
		attempt.failures = 0
		attempt.lockedUntil = now.Add(l.lockDuration)
	}
	if len(l.entries) > 4096 {
		for key, entry := range l.entries {
			if !entry.lockedUntil.IsZero() && !now.Before(entry.lockedUntil) {
				delete(l.entries, key)
			}
		}
	}
}

// success clears the IP's failure record.
func (l *authLimiter) success(ip string) {
	l.mu.Lock()
	delete(l.entries, ip)
	l.mu.Unlock()
}

// client represents one WebSocket connection and its resources for the six channels.
type client struct {
	server *Server
	conn   *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc
	out    chan protocol.Envelope

	closeOnce    sync.Once
	overflowOnce sync.Once
	wg           sync.WaitGroup

	resolver  *lsp.Resolver
	installer *lsp.Installer
	pool      *lsp.Pool
	fsManager *agentfs.Manager
	terminal  *terminal.Manager
	tasks     *task.Runner

	laneMu sync.Mutex
	lanes  map[string]chan protocol.Envelope
}

// newClient creates the connection context, each channel manager, and the ordered
// execution queues.
func newClient(server *Server, conn *websocket.Conn) *client {
	ctx, cancel := context.WithCancel(context.Background())
	c := &client{
		server: server,
		conn:   conn,
		ctx:    ctx,
		cancel: cancel,
		out:    make(chan protocol.Envelope, clientOutBuf),
		lanes:  make(map[string]chan protocol.Envelope),
	}
	c.resolver = lsp.NewResolver(server.lspRoot, server.cfg.LSP)
	c.installer = lsp.NewInstaller(server.lspRoot)
	c.pool = lsp.NewPool(c.resolver, c.onLSPEvent, 0)
	c.fsManager = agentfs.NewManager(c.onFSChange, shellenv.Home())
	c.terminal = terminal.NewManager(c.onTerminalEvent)
	c.tasks = task.NewRunner(c.onTaskEvent)
	return c
}

// run starts the write goroutine, the read loop, and lifecycle cleanup. It blocks
// until the connection is closed.
func (c *client) run() {
	c.conn.SetReadLimit(maxWSMessageBytes)
	_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(pongWait))
	})
	go c.writePump()
	c.sendReady()
	c.readLoop()
	c.shutdown()

	done := make(chan struct{})
	go func() {
		c.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(handlerWait):
		c.server.logger.Printf("timed out waiting for connection handler goroutines to exit; continuing cleanup")
	}
}

// readLoop continuously reads JSON envelopes and dispatches them. Protocol parse
// errors do not close the connection.
func (c *client) readLoop() {
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		var env protocol.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			c.fail(protocol.Envelope{}, protocol.CodeInvalidRequest, "message is not a valid Envelope JSON: "+err.Error())
			continue
		}
		env.Payload = protocol.NormalizePayload(env.Payload)
		if string(env.Payload) == "null" {
			env.Payload = protocol.EmptyPayload()
		}
		if strings.TrimSpace(env.Channel) == "" || strings.TrimSpace(env.Action) == "" {
			c.fail(env, protocol.CodeInvalidRequest, "channel and action must not be empty")
			continue
		}
		env.Channel = strings.TrimSpace(env.Channel)
		env.Action = strings.TrimSpace(env.Action)
		c.dispatch(env)
	}
}

// dispatch places a request into an ordered queue or runs it in its own goroutine.
// LSP, terminal, and task actions for the same sessionId run serially to preserve the
// order of initialization, input, cancellation, and similar operations; slow operations
// such as file listing, installation, and doctor run concurrently.
func (c *client) dispatch(env protocol.Envelope) {
	if key := laneKey(env); key != "" {
		c.enqueueLane(key, env)
		return
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.execute(env)
	}()
}

// laneKey returns the queue whose actions must run serially. An empty string means no
// queuing is needed.
func laneKey(env protocol.Envelope) string {
	if env.SessionID == "" {
		// create/start actions without an explicit sessionId get an ID generated by the
		// server, so the queue cannot be determined in advance; the client should wait for
		// their response before sending follow-up actions.
		return ""
	}
	switch env.Channel {
	case protocol.ChannelLSP:
		switch env.Action {
		case "start", "open", "spawn", "message", "send", "request", "notify", "stop", "close":
			return "lsp:" + env.SessionID
		}
	case protocol.ChannelTerminal:
		switch env.Action {
		case "create", "open", "start", "input", "resize", "close":
			return "terminal:" + env.SessionID
		}
	case protocol.ChannelTask:
		switch env.Action {
		case "run", "start", "exec", "cancel":
			return "task:" + env.SessionID
		}
	}
	return ""
}

// enqueueLane adds a request to the ordered lane for its session. A full lane applies
// backpressure to the read loop.
func (c *client) enqueueLane(key string, env protocol.Envelope) {
	c.laneMu.Lock()
	lane, ok := c.lanes[key]
	if !ok {
		lane = make(chan protocol.Envelope, laneBuf)
		c.lanes[key] = lane
		c.wg.Add(1)
		go c.laneWorker(lane)
	}
	c.laneMu.Unlock()
	select {
	case lane <- env:
	case <-c.ctx.Done():
	}
}

// laneWorker executes the actions for one session in order.
func (c *client) laneWorker(lane <-chan protocol.Envelope) {
	defer c.wg.Done()
	for {
		select {
		case <-c.ctx.Done():
			return
		case env := <-lane:
			if c.ctx.Err() != nil {
				return
			}
			c.execute(env)
		}
	}
}

// execute runs a single request under recover, ensuring a panic in one handler cannot
// take down the service.
func (c *client) execute(env protocol.Envelope) {
	defer func() {
		if recovered := recover(); recovered != nil {
			c.server.logger.Printf("panic while handling %s/%s: %v\n%s", env.Channel, env.Action, recovered, debug.Stack())
			c.fail(env, protocol.CodeInternal, "The agent encountered an internal error while handling the request.")
		}
	}()
	switch env.Channel {
	case protocol.ChannelSystem, protocol.ChannelFS, protocol.ChannelLSP, protocol.ChannelInstaller, protocol.ChannelTerminal, protocol.ChannelTask:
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
	}
}

// shutdown idempotently closes the connection and all channel resources. It may be
// called concurrently from callbacks or execution goroutines, so it does not wait for
// handler goroutines, avoiding mutual waiting with output-reader goroutines.
func (c *client) shutdown() {
	c.closeOnce.Do(func() {
		c.cancel()
		_ = c.conn.Close()
		c.terminal.Close()
		c.pool.Close()
		c.tasks.Close()
		c.fsManager.Close()
	})
}

// writePump is the only goroutine allowed to write WebSocket data frames and is
// responsible for sending periodic pings.
func (c *client) writePump() {
	ticker := time.NewTicker(pingPeriod)
	defer ticker.Stop()
	for {
		select {
		case env := <-c.out:
			payload, err := marshalEnvelope(env)
			if err != nil {
				c.server.logger.Printf("failed to marshal WebSocket message: %v", err)
				continue
			}
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.TextMessage, payload); err != nil {
				go c.shutdown()
				return
			}
		case <-ticker.C:
			if err := c.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeWait)); err != nil {
				go c.shutdown()
				return
			}
		case <-c.ctx.Done():
			return
		}
	}
}

// marshalEnvelope manually assembles the envelope JSON, inserting payload as raw bytes
// to avoid encoding/json compacting whitespace or escaping characters in LSP payloads.
// This guarantees that message bodies read from an LSP process's stdout remain
// byte-for-byte raw in the WebSocket envelope.
func marshalEnvelope(env protocol.Envelope) ([]byte, error) {
	if len(env.Payload) == 0 {
		env.Payload = protocol.EmptyPayload()
	}
	if !json.Valid(env.Payload) {
		return nil, errors.New("envelope payload is not valid JSON")
	}
	// Only the metadata fields use standard encoding; payload is inserted raw before the
	// final closing brace.
	meta := struct {
		ID            string `json:"id,omitempty"`
		Channel       string `json:"channel"`
		Action        string `json:"action"`
		SessionID     string `json:"sessionId,omitempty"`
		Language      string `json:"language,omitempty"`
		WorkspaceRoot string `json:"workspaceRoot,omitempty"`
	}{
		ID:            env.ID,
		Channel:       env.Channel,
		Action:        env.Action,
		SessionID:     env.SessionID,
		Language:      env.Language,
		WorkspaceRoot: env.WorkspaceRoot,
	}
	head, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	if len(head) == 0 || head[len(head)-1] != '}' {
		return nil, errors.New("unable to construct WebSocket envelope")
	}
	// head ends with '}'; drop it and append ,"payload": <raw> }.
	head = append(head[:len(head)-1], []byte(`,"payload":`)...)
	head = append(head, env.Payload...)
	head = append(head, '}')
	return head, nil
}

// enqueue puts an envelope into the send queue. If the queue is full, the connection is
// closed asynchronously so a slow client cannot exhaust memory.
func (c *client) enqueue(env protocol.Envelope) bool {
	if len(env.Payload) == 0 {
		env.Payload = protocol.EmptyPayload()
	}
	select {
	case c.out <- env:
		return true
	case <-c.ctx.Done():
		return false
	default:
		c.overflowOnce.Do(func() {
			c.server.logger.Printf("client send queue is full; closing connection")
		})
		go c.shutdown()
		return false
	}
}

// fail returns an error response with the same id and channel/action.
func (c *client) fail(env protocol.Envelope, code, message string) {
	response := env
	if response.Channel == "" {
		response.Channel = protocol.ChannelSystem
	}
	if response.Action == "" {
		response.Action = protocol.ActionError
	}
	raw, _ := json.Marshal(protocol.NewErrorPayload(code, message))
	response.Payload = raw
	c.enqueue(response)
}

// respond returns a success response. The payload already contains "ok": true.
func (c *client) respond(env protocol.Envelope, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		c.fail(env, protocol.CodeInternal, "failed to marshal response")
		return
	}
	response := env
	response.Payload = raw
	c.enqueue(response)
}

// event sends an unsolicited event. Events carry no id and are correlated by
// channel/action/sessionId.
func (c *client) event(channel, action, sessionID, language, workspaceRoot string, payload any) {
	env := protocol.Envelope{
		Channel:       channel,
		Action:        action,
		SessionID:     sessionID,
		Language:      language,
		WorkspaceRoot: workspaceRoot,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		c.server.logger.Printf("failed to marshal %s/%s event: %v", channel, action, err)
		return
	}
	env.Payload = raw
	c.enqueue(env)
}

// eventRaw sends an event carrying a raw JSON payload (used for exact LSP message forwarding).
func (c *client) eventRaw(channel, action, sessionID, language, workspaceRoot string, payload json.RawMessage) {
	env := protocol.NewRawEnvelope(channel, action, sessionID, payload)
	env.Language = language
	env.WorkspaceRoot = workspaceRoot
	c.enqueue(env)
}

// sendReady immediately sends the handshake-ready event after the connection is established.
func (c *client) sendReady() {
	c.event(protocol.ChannelSystem, protocol.ActionReady, "", "", "", c.systemPayload(true))
}

// systemPayload builds the host information and feature-toggle state. It never includes
// the token.
func (c *client) systemPayload(authenticated bool) map[string]any {
	hostname, _ := os.Hostname()
	return map[string]any{
		"ok":              true,
		"authenticated":   authenticated,
		"agentVersion":    c.server.version,
		"protocolVersion": protocol.ProtocolVersion,
		"hostname":        hostname,
		"os":              runtime.GOOS,
		"arch":            runtime.GOARCH,
		"pid":             os.Getpid(),
		"startedAt":       c.server.started,
		"uptimeSeconds":   int64(time.Since(c.server.started).Seconds()),
		"features":        c.server.cfg.Features(),
	}
}

// onFSChange converts a file-watch batch into fs changed / error events.
func (c *client) onFSChange(batch agentfs.ChangeBatch) {
	if batch.Error != "" {
		c.event(protocol.ChannelFS, protocol.ActionError, batch.WatchID, "", batch.WorkspaceRoot, protocol.NewErrorPayload(protocol.CodeWatchError, batch.Error))
		return
	}
	payload := fsChangedPayload{
		OK:            true,
		WatchID:       batch.WatchID,
		WorkspaceRoot: batch.WorkspaceRoot,
		Path:          batch.Path,
		Changes:       batch.Changes,
		Time:          batch.Time,
	}
	c.event(protocol.ChannelFS, protocol.ActionChanged, batch.WatchID, "", batch.WorkspaceRoot, payload)
}

// fsChangedPayload is the payload of the fs changed event.
type fsChangedPayload struct {
	OK            bool             `json:"ok"`
	WatchID       string           `json:"watchId"`
	WorkspaceRoot string           `json:"workspaceRoot"`
	Path          string           `json:"path"`
	Changes       []agentfs.Change `json:"changes"`
	Time          time.Time        `json:"time"`
}

// onLSPEvent converts LSP process pool events into lsp channel events.
func (c *client) onLSPEvent(ev lsp.Event) {
	switch ev.Type {
	case lsp.EventMessage:
		c.eventRaw(protocol.ChannelLSP, protocol.ActionMessage, ev.SessionID, ev.Language, ev.WorkspaceRoot, ev.Payload)
	case lsp.EventStderr:
		c.event(protocol.ChannelLSP, protocol.ActionStderr, ev.SessionID, ev.Language, ev.WorkspaceRoot, textEventPayload{OK: true, Text: ev.Text})
	case lsp.EventExit:
		c.event(protocol.ChannelLSP, protocol.ActionExit, ev.SessionID, ev.Language, ev.WorkspaceRoot, exitEventPayload{OK: true, ExitCode: ev.ExitCode, Signal: ev.Signal})
	case lsp.EventError:
		c.event(protocol.ChannelLSP, protocol.ActionError, ev.SessionID, ev.Language, ev.WorkspaceRoot, protocol.NewErrorPayload(protocol.CodeLSPError, ev.Error))
	}
}

// onTerminalEvent pushes terminal output and exit events. Terminal output uses Base64
// so arbitrary bytes are safe.
func (c *client) onTerminalEvent(ev terminal.Event) {
	switch ev.Type {
	case terminal.EventOutput:
		c.event(protocol.ChannelTerminal, protocol.ActionOutput, ev.SessionID, "", "", outputEventPayload{
			OK:       true,
			Data:     base64.StdEncoding.EncodeToString(ev.Data),
			Encoding: "base64",
		})
	case terminal.EventExit:
		c.event(protocol.ChannelTerminal, protocol.ActionExit, ev.SessionID, "", "", exitEventPayload{OK: true, ExitCode: ev.ExitCode, Signal: ev.Signal})
	}
}

// onTaskEvent pushes task output and exit events.
func (c *client) onTaskEvent(ev task.Event) {
	switch ev.Type {
	case task.EventOutput:
		c.event(protocol.ChannelTask, protocol.ActionOutput, ev.SessionID, "", "", outputEventPayload{
			OK:       true,
			Stream:   ev.Stream,
			Data:     base64.StdEncoding.EncodeToString(ev.Data),
			Encoding: "base64",
		})
	case task.EventExit:
		c.event(protocol.ChannelTask, protocol.ActionExit, ev.SessionID, "", "", exitEventPayload{OK: true, ExitCode: ev.ExitCode, Signal: ev.Signal})
	}
}

// textEventPayload is the payload for text events such as stderr.
type textEventPayload struct {
	OK   bool   `json:"ok"`
	Text string `json:"text"`
}

// exitEventPayload is the payload for exit events.
type exitEventPayload struct {
	OK       bool   `json:"ok"`
	ExitCode int    `json:"exitCode"`
	Signal   string `json:"signal,omitempty"`
}

// outputEventPayload is the payload for terminal/task output events.
type outputEventPayload struct {
	OK       bool   `json:"ok"`
	Stream   string `json:"stream,omitempty"`
	Data     string `json:"data"`
	Encoding string `json:"encoding"`
}
