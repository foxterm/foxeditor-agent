package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tinylib/msgp/msgp"

	"github.com/foxterm/foxeditor-agent/internal/config"
	"github.com/foxterm/foxeditor-agent/internal/lsp"
	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/shellenv"
	"github.com/foxterm/foxeditor-agent/internal/terminal"
)

// decodePayload decodes a typed msgp envelope payload into dest.
func decodePayload(env protocol.Envelope, dest any) error {
	if env.PayloadFormat != protocol.PayloadFormatMsgp {
		return errors.New("request payload is not msgp-encoded")
	}
	unmarshaler, ok := dest.(msgp.Unmarshaler)
	if !ok {
		return fmt.Errorf("payload type %T does not support msgp", dest)
	}
	if len(env.Payload) == 0 {
		return errors.New("message payload is empty")
	}
	if _, err := unmarshaler.UnmarshalMsg(env.Payload); err != nil {
		return fmt.Errorf("failed to decode msgp payload: %w", err)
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

// installerLanguageFromStatus maps one language-server status into the wire
// form shared by system/doctor and the LSP language registry.
func installerLanguageFromStatus(status lsp.LanguageStatus) protocol.InstallerLanguage {
	return protocol.InstallerLanguage{
		Language:     status.Language,
		Aliases:      status.Aliases,
		Name:         status.Name,
		Description:  status.Description,
		Binary:       status.Binary,
		Method:       status.Method,
		Installed:    status.Installed,
		Available:    status.Available,
		Source:       status.Source,
		Path:         status.Path,
		DefaultArgs:  status.DefaultArgs,
		Requirements: status.Requirements,
		Repo:         status.Repo,
	}
}

// failError maps domain error types to stable error codes.
func (c *client) failError(env protocol.Envelope, err error) {
	if err == nil {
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

// workingDirectory computes the initial working directory for a terminal. When
// cwd is not provided it defaults to workspaceRoot; when both are empty it
// returns an empty string and the caller's user home directory is used.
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
	case "resume":
		var req protocol.SessionResumeRequest
		if err := decodePayload(env, &req); err != nil {
			c.fail(env, protocol.CodeInvalidRequest, err.Error())
			return
		}
		sessionID := firstNonEmpty(env.SessionID, req.SessionID)
		if sessionID == "" {
			c.fail(env, protocol.CodeInvalidRequest, "session resume requires a sessionId")
			return
		}
		result, err := c.server.attachAndReplay(c.connection, c.stream, sessionID, req.LastSeq)
		if err != nil {
			c.fail(env, protocol.CodeNotFound, "unknown or expired session: "+sessionID)
			return
		}
		c.sessionMu.Lock()
		c.boundSession = sessionID
		c.sessionMu.Unlock()
		c.respond(env, &result)
	case "auth", "hello":
		// Real authentication already happened during the QUIC handshake; here we
		// only echo the handshake confirmation and host information.
		info := c.systemHostInfo(true)
		c.respond(env, &info)
	case "info":
		info := c.systemHostInfo(true)
		c.respond(env, &info)
	case "features":
		c.respond(env, &protocol.FeaturesResult{OK: true, Features: c.server.cfg.Features()})
	case "ping":
		c.respond(env, &protocol.PingResult{OK: true, Time: time.Now().UTC()})
	case "runtime":
		c.respond(env, c.server.runtimeInfo())
	case "doctor":
		report := lsp.Doctor(c.ctx, c.resolver, c.installer, c.server.version)
		tools := make([]protocol.DoctorTool, len(report.Tools))
		for i, tool := range report.Tools {
			tools[i] = protocol.DoctorTool{
				Name:      tool.Name,
				Available: tool.Available,
				Path:      tool.Path,
				Version:   tool.Version,
				Error:     tool.Error,
			}
		}
		lsps := make([]protocol.InstallerLanguage, len(report.LSPs))
		for i, status := range report.LSPs {
			lsps[i] = installerLanguageFromStatus(status)
		}
		c.respond(env, &protocol.DoctorReport{
			OK:              true,
			GeneratedAt:     report.GeneratedAt,
			ProtocolVersion: report.ProtocolVersion,
			AgentVersion:    report.AgentVersion,
			OS:              report.OS,
			Arch:            report.Arch,
			Hostname:        report.Hostname,
			Shell: protocol.DoctorShell{
				Shell:     report.Shell.Shell,
				ShellName: report.Shell.ShellName,
				LoginPath: report.Shell.LoginPath,
				Error:     report.Shell.Error,
			},
			Tools: tools,
			LSPs:  lsps,
		})
	default:
		c.fail(env, protocol.CodeUnsupportedAction, "unsupported action for system channel: "+env.Action)
	}
}

// handleLSP routes LSP channel actions. message/send writes the payload directly as raw
// LSP JSON to the child process stdin; the server never rewrites or re-serializes its
// content. Other actions use typed msgp payloads.
func (c *client) handleLSP(env protocol.Envelope) {
	switch env.Action {
	case "message", "send", "request", "notify":
		sessionID := env.SessionID
		if sessionID == "" {
			c.fail(env, protocol.CodeInvalidRequest, "lsp message requires a sessionId")
			return
		}
		if err := c.pool.Enqueue(sessionID, env.Payload); err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, &protocol.LSPSendResult{OK: true, Bytes: len(env.Payload)})
		return
	case "install", "uninstall", "languages", "status":
		c.handleLSPInstaller(env)
		return
	}
	var req protocol.LSPRequest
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
		if err := c.bindSession(sessionID); err != nil && !errors.Is(err, errSessionBound) {
			c.fail(env, protocol.CodeInvalidRequest, err.Error())
			return
		}
		result, err := c.pool.Start(c.server.processCtx, lsp.StartOptions{
			SessionID:     sessionID,
			Language:      language,
			WorkspaceRoot: workspaceFor(env, req.WorkspaceRoot),
		})
		if err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, &protocol.LSPStartResult{
			OK:            result.OK,
			SessionID:     result.SessionID,
			Language:      result.Language,
			WorkspaceRoot: result.WorkspaceRoot,
			Command:       result.Command,
			Args:          result.Args,
			Source:        result.Source,
			PID:           result.PID,
		})
	case "stop", "close":
		if sessionID == "" {
			c.fail(env, protocol.CodeInvalidRequest, "lsp stop requires a sessionId")
			return
		}
		if err := c.pool.Stop(c.server.processCtx, sessionID, 2*time.Second); err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, &protocol.LSPStopResult{OK: true, SessionID: sessionID, Stopped: true})
	case "list":
		result := c.pool.List()
		sessions := make([]protocol.LSPSessionInfo, len(result.Sessions))
		for i, session := range result.Sessions {
			sessions[i] = protocol.LSPSessionInfo{
				SessionID:     session.SessionID,
				Language:      session.Language,
				WorkspaceRoot: session.WorkspaceRoot,
				Command:       session.Command,
				PID:           session.PID,
				Source:        session.Source,
				StartedAt:     session.StartedAt,
			}
		}
		c.respond(env, &protocol.LSPListResult{OK: result.OK, Sessions: sessions})
	default:
		c.fail(env, protocol.CodeUnsupportedAction, "unsupported action for lsp channel: "+env.Action)
	}
}

// handleLSPInstaller handles language-server installation and registry queries
// on the LSP channel. Install progress is pushed as lsp/progress events.
func (c *client) handleLSPInstaller(env protocol.Envelope) {
	var req protocol.InstallerRequest
	if err := decodePayload(env, &req); err != nil {
		c.fail(env, protocol.CodeInvalidRequest, err.Error())
		return
	}
	language := firstNonEmpty(env.Language, req.Language)
	switch env.Action {
	case "install":
		if language == "" {
			c.fail(env, protocol.CodeInvalidRequest, "lsp install requires a language field")
			return
		}
		sessionID := firstNonEmpty(env.SessionID, req.SessionID)
		if sessionID == "" {
			sessionID = protocol.NewID()
		}
		if err := c.bindSession(sessionID); err != nil && !errors.Is(err, errSessionBound) {
			c.fail(env, protocol.CodeInvalidRequest, err.Error())
			return
		}
		result, err := c.installer.Install(c.server.processCtx, language, func(progress lsp.Progress) {
			c.event(protocol.ChannelLSP, protocol.ActionProgress, sessionID, progress.Language, "", &protocol.InstallerProgressEvent{
				OK:       true,
				Language: progress.Language,
				Percent:  progress.Percent,
				Status:   progress.Status,
				Done:     progress.Done,
				Error:    progress.Error,
			})
		})
		if err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, &protocol.InstallerInstallResult{
			OK:       result.OK,
			Language: result.Language,
			Binary:   result.Binary,
			Path:     result.Path,
			Binaries: result.Binaries,
		})
	case "uninstall":
		if language == "" {
			c.fail(env, protocol.CodeInvalidRequest, "lsp uninstall requires a language field")
			return
		}
		result, err := c.installer.Uninstall(language)
		if err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, &protocol.InstallerUninstallResult{
			OK:           result.OK,
			Language:     result.Language,
			Removed:      result.Removed,
			RemovedPaths: result.RemovedAt,
		})
	case "languages", "status":
		statuses := c.installer.Statuses(c.ctx, c.resolver)
		languages := make([]protocol.InstallerLanguage, len(statuses))
		for i, status := range statuses {
			languages[i] = installerLanguageFromStatus(status)
		}
		c.respond(env, &protocol.InstallerListResult{OK: true, Languages: languages})
	}
}

// handleTerminal routes terminal actions.
func (c *client) handleTerminal(env protocol.Envelope) {
	var req protocol.TerminalRequest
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
		if req.HasArgs {
			options.Args = append([]string(nil), req.Args...)
		}
		if err := c.bindSession(sessionID); err != nil && !errors.Is(err, errSessionBound) {
			c.fail(env, protocol.CodeInvalidRequest, err.Error())
			return
		}
		result, err := c.terminal.Create(c.server.processCtx, options)
		if err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, &protocol.TerminalCreateResult{
			OK:        result.OK,
			SessionID: result.SessionID,
			Shell:     result.Shell,
			Cwd:       result.Cwd,
			Cols:      result.Cols,
			Rows:      result.Rows,
			PID:       result.PID,
		})
	case "input":
		if sessionID == "" {
			c.fail(env, protocol.CodeInvalidRequest, "terminal input requires a sessionId")
			return
		}
		data := req.Data
		if req.HasText {
			data = []byte(req.Text)
		}
		written, err := c.server.applyTerminalInput(sessionID, env.Seq, data)
		if err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, &protocol.TerminalInputResult{OK: true, Bytes: written})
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
		c.respond(env, &protocol.TerminalResizeResult{OK: result.OK, Cols: result.Cols, Rows: result.Rows})
	case "close":
		if sessionID == "" {
			c.fail(env, protocol.CodeInvalidRequest, "terminal close requires a sessionId")
			return
		}
		if err := c.terminal.CloseSession(sessionID); err != nil {
			c.failError(env, err)
			return
		}
		c.respond(env, &protocol.TerminalCloseResult{OK: true, SessionID: sessionID, Closed: true})
	case "list":
		result := c.terminal.List()
		sessions := make([]protocol.TerminalInfo, len(result.Sessions))
		for i, session := range result.Sessions {
			sessions[i] = protocol.TerminalInfo{
				SessionID: session.SessionID,
				Shell:     session.Shell,
				Cwd:       session.Cwd,
				Cols:      session.Cols,
				Rows:      session.Rows,
				PID:       session.PID,
				StartedAt: session.StartedAt,
			}
		}
		c.respond(env, &protocol.TerminalListResult{OK: result.OK, Sessions: sessions})
	default:
		c.fail(env, protocol.CodeUnsupportedAction, "unsupported action for terminal channel: "+env.Action)
	}
}
