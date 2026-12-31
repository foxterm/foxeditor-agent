// Package terminal manages interactive pseudo-terminal sessions. Each session is
// backed by a real PTY and login shell, supporting streaming I/O and dynamic
// window resizing via TIOCSWINSZ.
package terminal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/creack/pty"

	"github.com/foxterm/foxeditor-agent/internal/config"
	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/shellenv"
)

// Terminal size limits. The defaults match common terminals.
const (
	DefaultCols = 80
	DefaultRows = 24
	// MaxDimension guards against abnormal ioctl dimensions breaking the PTY driver.
	MaxDimension = 1000
)

// Stable error codes for the terminal channel.
const (
	CodeInvalidRequest  = protocol.CodeInvalidRequest
	CodeSessionExists   = protocol.CodeSessionExists
	CodeSessionNotFound = protocol.CodeSessionNotFound
	CodeClosed          = protocol.CodeClosed
	CodeStartFailed     = protocol.CodeStartFailed
	CodeWriteFailed     = protocol.CodeWriteFailed
	CodeResizeFailed    = protocol.CodeResizeFailed
)

// Event types.
const (
	EventOutput = "output"
	EventExit   = "exit"
)

// Error is a structured error for the terminal channel.
type Error struct {
	Code    string
	Message string
}

// Error implements the error interface.
func (e *Error) Error() string { return e.Message }

func newError(code, format string, args ...any) error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Event is emitted by the terminal manager. Data contains raw bytes only; the
// server is responsible for Base64 encoding.
type Event struct {
	Type      string
	SessionID string
	Data      []byte
	ExitCode  int
	Signal    string
}

// CreateOptions describes the parameters for creating a terminal session.
type CreateOptions struct {
	SessionID string
	Shell     string
	// When Args is nil the login shell is used (-l); an explicit empty slice
	// means no arguments are added.
	Args []string
	Cwd  string
	Env  map[string]string
	Cols uint16
	Rows uint16
}

// CreateResult is the response payload for terminal create.
type CreateResult struct {
	OK        bool   `json:"ok"`
	SessionID string `json:"sessionId"`
	Shell     string `json:"shell"`
	Cwd       string `json:"cwd"`
	Cols      int    `json:"cols"`
	Rows      int    `json:"rows"`
	PID       int    `json:"pid"`
}

// ResizeResult is the response payload for terminal resize.
type ResizeResult struct {
	OK   bool `json:"ok"`
	Cols int  `json:"cols"`
	Rows int  `json:"rows"`
}

// SessionInfo is a summary of a terminal session.
type SessionInfo struct {
	SessionID string    `json:"sessionId"`
	Shell     string    `json:"shell"`
	Cwd       string    `json:"cwd"`
	Cols      int       `json:"cols"`
	Rows      int       `json:"rows"`
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"startedAt"`
}

// ListResult is the response payload for terminal list.
type ListResult struct {
	OK       bool          `json:"ok"`
	Sessions []SessionInfo `json:"sessions"`
}

// Manager manages PTY sessions shared by all connections of one server.
type Manager struct {
	emit func(Event)

	pathCache shellenv.PathCache

	mu       sync.Mutex
	sessions map[string]*Session
	starting map[string]struct{}
	closed   bool
}

// NewManager creates a terminal manager.
func NewManager(emit func(Event)) *Manager {
	return &Manager{
		emit:     emit,
		sessions: make(map[string]*Session),
		starting: make(map[string]struct{}),
	}
}

// validateSessionID validates a session identifier.
func validateSessionID(id string) error {
	if id == "" {
		return newError(CodeInvalidRequest, "sessionId must not be empty")
	}
	if len(id) > 128 {
		return newError(CodeInvalidRequest, "sessionId is too long")
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return newError(CodeInvalidRequest, "sessionId contains control characters")
		}
	}
	return nil
}

// shellPath returns a search path that includes the login PATH.
func (m *Manager) shellPath(ctx context.Context) string {
	loginPath, err := m.pathCache.Get(ctx)
	if err != nil {
		loginPath = ""
	}
	return shellenv.EnhancedPath(loginPath)
}

// Create creates a PTY session and starts a login shell. An empty Shell uses the
// current user's login shell; an empty Cwd uses the user's home directory.
func (m *Manager) Create(ctx context.Context, opts CreateOptions) (CreateResult, error) {
	if err := validateSessionID(opts.SessionID); err != nil {
		return CreateResult{}, err
	}
	cols, rows := opts.Cols, opts.Rows
	if cols == 0 {
		cols = DefaultCols
	}
	if rows == 0 {
		rows = DefaultRows
	}
	if cols > MaxDimension || rows > MaxDimension {
		return CreateResult{}, newError(CodeInvalidRequest, "terminal dimensions exceed the limit of %d", MaxDimension)
	}

	pathValue := m.shellPath(ctx)
	shell, err := shellenv.ResolveShell(opts.Shell, pathValue)
	if err != nil {
		return CreateResult{}, newError(CodeStartFailed, "cannot find shell: %v", err)
	}
	if !shellenv.IsExecutable(shell) {
		return CreateResult{}, newError(CodeStartFailed, "shell is not executable: %s", shell)
	}
	args := opts.Args
	if args == nil {
		args = []string{"-l"}
	}

	cwd := strings.TrimSpace(opts.Cwd)
	if cwd == "" {
		cwd = shellenv.Home()
	}
	expandedCwd, err := config.ExpandHome(cwd)
	if err != nil {
		return CreateResult{}, newError(CodeInvalidRequest, "cannot resolve working directory: %v", err)
	}
	if !filepath.IsAbs(expandedCwd) {
		expandedCwd = filepath.Join(shellenv.Home(), expandedCwd)
	}
	cwd, err = filepath.Abs(expandedCwd)
	if err != nil {
		return CreateResult{}, newError(CodeInvalidRequest, "cannot resolve working directory: %v", err)
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return CreateResult{}, newError(CodeInvalidRequest, "working directory does not exist: %v", err)
	}
	if info, statErr := os.Stat(cwd); statErr != nil || !info.IsDir() {
		return CreateResult{}, newError(CodeInvalidRequest, "working directory is not a valid directory: %s", cwd)
	}

	overrides := map[string]string{
		"TERM":      "xterm-256color",
		"COLORTERM": "truecolor",
		"SHELL":     shell,
	}
	if loginPath, lookupErr := m.pathCache.Get(ctx); lookupErr == nil && strings.TrimSpace(loginPath) != "" {
		overrides["PATH"] = loginPath
	}
	for key, value := range opts.Env {
		overrides[key] = value
	}
	env := shellenv.BuildEnv(os.Environ(), overrides)

	// Reserve the ID first so two concurrent create calls cannot use the same sessionId.
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return CreateResult{}, newError(CodeClosed, "terminal manager is closed")
	}
	if _, exists := m.sessions[opts.SessionID]; exists {
		m.mu.Unlock()
		return CreateResult{}, newError(CodeSessionExists, "terminal session already exists: %s", opts.SessionID)
	}
	if _, exists := m.starting[opts.SessionID]; exists {
		m.mu.Unlock()
		return CreateResult{}, newError(CodeSessionExists, "terminal session is being created: %s", opts.SessionID)
	}
	m.starting[opts.SessionID] = struct{}{}
	m.mu.Unlock()
	reserved := true
	defer func() {
		if reserved {
			m.mu.Lock()
			delete(m.starting, opts.SessionID)
			m.mu.Unlock()
		}
	}()

	command := exec.Command(shell, args...)
	command.Dir = cwd
	command.Env = env
	tty, err := pty.StartWithSize(command, &pty.Winsize{Rows: rows, Cols: cols})
	if err != nil {
		return CreateResult{}, newError(CodeStartFailed, "failed to start PTY: %v", err)
	}
	session := &Session{
		manager:   m,
		id:        opts.SessionID,
		shell:     shell,
		cwd:       cwd,
		cmd:       command,
		pty:       tty,
		pid:       command.Process.Pid,
		startedAt: time.Now().UTC(),
		cols:      cols,
		rows:      rows,
		readDone:  make(chan struct{}),
		done:      make(chan struct{}),
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = syscall.Kill(-session.pid, syscall.SIGHUP)
		_ = tty.Close()
		go func() { _ = command.Wait() }()
		return CreateResult{}, newError(CodeClosed, "terminal manager is closed")
	}
	delete(m.starting, opts.SessionID)
	reserved = false
	m.sessions[opts.SessionID] = session
	m.mu.Unlock()

	go session.readLoop()
	go session.waitLoop()
	return CreateResult{
		OK:        true,
		SessionID: session.id,
		Shell:     shell,
		Cwd:       cwd,
		Cols:      int(cols),
		Rows:      int(rows),
		PID:       session.pid,
	}, nil
}

// find looks up a session.
func (m *Manager) find(id string) (*Session, error) {
	if err := validateSessionID(id); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, newError(CodeClosed, "terminal manager is closed")
	}
	session, ok := m.sessions[id]
	if !ok {
		return nil, newError(CodeSessionNotFound, "terminal session not found: %s", id)
	}
	return session, nil
}

// Input writes raw bytes to the PTY. Empty data returns immediately.
func (m *Manager) Input(id string, data []byte) error {
	session, err := m.find(id)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return nil
	}
	session.writeMu.Lock()
	defer session.writeMu.Unlock()
	if err := writeAll(session.pty, data); err != nil {
		return newError(CodeWriteFailed, "failed to write to terminal: %v", err)
	}
	return nil
}

// writeAll writes the full buffer in a loop.
func writeAll(file *os.File, data []byte) error {
	for len(data) > 0 {
		n, err := file.Write(data)
		if err != nil {
			return err
		}
		if n <= 0 {
			return errors.New("short write")
		}
		data = data[n:]
	}
	return nil
}

// Resize dynamically resizes the pseudo-terminal window via pty.Setsize (TIOCSWINSZ).
func (m *Manager) Resize(id string, cols, rows uint16) (ResizeResult, error) {
	if cols == 0 || rows == 0 {
		return ResizeResult{}, newError(CodeInvalidRequest, "cols and rows must be greater than 0")
	}
	if cols > MaxDimension || rows > MaxDimension {
		return ResizeResult{}, newError(CodeInvalidRequest, "terminal dimensions exceed the limit of %d", MaxDimension)
	}
	session, err := m.find(id)
	if err != nil {
		return ResizeResult{}, err
	}
	if err := pty.Setsize(session.pty, &pty.Winsize{Rows: rows, Cols: cols}); err != nil {
		return ResizeResult{}, newError(CodeResizeFailed, "failed to resize terminal: %v", err)
	}
	session.sizeMu.Lock()
	session.cols = cols
	session.rows = rows
	session.sizeMu.Unlock()
	return ResizeResult{OK: true, Cols: int(cols), Rows: int(rows)}, nil
}

// CloseSession terminates the specified terminal. The actual exit event is pushed
// asynchronously after the process is reaped.
func (m *Manager) CloseSession(id string) error {
	session, err := m.find(id)
	if err != nil {
		return err
	}
	session.terminate()
	return nil
}

// List returns the current sessions.
func (m *Manager) List() ListResult {
	m.mu.Lock()
	sessions := make([]SessionInfo, 0, len(m.sessions))
	for _, session := range m.sessions {
		session.sizeMu.Lock()
		cols, rows := session.cols, session.rows
		session.sizeMu.Unlock()
		sessions = append(sessions, SessionInfo{
			SessionID: session.id,
			Shell:     session.shell,
			Cwd:       session.cwd,
			Cols:      int(cols),
			Rows:      int(rows),
			PID:       session.pid,
			StartedAt: session.startedAt,
		})
	}
	m.mu.Unlock()
	sortSessions(sessions)
	return ListResult{OK: true, Sessions: sessions}
}

// sortSessions sorts by start time so the UI can render a stable list.
func sortSessions(sessions []SessionInfo) {
	sortSlice(sessions, func(i, j int) bool {
		if sessions[i].StartedAt.Equal(sessions[j].StartedAt) {
			return sessions[i].SessionID < sessions[j].SessionID
		}
		return sessions[i].StartedAt.Before(sessions[j].StartedAt)
	})
}

// sortSlice is a thin wrapper around sort.Slice, avoiding repeated sort imports
// across files.
func sortSlice[T any](items []T, less func(i, j int) bool) {
	// A simple insertion sort suffices for the small number of terminal sessions
	// and keeps zero extra dependencies.
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && less(j, j-1); j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}

// remove deletes a session from the manager.
func (m *Manager) remove(id string, session *Session) {
	m.mu.Lock()
	if current, ok := m.sessions[id]; ok && current == session {
		delete(m.sessions, id)
	}
	m.mu.Unlock()
}

// Close closes all PTY sessions. It sends a hangup signal to each process group
// as soon as possible and waits at most 2.5 seconds for shells to exit; any
// survivors are sent SIGKILL by the termination goroutines after 2 seconds.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	sessions := make([]*Session, 0, len(m.sessions))
	for _, session := range m.sessions {
		sessions = append(sessions, session)
	}
	m.mu.Unlock()
	for _, session := range sessions {
		session.terminate()
	}
	deadline := time.NewTimer(2500 * time.Millisecond)
	defer deadline.Stop()
	for _, session := range sessions {
		select {
		case <-session.done:
		case <-deadline.C:
			return
		}
	}
}

// Session represents a PTY session.
type Session struct {
	manager   *Manager
	id        string
	shell     string
	cwd       string
	cmd       *exec.Cmd
	pty       *os.File
	pid       int
	startedAt time.Time

	sizeMu sync.Mutex
	cols   uint16
	rows   uint16

	writeMu   sync.Mutex
	closeOnce sync.Once
	draining  atomic.Bool
	readDone  chan struct{}
	done      chan struct{}
}

// emit sends an event.
func (s *Session) emit(event Event) {
	if s.manager == nil || s.manager.emit == nil {
		return
	}
	event.SessionID = s.id
	s.manager.emit(event)
}

// readLoop continuously reads and forwards PTY output. After the shell exits,
// read usually returns EIO; treat that uniformly as end of input and do not push
// an error to the client.
func (s *Session) readLoop() {
	defer close(s.readDone)
	buf := make([]byte, 32<<10)
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			s.emit(Event{Type: EventOutput, Data: chunk})
		}
		if err != nil {
			return
		}
	}
}

// waitLoop reaps the child process and pushes the exit event after the output
// drains.
func (s *Session) waitLoop() {
	waitErr := s.cmd.Wait()
	code, signal := exitStatus(waitErr)
	s.draining.Store(true)
	if !waitForChannel(s.readDone, 500*time.Millisecond) {
		_ = s.pty.Close()
		<-s.readDone
	}
	_ = s.pty.Close()
	s.manager.remove(s.id, s)
	s.emit(Event{Type: EventExit, ExitCode: code, Signal: signal})
	close(s.done)
}

// waitForChannel waits for the channel to close or the timeout to expire.
func waitForChannel(channel <-chan struct{}, timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-channel:
		return true
	case <-timer.C:
		return false
	}
}

// exitStatus converts an exit error into the conventional 128+signal exit code.
func exitStatus(err error) (int, string) {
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

// terminate idempotently stops a session: send SIGHUP, close the PTY master, and
// force SIGKILL after 2 seconds.
func (s *Session) terminate() {
	s.closeOnce.Do(func() {
		_ = syscall.Kill(-s.pid, syscall.SIGHUP)
		_ = s.pty.Close()
		go func() {
			select {
			case <-s.done:
				return
			case <-time.After(2 * time.Second):
			}
			if !s.draining.Load() {
				_ = syscall.Kill(-s.pid, syscall.SIGKILL)
			}
		}()
	})
}
