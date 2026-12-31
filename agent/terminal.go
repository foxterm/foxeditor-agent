package agent

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

// TerminalOptions configures CreateTerminal.
//
// Zero values use the agent defaults: the login shell, a working directory
// derived from WorkspaceRoot, and an 80x24 terminal. Args is a gomobile-safe
// string list; leave it nil for the default login-shell arguments. Env is an
// optional environment builder.
type TerminalOptions struct {
	// WorkspaceRoot is the workspace used for the default working directory.
	WorkspaceRoot string
	// SessionID optionally preselects the terminal id. The agent generates one
	// when empty and returns it in TerminalInfo.
	SessionID string
	// Shell is an optional shell executable. Empty uses the login shell.
	Shell string
	// Args optionally replaces the shell arguments. Nil means the agent's
	// default login-shell arguments; an empty non-nil list means no arguments.
	Args *StringList
	// Cwd is the working directory. Relative paths resolve against WorkspaceRoot.
	Cwd string
	// Env contains optional environment overrides.
	Env *Environment
	// Cols is the terminal width; zero uses the agent default.
	Cols int
	// Rows is the terminal height; zero uses the agent default.
	Rows int
}

// TerminalInfo describes a terminal session.
type TerminalInfo struct {
	// SessionID identifies the terminal session.
	SessionID string
	// Shell is the shell executable used for the session.
	Shell string
	// Cwd is the working directory.
	Cwd string
	// Cols is the current terminal width.
	Cols int
	// Rows is the current terminal height.
	Rows int
	// PID is the process id of the shell.
	PID int
	// StartedAt is the start time in RFC 3339 format, available from list results.
	StartedAt string
}

// TerminalList is returned by ListTerminals.
type TerminalList struct {
	sessions []TerminalInfo
}

// Count returns the number of terminal sessions.
func (l *TerminalList) Count() int {
	if l == nil {
		return 0
	}
	return len(l.sessions)
}

// At returns a copy of the terminal at index, or nil when out of range.
func (l *TerminalList) At(index int) *TerminalInfo {
	if l == nil || index < 0 || index >= len(l.sessions) {
		return nil
	}
	info := l.sessions[index]
	return &info
}

// CreateTerminal creates a new interactive PTY session.
//
// Output and exit notifications are delivered as terminal/output and
// terminal/exit events. Output can arrive before this call returns, so pass a
// known SessionID in options if you need to correlate early events; otherwise
// buffer events by SessionID until the result provides the generated id.
// A nil options value creates a terminal with agent defaults.
func (s *Session) CreateTerminal(options *TerminalOptions) (*TerminalInfo, error) {
	if options == nil {
		options = &TerminalOptions{}
	}
	var argsPtr *[]string
	if options.Args != nil {
		args := options.Args.snapshot()
		if args == nil {
			args = []string{}
		}
		argsPtr = &args
	}
	requestPayload := &protocol.TerminalRequest{
		SessionID:     options.SessionID,
		WorkspaceRoot: options.WorkspaceRoot,
		Shell:         options.Shell,
		Cwd:           options.Cwd,
		Env:           options.Env.snapshot(),
		Cols:          options.Cols,
		Rows:          options.Rows,
		HasArgs:       options.Args != nil,
	}
	if argsPtr != nil {
		requestPayload.Args = *argsPtr
	}
	var wire protocol.TerminalCreateResult
	if err := s.doRequestTyped(&requestOptions{
		Channel:       protocol.ChannelTerminal,
		Action:        "create",
		SessionID:     options.SessionID,
		WorkspaceRoot: options.WorkspaceRoot,
		payload:       requestPayload,
	}, &wire); err != nil {
		return nil, err
	}
	return &TerminalInfo{
		SessionID: wire.SessionID,
		Shell:     wire.Shell,
		Cwd:       wire.Cwd,
		Cols:      wire.Cols,
		Rows:      wire.Rows,
		PID:       wire.PID,
	}, nil
}

// SendTerminalInput writes raw bytes to a terminal session. The bytes are
// carried as a typed msgp binary field.
func (s *Session) SendTerminalInput(sessionID string, data []byte) error {
	if strings.TrimSpace(sessionID) == "" {
		return fmt.Errorf("session id must not be empty")
	}
	if data == nil {
		data = []byte{}
	}
	return s.sendTerminalInput(sessionID, &protocol.TerminalRequest{Data: data})
}

// SendTerminalText writes UTF-8 text to a terminal session. Use
// SendTerminalInput for arbitrary bytes.
func (s *Session) SendTerminalText(sessionID, text string) error {
	if strings.TrimSpace(sessionID) == "" {
		return fmt.Errorf("session id must not be empty")
	}
	if !utf8.ValidString(text) {
		return fmt.Errorf("text is not valid UTF-8; use SendTerminalInput for raw bytes")
	}
	return s.sendTerminalInput(sessionID, &protocol.TerminalRequest{HasText: true, Text: text})
}

// sendTerminalInput retries a terminal input request after a transport loss
// with the same sequence number. The agent deduplicates the sequence, so the
// bytes reach the PTY at most once even when the original response was lost.
func (s *Session) sendTerminalInput(sessionID string, payload *protocol.TerminalRequest) error {
	options := &requestOptions{
		Channel:   protocol.ChannelTerminal,
		Action:    "input",
		SessionID: sessionID,
		payload:   payload,
		seq:       s.nextInputSeq(sessionID),
	}
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		err = s.doRequestTyped(options, nil)
		if err == nil || !errors.Is(err, errTransportLost) {
			return err
		}
		if waitErr := s.waitForReconnect(); waitErr != nil {
			return err
		}
		if s.sessionStream(sessionID) == nil {
			return err
		}
	}
	return err
}

// ResizeTerminal changes the PTY dimensions. The agent accepts 1 to 1000 for
// each dimension.
func (s *Session) ResizeTerminal(sessionID string, cols, rows int) error {
	if strings.TrimSpace(sessionID) == "" {
		return fmt.Errorf("session id must not be empty")
	}
	return s.doRequestTyped(&requestOptions{
		Channel:   protocol.ChannelTerminal,
		Action:    "resize",
		SessionID: sessionID,
		payload:   &protocol.TerminalRequest{Cols: cols, Rows: rows},
	}, nil)
}

// CloseTerminal closes a terminal session and terminates its process group.
func (s *Session) CloseTerminal(sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return fmt.Errorf("session id must not be empty")
	}
	return s.doRequestTyped(&requestOptions{
		Channel:   protocol.ChannelTerminal,
		Action:    "close",
		SessionID: sessionID,
		payload:   &protocol.TerminalRequest{},
	}, nil)
}

// ListTerminals returns the terminal sessions owned by this connection.
func (s *Session) ListTerminals() (*TerminalList, error) {
	var wire protocol.TerminalListResult
	if err := s.doRequestTyped(&requestOptions{
		Channel: protocol.ChannelTerminal,
		Action:  "list",
		payload: &protocol.TerminalRequest{},
	}, &wire); err != nil {
		return nil, err
	}
	result := &TerminalList{sessions: make([]TerminalInfo, len(wire.Sessions))}
	for i, session := range wire.Sessions {
		result.sessions[i] = TerminalInfo{
			SessionID: session.SessionID,
			Shell:     session.Shell,
			Cwd:       session.Cwd,
			Cols:      session.Cols,
			Rows:      session.Rows,
			PID:       session.PID,
			StartedAt: session.StartedAt.Format(time.RFC3339Nano),
		}
	}
	return result, nil
}
