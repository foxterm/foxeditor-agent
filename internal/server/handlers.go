package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/foxterm/foxeditor-agent/internal/config"
	agentfs "github.com/foxterm/foxeditor-agent/internal/fs"
	"github.com/foxterm/foxeditor-agent/internal/lsp"
	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/shellenv"
	"github.com/foxterm/foxeditor-agent/internal/task"
	"github.com/foxterm/foxeditor-agent/internal/terminal"
)

// decodePayload decodes the envelope payload into the given struct. Empty payloads and
// null are both treated as an empty object.
func decodePayload(env protocol.Envelope, dest any) error {
	if len(env.Payload) == 0 || string(env.Payload) == "null" {
		return nil
	}
	if err := json.Unmarshal(env.Payload, dest); err != nil {
		return fmt.Errorf("failed to decode payload: %w", err)
	}
	return nil
}

// firstNonEmpty returns the first non-empty string.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// workspaceFor prefers the envelope's top-level workspaceRoot, then falls back to the
// same field inside the payload.
func workspaceFor(env protocol.Envelope, payloadRoot string) string {
	return firstNonEmpty(env.WorkspaceRoot, payloadRoot)
}

// failError maps domain error types to stable error codes.
func (c *client) failError(env protocol.Envelope, err error) {
	if err == nil {
		return
	}
	var fsErr *agentfs.Error
	if errors.As(err, &fsErr) {
		c.fail(env, fsErr.Code, fsErr.Message)
		return
	}
	var lspErr *lsp.Error
	if errors.As(err, &lspErr) {
		c.fail(env, lspErr.Code, lspErr.Message)
		return
	}
	var terminalErr *terminal.Error
	if errors.As(err, &terminalErr) {
		c.fail(env, terminalErr.Code, terminalErr.Message)
		return
	}
	var taskErr *task.Error
	if errors.As(err, &taskErr) {
		c.fail(env, taskErr.Code, taskErr.Message)
		return
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		c.fail(env, protocol.CodeCanceled, "The request was canceled.")
		return
	}
	c.fail(env, protocol.CodeInternal, err.Error())
}

// validateEnvMap validates the format of client-supplied environment variables.
func validateEnvMap(env map[string]string) error {
	for key, value := range env {
		if key == "" || strings.ContainsAny(key, "=\x00") {
			return fmt.Errorf("invalid environment variable name: %q", key)
		}
		if strings.ContainsRune(value, 0) {
			return fmt.Errorf("value of environment variable %s contains a NUL character", key)
		}
	}
	return nil
}

// resolveExistingDir resolves a path to an existing directory. Relative paths are
// resolved against base.
func resolveExistingDir(pathValue, base string) (string, error) {
	expanded, err := config.ExpandHome(strings.TrimSpace(pathValue))
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(expanded) {
		expanded = filepath.Join(base, expanded)
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("directory does not exist: %w", err)
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("not a directory: %s", real)
	}
	return real, nil
}

// workingDirectory computes the initial working directory for a terminal/task. When cwd
// is not provided it defaults to workspaceRoot; when both are empty it returns an empty
// string and the caller's user home directory is used.
func workingDirectory(workspaceRoot, cwd string) (string, error) {
	root := strings.TrimSpace(workspaceRoot)
	base := shellenv.Home()
	resolvedRoot := ""
	if root != "" {
		resolved, err := resolveExistingDir(root, base)
		if err != nil {
			return "", fmt.Errorf("invalid workspaceRoot: %w", err)
		}
		resolvedRoot = resolved
		base = resolved
	}
	if strings.TrimSpace(cwd) == "" {
		return resolvedRoot, nil
	}
	resolved, err := resolveExistingDir(cwd, base)
	if err != nil {
		return "", fmt.Errorf("invalid cwd: %w", err)
	}
	return resolved, nil
}

// handleSystem handles the authentication handshake, host information, feature toggles,
// and doctor.
func (c *client) handleSystem(env protocol.Envelope) {
	switch env.Action {
	case "auth", "hello":
		// Real authentication already happened during the WebSocket upgrade; here we only
		// echo the handshake confirmation and host information.
		c.respond(env, c.systemPayload(true))
	case "info":
		c.respond(env, c.systemPayload(true))
	case "features":
		c.respond(env, featuresResponse{OK: true, Features: c.server.cfg.Features()})
	case "ping":
		c.respond(env, map[string]any{"ok": true, "time": time.Now().UTC()})
	case "doctor":
		report := lsp.Doctor(c.ctx, c.resolver, c.installer, c.server.version)
		c.respond(env, doctorResponse{OK: true, DoctorReport: &report})
	default:
		c.fail(env, protocol.CodeUnsupportedAction, "unsupported action for system channel: "+env.Action)
	}
}

// featuresResponse is the response for system features.
type featuresResponse struct {
	OK       bool            `json:"ok"`
	Features map[string]bool `json:"features"`
}

// doctorResponse spreads the doctor report directly at the top level of the payload.
type doctorResponse struct {
	OK bool `json:"ok"`
	*lsp.DoctorReport
}

// fsRequest collects all request fields for the filesystem channel.
type fsRequest struct {
	WorkspaceRoot  string `json:"workspaceRoot"`
	Path           string `json:"path"`
	Encoding       string `json:"encoding"`
	Content        string `json:"content"`
	From           string `json:"from"`
	To             string `json:"to"`
	Recursive      bool   `json:"recursive"`
	Overwrite      bool   `json:"overwrite"`
	IncludeIgnored bool   `json:"includeIgnored"`
	ID             string `json:"id"`
	WatchID        string `json:"watchId"`
	SessionID      string `json:"sessionId"`
}

// watchIDFor computes the id used for watch/unwatch: payload.id > payload.watchId >
// envelope sessionId > payload.sessionId; if none is present for watch, a new UUID is
// generated.
func watchIDFor(env protocol.Envelope, req fsRequest, generate bool) string {
	id := firstNonEmpty(req.ID, req.WatchID, env.SessionID, req.SessionID)
	if id == "" && generate {
		id = protocol.NewID()
	}
	return id
}

// handleFS routes filesystem actions. All paths are validated against the workspace in
// fs.Manager.
func (c *client) handleFS(env protocol.Envelope) {
	var req fsRequest
	if err := decodePayload(env, &req); err != nil {
		c.fail(env, protocol.CodeInvalidRequest, err.Error())
		return
	}
	root := workspaceFor(env, req.WorkspaceRoot)
	switch env.Action {
	case "list":
		result, err := c.fsManager.List(root, req.Path, req.IncludeIgnored)
		if err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, result)
	case "read":
		result, err := c.fsManager.Read(root, req.Path, req.Encoding)
		if err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, result)
	case "write":
		result, err := c.fsManager.Write(root, req.Path, req.Content, req.Encoding)
		if err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, result)
	case "mkdir":
		result, err := c.fsManager.Mkdir(root, req.Path)
		if err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, result)
	case "rename":
		result, err := c.fsManager.Rename(root, req.From, req.To, req.Overwrite)
		if err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, result)
	case "delete":
		result, err := c.fsManager.Delete(root, req.Path, req.Recursive)
		if err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, result)
	case "watch":
		id := watchIDFor(env, req, true)
		result, err := c.fsManager.Watch(root, req.Path, id)
		if err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, result)
	case "unwatch":
		id := watchIDFor(env, req, false)
		if id == "" {
			c.fail(env, protocol.CodeInvalidRequest, "unwatch requires payload.id, payload.watchId, or envelope sessionId")
			return
		}
		if err := c.fsManager.Unwatch(id); err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, map[string]any{"ok": true, "watchId": id, "unwatched": true})
	default:
		c.fail(env, protocol.CodeUnsupportedAction, "unsupported action for fs channel: "+env.Action)
	}
}

// lspRequest collects extra fields for the LSP channel; canonical fields take precedence
// at the envelope top level.
type lspRequest struct {
	SessionID     string `json:"sessionId"`
	Language      string `json:"language"`
	WorkspaceRoot string `json:"workspaceRoot"`
}

// lspSendResult is the response for lsp message.
type lspSendResult struct {
	OK    bool `json:"ok"`
	Bytes int  `json:"bytes"`
}

// lspStopResult is the response for lsp stop.
type lspStopResult struct {
	OK        bool   `json:"ok"`
	SessionID string `json:"sessionId"`
	Stopped   bool   `json:"stopped"`
}

// handleLSP routes LSP channel actions. message/send writes the payload directly as raw
// LSP JSON to the child process stdin; the server never rewrites or re-serializes its
// content.
func (c *client) handleLSP(env protocol.Envelope) {
	var req lspRequest
	if err := decodePayload(env, &req); err != nil {
		c.fail(env, protocol.CodeInvalidRequest, err.Error())
		return
	}
	sessionID := firstNonEmpty(env.SessionID, req.SessionID)
	switch env.Action {
	case "start", "open", "spawn":
		if sessionID == "" {
			sessionID = protocol.NewID()
		}
		language := firstNonEmpty(env.Language, req.Language)
		if language == "" {
			c.fail(env, protocol.CodeInvalidRequest, "lsp start requires a language field")
			return
		}
		result, err := c.pool.Start(c.ctx, lsp.StartOptions{
			SessionID:     sessionID,
			Language:      language,
			WorkspaceRoot: workspaceFor(env, req.WorkspaceRoot),
		})
		if err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, result)
	case "message", "send", "request", "notify":
		if sessionID == "" {
			c.fail(env, protocol.CodeInvalidRequest, "lsp message requires a sessionId")
			return
		}
		if err := c.pool.Send(sessionID, env.Payload); err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, lspSendResult{OK: true, Bytes: len(env.Payload)})
	case "stop", "close":
		if sessionID == "" {
			c.fail(env, protocol.CodeInvalidRequest, "lsp stop requires a sessionId")
			return
		}
		if err := c.pool.Stop(c.ctx, sessionID, 2*time.Second); err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, lspStopResult{OK: true, SessionID: sessionID, Stopped: true})
	case "list":
		c.respond(env, c.pool.List())
	default:
		c.fail(env, protocol.CodeUnsupportedAction, "unsupported action for lsp channel: "+env.Action)
	}
}

// installerRequest contains request fields for the installer channel.
type installerRequest struct {
	Language  string `json:"language"`
	SessionID string `json:"sessionId"`
}

// installerListResult is the response for installer list.
type installerListResult struct {
	OK        bool                 `json:"ok"`
	Languages []lsp.LanguageStatus `json:"languages"`
}

// handleInstaller handles installation, uninstallation, and language status queries.
// Install progress is pushed in real time as installer/progress events, followed by the
// final install result.
func (c *client) handleInstaller(env protocol.Envelope) {
	var req installerRequest
	if err := decodePayload(env, &req); err != nil {
		c.fail(env, protocol.CodeInvalidRequest, err.Error())
		return
	}
	language := firstNonEmpty(env.Language, req.Language)
	switch env.Action {
	case "install":
		if language == "" {
			c.fail(env, protocol.CodeInvalidRequest, "installer install requires a language field")
			return
		}
		sessionID := firstNonEmpty(env.SessionID, req.SessionID)
		result, err := c.installer.Install(c.ctx, language, func(progress lsp.Progress) {
			c.event(protocol.ChannelInstaller, protocol.ActionProgress, sessionID, progress.Language, "", progress)
		})
		if err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, result)
	case "uninstall":
		if language == "" {
			c.fail(env, protocol.CodeInvalidRequest, "installer uninstall requires a language field")
			return
		}
		result, err := c.installer.Uninstall(language)
		if err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, result)
	case "list", "status":
		statuses := c.installer.Statuses(c.ctx, c.resolver)
		c.respond(env, installerListResult{OK: true, Languages: statuses})
	default:
		c.fail(env, protocol.CodeUnsupportedAction, "unsupported action for installer channel: "+env.Action)
	}
}

// terminalRequest contains request fields for the terminal channel.
type terminalRequest struct {
	SessionID     string            `json:"sessionId"`
	WorkspaceRoot string            `json:"workspaceRoot"`
	Data          string            `json:"data"`
	Text          *string           `json:"text"`
	Encoding      string            `json:"encoding"`
	Cols          int               `json:"cols"`
	Rows          int               `json:"rows"`
	Shell         string            `json:"shell"`
	Args          *[]string         `json:"args"`
	Cwd           string            `json:"cwd"`
	Env           map[string]string `json:"env"`
}

// terminalInputResult is the response for terminal input.
type terminalInputResult struct {
	OK    bool `json:"ok"`
	Bytes int  `json:"bytes"`
}

// terminalCloseResult is the response for terminal close.
type terminalCloseResult struct {
	OK        bool   `json:"ok"`
	SessionID string `json:"sessionId"`
	Closed    bool   `json:"closed"`
}

// handleTerminal routes terminal actions. Input and output both use Base64 (UTF-8 may
// also be used explicitly).
func (c *client) handleTerminal(env protocol.Envelope) {
	var req terminalRequest
	if err := decodePayload(env, &req); err != nil {
		c.fail(env, protocol.CodeInvalidRequest, err.Error())
		return
	}
	sessionID := firstNonEmpty(env.SessionID, req.SessionID)
	switch env.Action {
	case "create", "open", "start":
		if sessionID == "" {
			sessionID = protocol.NewID()
		}
		if err := validateEnvMap(req.Env); err != nil {
			c.fail(env, protocol.CodeInvalidRequest, err.Error())
			return
		}
		if req.Cols < 0 || req.Rows < 0 || req.Cols > terminal.MaxDimension || req.Rows > terminal.MaxDimension {
			c.fail(env, protocol.CodeInvalidRequest, "terminal dimensions are out of the allowed range")
			return
		}
		cwd, err := workingDirectory(workspaceFor(env, req.WorkspaceRoot), req.Cwd)
		if err != nil {
			c.fail(env, protocol.CodeInvalidRequest, err.Error())
			return
		}
		options := terminal.CreateOptions{
			SessionID: sessionID,
			Shell:     req.Shell,
			Cwd:       cwd,
			Env:       req.Env,
			Cols:      uint16(req.Cols),
			Rows:      uint16(req.Rows),
		}
		if req.Args != nil {
			options.Args = append([]string(nil), (*req.Args)...)
		}
		result, err := c.terminal.Create(c.ctx, options)
		if err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, result)
	case "input":
		if sessionID == "" {
			c.fail(env, protocol.CodeInvalidRequest, "terminal input requires a sessionId")
			return
		}
		data, err := decodeTerminalInput(req)
		if err != nil {
			c.fail(env, protocol.CodeInvalidRequest, err.Error())
			return
		}
		if err := c.terminal.Input(sessionID, data); err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, terminalInputResult{OK: true, Bytes: len(data)})
	case "resize":
		if sessionID == "" {
			c.fail(env, protocol.CodeInvalidRequest, "terminal resize requires a sessionId")
			return
		}
		if req.Cols <= 0 || req.Rows <= 0 || req.Cols > terminal.MaxDimension || req.Rows > terminal.MaxDimension {
			c.fail(env, protocol.CodeInvalidRequest, "cols and rows must be between 1 and 1000")
			return
		}
		result, err := c.terminal.Resize(sessionID, uint16(req.Cols), uint16(req.Rows))
		if err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, result)
	case "close":
		if sessionID == "" {
			c.fail(env, protocol.CodeInvalidRequest, "terminal close requires a sessionId")
			return
		}
		if err := c.terminal.CloseSession(sessionID); err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, terminalCloseResult{OK: true, SessionID: sessionID, Closed: true})
	case "list":
		c.respond(env, c.terminal.List())
	default:
		c.fail(env, protocol.CodeUnsupportedAction, "unsupported action for terminal channel: "+env.Action)
	}
}

// decodeTerminalInput decodes terminal input. The text field represents a raw UTF-8
// string and takes highest precedence; otherwise data is read, and is Base64-decoded when
// encoding is empty/base64 or used as-is when encoding is utf8.
func decodeTerminalInput(req terminalRequest) ([]byte, error) {
	if req.Text != nil {
		return []byte(*req.Text), nil
	}
	encoding := strings.ToLower(strings.TrimSpace(req.Encoding))
	switch encoding {
	case "", "base64", "b64":
		if req.Data == "" {
			return nil, nil
		}
		decoded, err := base64.StdEncoding.DecodeString(req.Data)
		if err != nil {
			return nil, fmt.Errorf("failed to Base64-decode terminal input: %w", err)
		}
		return decoded, nil
	case "utf8", "utf-8", "text":
		return []byte(req.Data), nil
	default:
		return nil, fmt.Errorf("unsupported terminal input encoding: %q", req.Encoding)
	}
}

// taskRequest contains request fields for the task channel.
type taskRequest struct {
	SessionID     string            `json:"sessionId"`
	WorkspaceRoot string            `json:"workspaceRoot"`
	Command       string            `json:"command"`
	Args          *[]string         `json:"args"`
	Shell         string            `json:"shell"`
	Cwd           string            `json:"cwd"`
	Env           map[string]string `json:"env"`
}

// taskCancelResult is the response for task cancel.
type taskCancelResult struct {
	OK         bool   `json:"ok"`
	SessionID  string `json:"sessionId"`
	Cancelling bool   `json:"cancelling"`
}

// handleTask routes streaming command execution actions.
//
// Contract:
//   - task run: when payload.args is omitted, the command string is executed through the
//     user's login shell; when payload.args is present (including an empty array), it
//     execs directly instead.
//   - task exec: always execs command + args directly, without a shell.
//   - Output is pushed via task/output events and the exit code via task/exit events.
func (c *client) handleTask(env protocol.Envelope) {
	var req taskRequest
	if err := decodePayload(env, &req); err != nil {
		c.fail(env, protocol.CodeInvalidRequest, err.Error())
		return
	}
	sessionID := firstNonEmpty(env.SessionID, req.SessionID)
	switch env.Action {
	case "run", "start", "exec":
		if sessionID == "" {
			sessionID = protocol.NewID()
		}
		if strings.TrimSpace(req.Command) == "" {
			c.fail(env, protocol.CodeInvalidRequest, "command must not be empty")
			return
		}
		if err := validateEnvMap(req.Env); err != nil {
			c.fail(env, protocol.CodeInvalidRequest, err.Error())
			return
		}
		cwd, err := workingDirectory(workspaceFor(env, req.WorkspaceRoot), req.Cwd)
		if err != nil {
			c.fail(env, protocol.CodeInvalidRequest, err.Error())
			return
		}
		mode := task.ModeShell
		args := []string(nil)
		switch env.Action {
		case "exec":
			mode = task.ModeDirect
			if req.Args != nil {
				args = append([]string(nil), (*req.Args)...)
			}
		case "run", "start":
			if req.Args != nil {
				mode = task.ModeDirect
				args = append([]string(nil), (*req.Args)...)
			}
		}
		result, err := c.tasks.Start(c.ctx, task.StartOptions{
			SessionID: sessionID,
			Command:   req.Command,
			Args:      args,
			Mode:      mode,
			Shell:     req.Shell,
			Cwd:       cwd,
			Env:       req.Env,
		})
		if err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, result)
	case "cancel":
		if sessionID == "" {
			c.fail(env, protocol.CodeInvalidRequest, "task cancel requires a sessionId")
			return
		}
		if err := c.tasks.Cancel(sessionID); err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, taskCancelResult{OK: true, SessionID: sessionID, Cancelling: true})
	case "list":
		c.respond(env, c.tasks.List())
	default:
		c.fail(env, protocol.CodeUnsupportedAction, "unsupported action for task channel: "+env.Action)
	}
}
