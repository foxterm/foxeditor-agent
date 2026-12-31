// Package task implements a streaming command executor. Commands start in their
// own process group, and stdout/stderr plus the exit code are pushed in real time
// as events; cancelling terminates the entire process group so build tools do not
// leave child processes behind.
package task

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

	"github.com/foxterm/foxeditor-agent/internal/config"
	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/shellenv"
)

// Mode is the command execution mode.
const (
	// ModeShell runs Command through the user's login shell with -lc.
	ModeShell = "shell"
	// ModeDirect execs Command directly and passes Args individually, without a shell.
	ModeDirect = "direct"
)

// Event types and output stream names.
const (
	EventOutput  = "output"
	EventExit    = "exit"
	StreamStdout = "stdout"
	StreamStderr = "stderr"
)

// Stable error codes for the task channel.
const (
	CodeInvalidRequest  = protocol.CodeInvalidRequest
	CodeSessionExists   = protocol.CodeSessionExists
	CodeSessionNotFound = protocol.CodeSessionNotFound
	CodeClosed          = protocol.CodeClosed
	CodeCommandNotFound = protocol.CodeCommandNotFound
	CodeStartFailed     = protocol.CodeStartFailed
)

// Error is a structured error for the task channel.
type Error struct {
	Code    string
	Message string
}

// Error implements the error interface.
func (e *Error) Error() string { return e.Message }

func newError(code, format string, args ...any) error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Event is emitted by the task Runner. Data contains raw output bytes; the server
// is responsible for encoding.
type Event struct {
	Type      string
	SessionID string
	Stream    string
	Data      []byte
	ExitCode  int
	Signal    string
}

// StartOptions describes the parameters needed to start a task.
type StartOptions struct {
	SessionID string
	Command   string
	Args      []string
	Mode      string
	Shell     string
	Cwd       string
	Env       map[string]string
}

// StartResult is the immediate response payload for task run/exec. The process's
// final exit code is pushed through the exit event.
type StartResult struct {
	OK        bool   `json:"ok"`
	SessionID string `json:"sessionId"`
	PID       int    `json:"pid"`
	Command   string `json:"command"`
	Mode      string `json:"mode"`
	Cwd       string `json:"cwd"`
}

// TaskInfo is a summary returned by task list.
type TaskInfo struct {
	SessionID string    `json:"sessionId"`
	Command   string    `json:"command"`
	Mode      string    `json:"mode"`
	Cwd       string    `json:"cwd"`
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"startedAt"`
}

// ListResult is the response payload for task list.
type ListResult struct {
	OK    bool       `json:"ok"`
	Tasks []TaskInfo `json:"tasks"`
}

// Runner manages all task processes on a single connection.
type Runner struct {
	emit func(Event)

	pathCache shellenv.PathCache

	mu       sync.Mutex
	tasks    map[string]*Task
	starting map[string]struct{}
	closed   bool
}

// NewRunner creates a task runner.
func NewRunner(emit func(Event)) *Runner {
	return &Runner{
		emit:     emit,
		tasks:    make(map[string]*Task),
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

// pathEnv returns a search path that includes the login PATH.
func (r *Runner) pathEnv(ctx context.Context) string {
	loginPath, err := r.pathCache.Get(ctx)
	if err != nil {
		loginPath = ""
	}
	return shellenv.EnhancedPath(loginPath)
}

// validateEnv validates the basic format of custom environment variables.
func validateEnv(env map[string]string) error {
	for key, value := range env {
		if key == "" || strings.ContainsAny(key, "=\x00") {
			return newError(CodeInvalidRequest, "invalid environment variable name: %q", key)
		}
		if strings.ContainsRune(value, 0) {
			return newError(CodeInvalidRequest, "environment variable %s has a value containing a NUL character", key)
		}
	}
	return nil
}

// Start launches the task process and returns immediately. Output and the exit
// code are then pushed over the event stream. ModeShell uses the login shell with
// -lc; ModeDirect bypasses the shell.
func (r *Runner) Start(ctx context.Context, opts StartOptions) (StartResult, error) {
	if err := validateSessionID(opts.SessionID); err != nil {
		return StartResult{}, err
	}
	if err := validateEnv(opts.Env); err != nil {
		return StartResult{}, err
	}
	commandText := strings.TrimSpace(opts.Command)
	if commandText == "" {
		return StartResult{}, newError(CodeInvalidRequest, "command must not be empty")
	}
	mode := opts.Mode
	if mode == "" {
		mode = ModeShell
	}
	if mode != ModeShell && mode != ModeDirect {
		return StartResult{}, newError(CodeInvalidRequest, "unsupported execution mode: %q", mode)
	}

	cwd := strings.TrimSpace(opts.Cwd)
	if cwd == "" {
		cwd = shellenv.Home()
	}
	expandedCwd, err := config.ExpandHome(cwd)
	if err != nil {
		return StartResult{}, newError(CodeInvalidRequest, "cannot resolve cwd: %v", err)
	}
	if !filepath.IsAbs(expandedCwd) {
		expandedCwd = filepath.Join(shellenv.Home(), expandedCwd)
	}
	cwd, err = filepath.Abs(expandedCwd)
	if err != nil {
		return StartResult{}, newError(CodeInvalidRequest, "cannot resolve cwd: %v", err)
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return StartResult{}, newError(CodeInvalidRequest, "cwd does not exist: %v", err)
	}
	if info, statErr := os.Stat(cwd); statErr != nil || !info.IsDir() {
		return StartResult{}, newError(CodeInvalidRequest, "cwd is not a valid directory: %s", cwd)
	}

	pathValue := r.pathEnv(ctx)
	overrides := make(map[string]string, len(opts.Env)+1)
	if strings.TrimSpace(pathValue) != "" {
		overrides["PATH"] = pathValue
	}
	for key, value := range opts.Env {
		overrides[key] = value
	}
	env := shellenv.BuildEnv(os.Environ(), overrides)

	var commandPath string
	var args []string
	displayCommand := commandText
	switch mode {
	case ModeShell:
		shell, shellErr := shellenv.ResolveShell(opts.Shell, pathValue)
		if shellErr != nil {
			return StartResult{}, newError(CodeCommandNotFound, "cannot find shell: %v", shellErr)
		}
		if !shellenv.IsExecutable(shell) {
			return StartResult{}, newError(CodeCommandNotFound, "shell is not executable: %s", shell)
		}
		commandPath = shell
		args = shellenv.CommandArgs(shell, commandText)
		displayCommand = commandText
	case ModeDirect:
		executable, resolveErr := resolveDirectCommand(commandText, cwd, pathValue)
		if resolveErr != nil {
			return StartResult{}, resolveErr
		}
		commandPath = executable
		args = append([]string(nil), opts.Args...)
		if len(args) > 0 {
			displayCommand = commandText + " " + strings.Join(args, " ")
		}
	}
	if err := ctx.Err(); err != nil {
		return StartResult{}, newError(CodeStartFailed, "start cancelled: %v", err)
	}

	// Reserve the ID to avoid duplicate sessions and races with concurrent close.
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return StartResult{}, newError(CodeClosed, "task runner is closed")
	}
	if _, exists := r.tasks[opts.SessionID]; exists {
		r.mu.Unlock()
		return StartResult{}, newError(CodeSessionExists, "task session already exists: %s", opts.SessionID)
	}
	if _, exists := r.starting[opts.SessionID]; exists {
		r.mu.Unlock()
		return StartResult{}, newError(CodeSessionExists, "task session is starting: %s", opts.SessionID)
	}
	r.starting[opts.SessionID] = struct{}{}
	r.mu.Unlock()
	reserved := true
	defer func() {
		if reserved {
			r.mu.Lock()
			delete(r.starting, opts.SessionID)
			r.mu.Unlock()
		}
	}()

	command := exec.Command(commandPath, args...)
	command.Dir = cwd
	command.Env = env
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdoutRead, stdoutWrite, err := os.Pipe()
	if err != nil {
		return StartResult{}, newError(CodeStartFailed, "failed to create stdout pipe: %v", err)
	}
	stderrRead, stderrWrite, err := os.Pipe()
	if err != nil {
		_ = stdoutRead.Close()
		_ = stdoutWrite.Close()
		return StartResult{}, newError(CodeStartFailed, "failed to create stderr pipe: %v", err)
	}
	command.Stdout = stdoutWrite
	command.Stderr = stderrWrite
	// Stdin stays nil so the child reads from /dev/null; interactive input should
	// use the terminal channel.
	startErr := command.Start()
	_ = stdoutWrite.Close()
	_ = stderrWrite.Close()
	if startErr != nil {
		_ = stdoutRead.Close()
		_ = stderrRead.Close()
		return StartResult{}, newError(CodeStartFailed, "failed to start command: %v", startErr)
	}
	pid := command.Process.Pid
	task := &Task{
		runner:     r,
		id:         opts.SessionID,
		command:    displayCommand,
		mode:       mode,
		cwd:        cwd,
		cmd:        command,
		pid:        pid,
		startedAt:  time.Now().UTC(),
		stdout:     stdoutRead,
		stderr:     stderrRead,
		stdoutDone: make(chan struct{}),
		stderrDone: make(chan struct{}),
		done:       make(chan struct{}),
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = command.Wait()
		_ = stdoutRead.Close()
		_ = stderrRead.Close()
		return StartResult{}, newError(CodeClosed, "task runner is closed")
	}
	delete(r.starting, opts.SessionID)
	reserved = false
	r.tasks[opts.SessionID] = task
	r.mu.Unlock()

	go task.readLoop(task.stdout, StreamStdout, task.stdoutDone)
	go task.readLoop(task.stderr, StreamStderr, task.stderrDone)
	go task.waitLoop()

	return StartResult{
		OK:        true,
		SessionID: task.id,
		PID:       pid,
		Command:   displayCommand,
		Mode:      mode,
		Cwd:       cwd,
	}, nil
}

// resolveDirectCommand resolves an executable without a shell. Relative paths are
// relative to the task cwd; bare commands are looked up in the login PATH.
func resolveDirectCommand(command, cwd, pathValue string) (string, error) {
	expanded, err := config.ExpandHome(command)
	if err != nil {
		return "", newError(CodeCommandNotFound, "cannot resolve command: %v", err)
	}
	if strings.ContainsRune(expanded, os.PathSeparator) {
		if !filepath.IsAbs(expanded) {
			expanded = filepath.Join(cwd, expanded)
		}
		abs, absErr := filepath.Abs(expanded)
		if absErr != nil {
			return "", newError(CodeCommandNotFound, "cannot resolve command path: %v", absErr)
		}
		abs = filepath.Clean(abs)
		if !shellenv.IsExecutable(abs) {
			return "", newError(CodeCommandNotFound, "command is not executable: %s", abs)
		}
		return abs, nil
	}
	executable, findErr := shellenv.FindInPath(expanded, pathValue)
	if findErr != nil {
		return "", newError(CodeCommandNotFound, "command not found in login PATH: %s", expanded)
	}
	return executable, nil
}

// find looks up a task.
func (r *Runner) find(id string) (*Task, error) {
	if err := validateSessionID(id); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, newError(CodeClosed, "task runner is closed")
	}
	task, ok := r.tasks[id]
	if !ok {
		return nil, newError(CodeSessionNotFound, "task session not found: %s", id)
	}
	return task, nil
}

// Cancel sends SIGTERM to the task process group; if the process has not exited
// after 2 seconds, it sends SIGKILL. The function returns immediately; the exit
// event is pushed after the process is reaped.
func (r *Runner) Cancel(id string) error {
	task, err := r.find(id)
	if err != nil {
		return err
	}
	task.terminate()
	return nil
}

// List returns running tasks.
func (r *Runner) List() ListResult {
	r.mu.Lock()
	tasks := make([]TaskInfo, 0, len(r.tasks))
	for _, task := range r.tasks {
		tasks = append(tasks, TaskInfo{
			SessionID: task.id,
			Command:   task.command,
			Mode:      task.mode,
			Cwd:       task.cwd,
			PID:       task.pid,
			StartedAt: task.startedAt,
		})
	}
	r.mu.Unlock()
	for i := 1; i < len(tasks); i++ {
		for j := i; j > 0; j-- {
			left, right := tasks[j-1], tasks[j]
			if left.StartedAt.Before(right.StartedAt) || (left.StartedAt.Equal(right.StartedAt) && left.SessionID <= right.SessionID) {
				break
			}
			tasks[j-1], tasks[j] = tasks[j], tasks[j-1]
		}
	}
	return ListResult{OK: true, Tasks: tasks}
}

// remove deletes a finished task.
func (r *Runner) remove(id string, task *Task) {
	r.mu.Lock()
	if current, ok := r.tasks[id]; ok && current == task {
		delete(r.tasks, id)
	}
	r.mu.Unlock()
}

// Close shuts down the runner and terminates all tasks. It waits at most about
// 2.5 seconds for processes to be reaped.
func (r *Runner) Close() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	tasks := make([]*Task, 0, len(r.tasks))
	for _, task := range r.tasks {
		tasks = append(tasks, task)
	}
	r.mu.Unlock()
	for _, task := range tasks {
		task.terminate()
	}
	deadline := time.NewTimer(2500 * time.Millisecond)
	defer deadline.Stop()
	for _, task := range tasks {
		select {
		case <-task.done:
		case <-deadline.C:
			return
		}
	}
}

// Task represents a running command.
type Task struct {
	runner     *Runner
	id         string
	command    string
	mode       string
	cwd        string
	cmd        *exec.Cmd
	pid        int
	startedAt  time.Time
	stdout     *os.File
	stderr     *os.File
	stdoutDone chan struct{}
	stderrDone chan struct{}
	done       chan struct{}

	stopOnce sync.Once
	draining atomic.Bool
}

// emit sends an event.
func (t *Task) emit(event Event) {
	if t.runner == nil || t.runner.emit == nil {
		return
	}
	event.SessionID = t.id
	t.runner.emit(event)
}

// readLoop reads one output stream and pushes it in chunks.
func (t *Task) readLoop(file *os.File, stream string, finished chan struct{}) {
	defer close(finished)
	buf := make([]byte, 32<<10)
	for {
		n, err := file.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			t.emit(Event{Type: EventOutput, Stream: stream, Data: chunk})
		}
		if err != nil {
			return
		}
	}
}

// waitLoop reaps the process and emits the exit event after both output streams
// drain.
func (t *Task) waitLoop() {
	waitErr := t.cmd.Wait()
	code, signal := exitStatus(waitErr)
	t.draining.Store(true)
	// After the process exits, readers usually hit EOF quickly; if background
	// children still hold the pipes, close them after the timeout.
	if !waitFor(t.stdoutDone, time.Second) {
		_ = t.stdout.Close()
		<-t.stdoutDone
	}
	if !waitFor(t.stderrDone, time.Second) {
		_ = t.stderr.Close()
		<-t.stderrDone
	}
	_ = t.stdout.Close()
	_ = t.stderr.Close()
	t.runner.remove(t.id, t)
	t.emit(Event{Type: EventExit, ExitCode: code, Signal: signal})
	close(t.done)
}

// terminate idempotently cancels a task: TERM first, then KILL after a grace
// period. The signals are delivered to the whole process group.
func (t *Task) terminate() {
	t.stopOnce.Do(func() {
		_ = syscall.Kill(-t.pid, syscall.SIGTERM)
		go func() {
			select {
			case <-t.done:
				return
			case <-time.After(2 * time.Second):
			}
			if !t.draining.Load() {
				_ = syscall.Kill(-t.pid, syscall.SIGKILL)
			}
		}()
	})
}

// waitFor waits for the channel to close or the timeout to expire.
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
