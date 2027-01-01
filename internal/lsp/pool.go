// Package lsp implements the process pool. Each session owns an independent
// LSP stdio subprocess, so different workspaces and languages can run in
// parallel over the same agent; all messages are forwarded over QUIC streams
// as raw JSON-RPC payloads, and the process side reads and writes strictly as
// Content-Length frames.
package lsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/foxterm/foxeditor-agent/internal/config"
	"github.com/foxterm/foxeditor-agent/internal/shellenv"
)

// The following limits prevent a misbehaving server or client from consuming
// unbounded memory.
const (
	// MaxLSPMessageBytes is the maximum size in bytes of a single LSP payload.
	MaxLSPMessageBytes = 128 << 20
	// maxLSPHeaderBytes is the maximum size in bytes of the LSP header block.
	maxLSPHeaderBytes = 64 << 10
	// defaultPoolLimit is the default number of concurrent LSP processes allowed
	// per connection.
	defaultPoolLimit = 16
	// Outbound client→server messages are queued per session so a blocked
	// stdin write never holds the client stream. The normal queue is bounded;
	// cancellation messages use a separate priority lane.
	maxOutboundQueueItems = 4096
	maxOutboundQueueBytes = 32 << 20
	// Metadata needed to cancel an unsent request is only parsed for normal
	// sized messages. Large notifications such as didOpen have no request id.
	maxOutboundMetadataBytes = 64 << 10
)

type outboundMessage struct {
	frame []byte
	id    []byte
}

// Event types.
const (
	EventMessage = "message"
	EventStderr  = "stderr"
	EventExit    = "exit"
	EventError   = "error"
)

// Configuration source identifiers.
const (
	SourceConfig  = "config"
	SourceManaged = "managed"
	SourcePath    = "path"
)

// Resolved holds the resolved language server startup information.
type Resolved struct {
	Language string
	Binary   string
	Command  string
	Args     []string
	Env      []string
	Source   string
}

// Resolver looks up language servers in this order: user-configured path,
// managed bin directory, then the full login shell PATH. Login PATH lookup
// results are cached; failures are not cached and fall back to the current PATH.
type Resolver struct {
	root      string
	binDir    string
	user      map[string]config.LSPConfig
	pathCache shellenv.PathCache
}

// NewResolver creates a Resolver. user comes from the lsp field in agent.json.
func NewResolver(lspRoot string, user map[string]config.LSPConfig) *Resolver {
	if strings.TrimSpace(lspRoot) == "" {
		lspRoot = filepath.Join(shellenv.Home(), ".foxeditor", "lsp")
	}
	abs, err := filepath.Abs(lspRoot)
	if err == nil {
		lspRoot = abs
	}
	copied := make(map[string]config.LSPConfig, len(user))
	for key, value := range user {
		if value.Args != nil {
			// An explicit empty array means "attach no arguments" and must not be
			// collapsed to nil (nil selects the default arguments).
			value.Args = append([]string{}, value.Args...)
		}
		if value.Env != nil {
			envCopy := make(map[string]string, len(value.Env))
			for envKey, envValue := range value.Env {
				envCopy[envKey] = envValue
			}
			value.Env = envCopy
		}
		copied[key] = value
	}
	return &Resolver{
		root:   filepath.Clean(lspRoot),
		binDir: filepath.Join(lspRoot, "bin"),
		user:   copied,
	}
}

// Root returns the managed LSP root directory.
func (r *Resolver) Root() string { return r.root }

// BinDir returns the managed bin directory.
func (r *Resolver) BinDir() string { return r.binDir }

// configuredFor returns the user configuration for a language. The canonical ID
// is checked first, then aliases in lexicographic order.
func (r *Resolver) configuredFor(def Definition) (config.LSPConfig, bool) {
	if cfg, ok := r.user[def.ID]; ok && cfg.Command != "" {
		return cfg, true
	}
	aliases := make([]string, 0)
	for alias, canonical := range languageAliases {
		if canonical == def.ID {
			aliases = append(aliases, alias)
		}
	}
	sort.Strings(aliases)
	for _, alias := range aliases {
		if cfg, ok := r.user[alias]; ok && cfg.Command != "" {
			return cfg, true
		}
	}
	return config.LSPConfig{}, false
}

// loginPath returns the login PATH, falling back to the current process PATH on
// failure.
func (r *Resolver) loginPath(ctx context.Context) string {
	pathValue, err := r.pathCache.Get(ctx)
	if err != nil {
		return os.Getenv("PATH")
	}
	return pathValue
}

// envPath returns a PATH that includes the managed bin directory.
func (r *Resolver) envPath(ctx context.Context) string {
	return shellenv.EnhancedPath(r.loginPath(ctx), r.binDir)
}

// resolveConfiguredCommand resolves a command from the user configuration.
// Commands containing a path separator are treated as file paths (relative
// paths are resolved against the home directory); bare commands are looked up
// in the login PATH (which includes the managed bin directory).
func (r *Resolver) resolveConfiguredCommand(ctx context.Context, raw string) (string, bool) {
	expanded, err := config.ExpandHome(strings.TrimSpace(raw))
	if err != nil || expanded == "" {
		return "", false
	}
	if strings.ContainsRune(expanded, os.PathSeparator) {
		if !filepath.IsAbs(expanded) {
			expanded = filepath.Join(shellenv.Home(), expanded)
		}
		abs, absErr := filepath.Abs(expanded)
		if absErr != nil {
			return "", false
		}
		if shellenv.IsExecutable(abs) {
			return abs, true
		}
		return "", false
	}
	pathEnv := r.envPath(ctx)
	if resolved, findErr := shellenv.FindInPath(expanded, pathEnv); findErr == nil {
		return resolved, true
	}
	return "", false
}

// Resolve resolves a language server by priority. If none is found it returns
// server_not_found.
func (r *Resolver) Resolve(ctx context.Context, language string) (Resolved, error) {
	def, ok := DefinitionFor(language)
	if !ok {
		return Resolved{}, newLSPError(CodeInvalidLanguage, "unsupported language: %q", language)
	}
	// 1. User-configured path.
	if cfg, configured := r.configuredFor(def); configured {
		if command, found := r.resolveConfiguredCommand(ctx, cfg.Command); found {
			args := append([]string(nil), def.DefaultArgs...)
			if cfg.Args != nil {
				args = append([]string{}, cfg.Args...)
			}
			env := shellenv.BuildEnv(os.Environ(), cfg.Env)
			// Before merging the user's environment variables, first set a PATH
			// that includes the login PATH and the managed bin directory; if the
			// user explicitly provides PATH, the overrides in BuildEnv take
			// precedence.
			env = shellenv.BuildEnv(env, nil, r.envPath(ctx))
			if cfg.Env != nil {
				if _, hasPath := cfg.Env["PATH"]; hasPath {
					env = shellenv.BuildEnv(env, cfg.Env)
				}
			}
			return Resolved{
				Language: def.ID,
				Binary:   filepath.Base(command),
				Command:  command,
				Args:     args,
				Env:      env,
				Source:   SourceConfig,
			}, nil
		}
		// If the configured command is unavailable, continue falling back by
		// priority; source reflects the final origin.
	}

	// 2. ~/.foxeditor/lsp/bin/<binary>.
	managed := filepath.Join(r.binDir, def.Binary)
	if shellenv.IsExecutable(managed) {
		return Resolved{
			Language: def.ID,
			Binary:   def.Binary,
			Command:  managed,
			Args:     append([]string(nil), def.DefaultArgs...),
			Env:      shellenv.BuildEnv(os.Environ(), nil, r.envPath(ctx)),
			Source:   SourceManaged,
		}, nil
	}

	if def.ManagedOnly {
		return Resolved{}, newLSPError(CodeServerNotFound,
			"No %s language server installed. Run `foxeditor-agent lsp install %s` (PATH lookup is disabled for this server)",
			def.Name, def.ID)
	}

	// 3. Full PATH of the login shell.
	pathValue := r.loginPath(ctx)
	if command, err := shellenv.FindInPath(def.Binary, pathValue); err == nil {
		return Resolved{
			Language: def.ID,
			Binary:   def.Binary,
			Command:  command,
			Args:     append([]string(nil), def.DefaultArgs...),
			Env:      shellenv.BuildEnv(os.Environ(), nil, r.envPath(ctx)),
			Source:   SourcePath,
		}, nil
	}
	return Resolved{}, newLSPError(CodeServerNotFound,
		"No %s language server (%s) found. Run `foxeditor-agent lsp install %s` or check the login shell PATH",
		def.Name, def.Binary, def.ID)
}

// SessionInfo is a session summary returned by pool list.
type SessionInfo struct {
	SessionID     string    `json:"sessionId"`
	Language      string    `json:"language"`
	WorkspaceRoot string    `json:"workspaceRoot"`
	Command       string    `json:"command"`
	PID           int       `json:"pid"`
	Source        string    `json:"source"`
	StartedAt     time.Time `json:"startedAt"`
}

// ListResult is the response payload for lsp list.
type ListResult struct {
	OK       bool          `json:"ok"`
	Sessions []SessionInfo `json:"sessions"`
}

// StartOptions describes the information needed to start an LSP session.
type StartOptions struct {
	SessionID     string
	Language      string
	WorkspaceRoot string
}

// StartResult is the response payload for lsp start.
type StartResult struct {
	OK            bool     `json:"ok"`
	SessionID     string   `json:"sessionId"`
	Language      string   `json:"language"`
	WorkspaceRoot string   `json:"workspaceRoot"`
	Command       string   `json:"command"`
	Args          []string `json:"args,omitempty"`
	Source        string   `json:"source"`
	PID           int      `json:"pid"`
}

// Event is a domain event emitted by the pool to the server.
type Event struct {
	Type          string
	SessionID     string
	Language      string
	WorkspaceRoot string
	Payload       json.RawMessage
	Text          string
	ExitCode      int
	Signal        string
	Error         string
}

// Pool manages LSP subprocesses shared by all connections of one server.
type Pool struct {
	resolver *Resolver
	emit     func(Event)
	max      int

	mu       sync.Mutex
	sessions map[string]*Session
	starting map[string]struct{}
	closed   bool
}

// NewPool creates a pool. If max is less than or equal to 0, the default limit
// of 16 is used.
func NewPool(resolver *Resolver, emit func(Event), max int) *Pool {
	if max <= 0 {
		max = defaultPoolLimit
	}
	return &Pool{
		resolver: resolver,
		emit:     emit,
		max:      max,
		sessions: make(map[string]*Session),
		starting: make(map[string]struct{}),
	}
}

// validateSessionID validates a session identifier. Session identifiers are
// used only for in-process mapping and event correlation.
func validateSessionID(id string) error {
	if id == "" {
		return newLSPError(CodeInvalidRequest, "sessionId must not be empty")
	}
	if len(id) > 128 {
		return newLSPError(CodeInvalidRequest, "sessionId is too long")
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return newLSPError(CodeInvalidRequest, "sessionId contains control characters")
		}
	}
	return nil
}

// resolveWorkspace validates and normalizes the workspace directory. If none is
// provided, the user's home directory is used.
func resolveWorkspace(input string) (string, error) {
	if strings.TrimSpace(input) == "" {
		input = shellenv.Home()
	}
	expanded, err := config.ExpandHome(input)
	if err != nil {
		return "", newLSPError(CodeInvalidRequest, "failed to resolve workspaceRoot: %v", err)
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return "", newLSPError(CodeInvalidRequest, "failed to resolve workspaceRoot: %v", err)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", newLSPError(CodeInvalidRequest, "workspaceRoot does not exist: %v", err)
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", newLSPError(CodeInvalidRequest, "failed to access workspaceRoot: %v", err)
	}
	if !info.IsDir() {
		return "", newLSPError(CodeInvalidRequest, "workspaceRoot is not a directory: %s", abs)
	}
	return filepath.Clean(real), nil
}

// Start starts an LSP session. It starts the process synchronously and then
// reads stdout/stderr in the background. The language server's initialize
// handshake is sent by the client through the message action.
func (p *Pool) Start(ctx context.Context, opts StartOptions) (StartResult, error) {
	if err := validateSessionID(opts.SessionID); err != nil {
		return StartResult{}, err
	}
	canonical, ok := NormalizeLanguage(opts.Language)
	if !ok {
		return StartResult{}, newLSPError(CodeInvalidLanguage, "unsupported language: %q", opts.Language)
	}
	workspace, err := resolveWorkspace(opts.WorkspaceRoot)
	if err != nil {
		return StartResult{}, err
	}
	resolved, err := p.resolver.Resolve(ctx, canonical)
	if err != nil {
		return StartResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return StartResult{}, newLSPError(CodeStartFailed, "start canceled: %v", err)
	}

	// Reserve the slot first so two concurrent starts cannot use the same
	// sessionId or exceed the concurrency limit.
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return StartResult{}, newLSPError(CodePoolClosed, "LSP process pool is closed")
	}
	if _, exists := p.sessions[opts.SessionID]; exists {
		p.mu.Unlock()
		return StartResult{}, newLSPError(CodeSessionExists, "LSP session already exists: %s", opts.SessionID)
	}
	if _, exists := p.starting[opts.SessionID]; exists {
		p.mu.Unlock()
		return StartResult{}, newLSPError(CodeSessionExists, "LSP session is already starting: %s", opts.SessionID)
	}
	if len(p.sessions)+len(p.starting) >= p.max {
		p.mu.Unlock()
		return StartResult{}, newLSPError(CodePoolLimit, "LSP process limit reached: %d", p.max)
	}
	p.starting[opts.SessionID] = struct{}{}
	p.mu.Unlock()
	reserved := true
	defer func() {
		if reserved {
			p.mu.Lock()
			delete(p.starting, opts.SessionID)
			p.mu.Unlock()
		}
	}()

	command := exec.Command(resolved.Command, resolved.Args...)
	command.Dir = workspace
	command.Env = resolved.Env
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdinRead, stdinWrite, err := os.Pipe()
	if err != nil {
		return StartResult{}, newLSPError(CodeStartFailed, "failed to create stdin pipe: %v", err)
	}
	stdoutRead, stdoutWrite, err := os.Pipe()
	if err != nil {
		_ = stdinRead.Close()
		_ = stdinWrite.Close()
		return StartResult{}, newLSPError(CodeStartFailed, "failed to create stdout pipe: %v", err)
	}
	stderrRead, stderrWrite, err := os.Pipe()
	if err != nil {
		_ = stdinRead.Close()
		_ = stdinWrite.Close()
		_ = stdoutRead.Close()
		_ = stdoutWrite.Close()
		return StartResult{}, newLSPError(CodeStartFailed, "failed to create stderr pipe: %v", err)
	}
	command.Stdin = stdinRead
	command.Stdout = stdoutWrite
	command.Stderr = stderrWrite

	startErr := command.Start()
	// The parent no longer needs the child-side file descriptors.
	_ = stdinRead.Close()
	_ = stdoutWrite.Close()
	_ = stderrWrite.Close()
	if startErr != nil {
		_ = stdinWrite.Close()
		_ = stdoutRead.Close()
		_ = stderrRead.Close()
		return StartResult{}, newLSPError(CodeStartFailed, "failed to start %s: %v", resolved.Command, startErr)
	}
	pid := command.Process.Pid

	session := &Session{
		pool:          p,
		id:            opts.SessionID,
		language:      resolved.Language,
		workspaceRoot: workspace,
		command:       resolved.Command,
		args:          append([]string(nil), resolved.Args...),
		source:        resolved.Source,
		cmd:           command,
		pid:           pid,
		stdin:         stdinWrite,
		stdout:        stdoutRead,
		stderr:        stderrRead,
		startedAt:     time.Now().UTC(),
		done:          make(chan struct{}),
		stdoutDone:    make(chan struct{}),
		stderrDone:    make(chan struct{}),
	}
	session.outCond = sync.NewCond(&session.outMu)

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = command.Wait()
		_ = stdinWrite.Close()
		_ = stdoutRead.Close()
		_ = stderrRead.Close()
		return StartResult{}, newLSPError(CodePoolClosed, "LSP process pool is closed")
	}
	delete(p.starting, opts.SessionID)
	reserved = false
	p.sessions[opts.SessionID] = session
	p.mu.Unlock()

	go session.stdoutLoop()
	go session.stderrLoop()
	go session.outboundLoop()
	go session.waitLoop()

	return StartResult{
		OK:            true,
		SessionID:     session.id,
		Language:      session.language,
		WorkspaceRoot: session.workspaceRoot,
		Command:       session.command,
		Args:          append([]string(nil), session.args...),
		Source:        session.source,
		PID:           pid,
	}, nil
}

// get looks up a session.
func (p *Pool) get(id string) (*Session, error) {
	if err := validateSessionID(id); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, newLSPError(CodePoolClosed, "LSP process pool is closed")
	}
	session, ok := p.sessions[id]
	if !ok {
		return nil, newLSPError(CodeSessionNotFound, "LSP session not found: %s", id)
	}
	return session, nil
}

// Send writes one JSON-RPC message to the specified session's stdin. payload is
// the complete LSP JSON without the Content-Length header.
func (p *Pool) Send(sessionID string, payload []byte) error {
	session, err := p.get(sessionID)
	if err != nil {
		return err
	}
	return session.writeMessage(payload)
}

// Enqueue validates one JSON-RPC message and appends it to the session's
// ordered outbound queue. It returns once the message is accepted; the
// language server's stdin is written by a dedicated worker so a busy server
// cannot stall the client's request stream. Cancellation messages take a
// priority lane, and a cancelled request that has not been written yet is
// removed from the queue.
func (p *Pool) Enqueue(sessionID string, payload []byte) error {
	session, err := p.get(sessionID)
	if err != nil {
		return err
	}
	return session.enqueueMessage(payload)
}

// Stop sends SIGTERM to the specified session's process group and sends SIGKILL
// if the process is still running after the grace period.
func (p *Pool) Stop(ctx context.Context, sessionID string, grace time.Duration) error {
	session, err := p.get(sessionID)
	if err != nil {
		return err
	}
	if grace <= 0 {
		grace = 2 * time.Second
	}
	if err := session.stop(ctx, grace); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return newLSPError(CodeStartFailed, "failed to stop LSP session: %v", err)
	}
	return nil
}

// List returns the currently running sessions.
func (p *Pool) List() ListResult {
	p.mu.Lock()
	sessions := make([]SessionInfo, 0, len(p.sessions))
	for _, session := range p.sessions {
		sessions = append(sessions, SessionInfo{
			SessionID:     session.id,
			Language:      session.language,
			WorkspaceRoot: session.workspaceRoot,
			Command:       session.command,
			PID:           session.pid,
			Source:        session.source,
			StartedAt:     session.startedAt,
		})
	}
	p.mu.Unlock()
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].StartedAt.Before(sessions[j].StartedAt) })
	return ListResult{OK: true, Sessions: sessions}
}

// remove removes a session from the pool after the process exits.
func (p *Pool) remove(id string, session *Session) {
	p.mu.Lock()
	if current, ok := p.sessions[id]; ok && current == session {
		delete(p.sessions, id)
	}
	p.mu.Unlock()
}

// Close terminates all LSP processes and rejects further starts. It waits at
// most the grace period for each session.
func (p *Pool) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	sessions := make([]*Session, 0, len(p.sessions))
	for _, session := range p.sessions {
		sessions = append(sessions, session)
	}
	p.mu.Unlock()

	var wg sync.WaitGroup
	for _, session := range sessions {
		wg.Add(1)
		go func(s *Session) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = s.stop(ctx, time.Second)
		}(session)
	}
	wg.Wait()
}

// Session represents a running LSP subprocess.
type Session struct {
	pool          *Pool
	id            string
	language      string
	workspaceRoot string
	command       string
	args          []string
	source        string
	cmd           *exec.Cmd
	pid           int
	stdin         *os.File
	stdout        *os.File
	stderr        *os.File
	startedAt     time.Time

	writeMu       sync.Mutex
	outMu         sync.Mutex
	outCond       *sync.Cond
	outHigh       []outboundMessage
	outNormal     []outboundMessage
	outNormalLen  int64
	outClosed     bool
	stopOnce      sync.Once
	stopRequested atomic.Bool
	draining      atomic.Bool
	done          chan struct{}
	stdoutDone    chan struct{}
	stderrDone    chan struct{}
	exitCode      int
	signal        string
}

// prepareOutbound validates the JSON-RPC payload, builds the LSP frame, and
// extracts the request id/method metadata needed for cancellation. Metadata is
// only parsed for normal sized messages; large notifications have no id.
func prepareOutbound(payload []byte) (outboundMessage, bool, []byte, error) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return outboundMessage{}, false, nil, newLSPError(CodeInvalidRequest, "LSP message is empty")
	}
	if len(payload) > MaxLSPMessageBytes {
		return outboundMessage{}, false, nil, newLSPError(CodeWriteFailed, "LSP message exceeds the %d byte limit", MaxLSPMessageBytes)
	}
	if !json.Valid(payload) {
		return outboundMessage{}, false, nil, newLSPError(CodeInvalidRequest, "LSP message is not valid JSON")
	}
	if trimmed[0] != '{' {
		return outboundMessage{}, false, nil, newLSPError(CodeInvalidRequest, "LSP message must be a JSON object")
	}
	// Preserve the caller's original bytes (including leading and trailing JSON
	// whitespace); Content-Length uses the original length.
	header := []byte(fmt.Sprintf("Content-Length: %d\r\n\r\n", len(payload)))
	frame := make([]byte, 0, len(header)+len(payload))
	frame = append(frame, header...)
	frame = append(frame, payload...)

	var id []byte
	var cancelID []byte
	isCancel := false
	if len(payload) <= maxOutboundMetadataBytes {
		var meta struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(payload, &meta) == nil {
			id = bytes.TrimSpace(meta.ID)
			if meta.Method == "$/cancelRequest" {
				isCancel = true
				var params struct {
					ID json.RawMessage `json:"id"`
				}
				if json.Unmarshal(meta.Params, &params) == nil {
					cancelID = bytes.TrimSpace(params.ID)
				}
			}
		}
	}
	return outboundMessage{frame: frame, id: id}, isCancel, cancelID, nil
}

// writeMessage writes one frame synchronously. It is used by the synchronous
// API and tests; the server's message path uses the ordered, priority queue.
func (s *Session) writeMessage(payload []byte) error {
	message, _, _, err := prepareOutbound(payload)
	if err != nil {
		return err
	}
	return s.writeFrame(message.frame)
}

func (s *Session) writeFrame(frame []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := writeFull(s.stdin, frame); err != nil {
		return newLSPError(CodeWriteFailed, "failed to write to LSP stdin: %v", err)
	}
	return nil
}

// enqueueMessage validates the payload and queues it for the session's outbound
// writer. A superseded request that is still queued is removed when its
// $/cancelRequest arrives, so the language server never sees the stale request.
func (s *Session) enqueueMessage(payload []byte) error {
	message, isCancel, cancelID, err := prepareOutbound(payload)
	if err != nil {
		return err
	}

	s.outMu.Lock()
	if s.outClosed {
		s.outMu.Unlock()
		return newLSPError(CodeWriteFailed, "LSP session is stopping")
	}
	if s.outCond == nil {
		s.outMu.Unlock()
		return s.writeFrame(message.frame)
	}
	if isCancel {
		if len(cancelID) > 0 {
			var removedBytes int64
			var kept []outboundMessage
			kept = s.outNormal[:0]
			removed := false
			for _, queued := range s.outNormal {
				if len(queued.id) > 0 && bytes.Equal(queued.id, cancelID) {
					removedBytes += int64(len(queued.frame))
					removed = true
					continue
				}
				kept = append(kept, queued)
			}
			s.outNormal = kept
			s.outNormalLen -= removedBytes
			if removed {
				// The request never reached the language server; no cancel
				// frame is needed.
				s.outMu.Unlock()
				return nil
			}
		}
		if len(s.outHigh) >= maxOutboundQueueItems {
			s.outMu.Unlock()
			return newLSPError(CodeWriteFailed, "LSP cancellation queue is full")
		}
		s.outHigh = append(s.outHigh, outboundMessage{frame: message.frame})
	} else {
		if len(s.outNormal) >= maxOutboundQueueItems ||
			s.outNormalLen+int64(len(message.frame)) > maxOutboundQueueBytes {
			s.outMu.Unlock()
			return newLSPError(CodeWriteFailed, "LSP outbound queue is full")
		}
		s.outNormal = append(s.outNormal, message)
		s.outNormalLen += int64(len(message.frame))
	}
	s.outCond.Signal()
	s.outMu.Unlock()
	return nil
}

// outboundLoop writes queued frames in order, taking the cancellation lane
// first. It never runs on the request stream, so a slow or busy language server
// cannot block new requests or their cancellations.
func (s *Session) outboundLoop() {
	for {
		s.outMu.Lock()
		for len(s.outHigh) == 0 && len(s.outNormal) == 0 && !s.outClosed {
			s.outCond.Wait()
		}
		if s.outClosed {
			s.outMu.Unlock()
			return
		}
		var message outboundMessage
		if len(s.outHigh) > 0 {
			message = s.outHigh[0]
			s.outHigh = s.outHigh[1:]
		} else {
			message = s.outNormal[0]
			s.outNormal = s.outNormal[1:]
			s.outNormalLen -= int64(len(message.frame))
		}
		s.outMu.Unlock()

		if err := s.writeFrame(message.frame); err != nil {
			s.outMu.Lock()
			s.outClosed = true
			s.outHigh = nil
			s.outNormal = nil
			s.outNormalLen = 0
			s.outCond.Broadcast()
			s.outMu.Unlock()
			if !s.stopRequested.Load() {
				s.emit(Event{Type: EventError, Error: "failed to write to LSP stdin: " + err.Error()})
			}
			return
		}
	}
}

func (s *Session) closeOutbound() {
	s.outMu.Lock()
	s.outClosed = true
	if s.outCond != nil {
		s.outCond.Broadcast()
	}
	s.outMu.Unlock()
}

// writeFull writes in a loop until all bytes are written or an error occurs.
func writeFull(writer io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := writer.Write(data)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

// readLSPFrame reads one LSP message. Only Content-Length is parsed; other
// headers are ignored. Header size and length validity are both bounded, and the
// payload is read exactly with io.ReadFull.
func readLSPFrame(reader *bufio.Reader) (json.RawMessage, error) {
	contentLength := -1
	headerBytes := 0
	for {
		line, err := readLSPHeaderLine(reader, maxLSPHeaderBytes-headerBytes)
		if err != nil {
			return nil, err
		}
		headerBytes += len(line)
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			break
		}
		colon := strings.IndexByte(trimmed, ':')
		if colon <= 0 {
			return nil, fmt.Errorf("invalid LSP header: %q", trimmed)
		}
		name := strings.TrimSpace(trimmed[:colon])
		value := strings.TrimSpace(trimmed[colon+1:])
		if strings.EqualFold(name, "Content-Length") {
			length, convErr := strconv.Atoi(value)
			if convErr != nil || length < 0 {
				return nil, fmt.Errorf("invalid Content-Length: %q", value)
			}
			contentLength = length
		}
	}
	if contentLength < 0 {
		return nil, errors.New("LSP header is missing Content-Length")
	}
	if contentLength == 0 {
		return nil, errors.New("LSP Content-Length is 0")
	}
	if contentLength > MaxLSPMessageBytes {
		return nil, fmt.Errorf("LSP payload exceeds the %d byte limit", MaxLSPMessageBytes)
	}
	payload := make([]byte, contentLength)
	if _, err := io.ReadFull(reader, payload); err != nil {
		return nil, err
	}
	if !json.Valid(payload) {
		return nil, errors.New("LSP payload is not valid JSON")
	}
	return json.RawMessage(payload), nil
}

// readLSPHeaderLine reads one header line and enforces the total header budget
// while reading, preventing a malicious or incompatible server from causing
// unbounded memory allocation through an overlong line without a newline.
func readLSPHeaderLine(reader *bufio.Reader, budget int) (string, error) {
	if budget <= 0 {
		return "", fmt.Errorf("LSP header exceeds the %d byte limit", maxLSPHeaderBytes)
	}
	var line []byte
	for {
		chunk, err := reader.ReadSlice('\n')
		if len(chunk) > budget-len(line) {
			return "", fmt.Errorf("LSP header exceeds the %d byte limit", maxLSPHeaderBytes)
		}
		line = append(line, chunk...)
		if err == nil {
			return string(line), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) && len(line) == 0 {
			return "", io.EOF
		}
		return "", err
	}
}

// emit invokes the event callback safely.
func (s *Session) emit(event Event) {
	if s.pool == nil || s.pool.emit == nil {
		return
	}
	event.SessionID = s.id
	event.Language = s.language
	event.WorkspaceRoot = s.workspaceRoot
	s.pool.emit(event)
}

// stdoutLoop continuously parses language server output. A frame error notifies
// the client and terminates the process group.
func (s *Session) stdoutLoop() {
	defer close(s.stdoutDone)
	reader := bufio.NewReaderSize(s.stdout, 64<<10)
	for {
		payload, err := readLSPFrame(reader)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, os.ErrClosed) || s.draining.Load() || s.stopRequested.Load() {
				return
			}
			s.emit(Event{Type: EventError, Error: "failed to parse LSP output: " + err.Error()})
			// The protocol is now out of sync; send SIGTERM to the process group
			// and force the process to exit if it has not stopped after 2 seconds.
			_ = syscall.Kill(-s.pid, syscall.SIGTERM)
			go func() {
				select {
				case <-s.done:
					return
				case <-time.After(2 * time.Second):
				}
				// WaitLoop sets draining to true as soon as the process exits;
				// checking it here avoids signaling a PID that has already exited
				// and been reaped.
				if !s.draining.Load() {
					_ = syscall.Kill(-s.pid, syscall.SIGKILL)
				}
			}()
			return
		}
		s.emit(Event{Type: EventMessage, Payload: payload})
	}
}

// stderrLoop forwards the language server's stderr text to the client in chunks.
func (s *Session) stderrLoop() {
	defer close(s.stderrDone)
	buf := make([]byte, 32<<10)
	for {
		n, err := s.stderr.Read(buf)
		if n > 0 {
			s.emit(Event{Type: EventStderr, Text: string(buf[:n])})
		}
		if err != nil {
			return
		}
	}
}

// waitLoop waits for the process to exit, drains the output pipes as far as
// possible, then emits the exit event and removes the session.
func (s *Session) waitLoop() {
	waitErr := s.cmd.Wait()
	code, signal := processExitStatus(waitErr)
	// After the child exits, the pipes usually return EOF once the data is read.
	// If a background child has inherited a pipe, close the read end after the
	// grace period so the event is never withheld forever.
	s.draining.Store(true)
	if !waitFor(s.stdoutDone, 2*time.Second) {
		_ = s.stdout.Close()
		<-s.stdoutDone
	} else {
		_ = s.stdout.Close()
	}
	if !waitFor(s.stderrDone, 500*time.Millisecond) {
		_ = s.stderr.Close()
		<-s.stderrDone
	} else {
		_ = s.stderr.Close()
	}
	s.exitCode = code
	s.signal = signal
	s.pool.remove(s.id, s)
	s.closeOutbound()
	s.emit(Event{Type: EventExit, ExitCode: code, Signal: signal})
	close(s.done)
}

// waitFor waits for the channel to close or the timeout to expire. It returns
// true if the channel closed before the timeout.
func waitFor(channel <-chan struct{}, timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-channel:
		return true
	case <-timer.C:
		return false
	}
}

// processExitStatus converts an exec error into the conventional 128+signal
// exit code and signal name.
func processExitStatus(err error) (int, string) {
	if err == nil {
		return 0, ""
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return -1, ""
	}
	if status, ok := exitErr.Sys().(syscall.WaitStatus); ok {
		if status.Signaled() {
			signal := status.Signal()
			return 128 + int(signal), signal.String()
		}
		return status.ExitStatus(), ""
	}
	return exitErr.ExitCode(), ""
}

// stop terminates the session idempotently. The first call closes stdin and
// sends SIGTERM, then sends SIGKILL after the grace period. Concurrent Stop
// calls all wait on the same done signal.
func (s *Session) stop(ctx context.Context, grace time.Duration) error {
	s.stopRequested.Store(true)
	s.stopOnce.Do(func() {
		s.closeOutbound()
		// Close stdin so a server that follows the LSP spec can exit gracefully,
		// and signal the entire process group at the same time.
		_ = syscall.Kill(-s.pid, syscall.SIGTERM)
		_ = s.stdin.Close()
	})
	select {
	case <-s.done:
		return nil
	default:
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		_ = syscall.Kill(-s.pid, syscall.SIGKILL)
		select {
		case <-s.done:
		case <-time.After(500 * time.Millisecond):
		}
		return ctx.Err()
	case <-timer.C:
		_ = syscall.Kill(-s.pid, syscall.SIGKILL)
		select {
		case <-s.done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
			return errors.New("LSP process did not exit after SIGKILL")
		}
	}
}
