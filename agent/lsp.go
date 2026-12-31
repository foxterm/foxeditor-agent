package agent

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

// LSPStartResult describes a language server process started by StartLSP.
type LSPStartResult struct {
	// SessionID identifies the LSP session in subsequent messages, stop calls
	// and lsp events.
	SessionID string
	// Language is the canonical language identifier.
	Language string
	// WorkspaceRoot is the workspace directory used for the server.
	WorkspaceRoot string
	// Command is the resolved language server executable.
	Command string
	// Args are the arguments used to start the server.
	Args *StringList
	// Source reports where the executable was resolved from (config, managed or
	// path).
	Source string
	// PID is the operating system process id of the language server.
	PID int
}

// LSPSessionInfo describes one language server session returned by ListLSP.
type LSPSessionInfo struct {
	// SessionID identifies the LSP session.
	SessionID string
	// Language is the canonical language identifier.
	Language string
	// WorkspaceRoot is the workspace directory used for the server.
	WorkspaceRoot string
	// Command is the resolved language server executable.
	Command string
	// PID is the operating system process id of the language server.
	PID int
	// Source reports where the executable was resolved from.
	Source string
	// StartedAt is the start time in RFC 3339 format.
	StartedAt string
}

// LSPListResult is returned by ListLSP.
type LSPListResult struct {
	sessions []LSPSessionInfo
}

// Count returns the number of running LSP sessions.
func (r *LSPListResult) Count() int {
	if r == nil {
		return 0
	}
	return len(r.sessions)
}

// At returns a copy of the session at index, or nil when out of range.
func (r *LSPListResult) At(index int) *LSPSessionInfo {
	if r == nil || index < 0 || index >= len(r.sessions) {
		return nil
	}
	info := r.sessions[index]
	return &info
}

type lspStartWire struct {
	SessionID     string   `json:"sessionId"`
	Language      string   `json:"language"`
	WorkspaceRoot string   `json:"workspaceRoot"`
	Command       string   `json:"command"`
	Args          []string `json:"args"`
	Source        string   `json:"source"`
	PID           int      `json:"pid"`
}

type lspSessionWire struct {
	SessionID     string `json:"sessionId"`
	Language      string `json:"language"`
	WorkspaceRoot string `json:"workspaceRoot"`
	Command       string `json:"command"`
	PID           int    `json:"pid"`
	Source        string `json:"source"`
	StartedAt     string `json:"startedAt"`
}

type lspListWire struct {
	Sessions []lspSessionWire `json:"sessions"`
}

// StartLSP starts an LSP stdio process for a language and workspace.
//
// An empty sessionID lets the agent generate one, which is returned in the
// result. The client remains responsible for sending the LSP initialize
// handshake through SendLSPMessage and for handling JSON-RPC messages delivered
// as lsp/message events.
func (s *Session) StartLSP(workspaceRoot, language, sessionID string) (*LSPStartResult, error) {
	if strings.TrimSpace(language) == "" {
		return nil, fmt.Errorf("language must not be empty")
	}
	response, err := s.doRequest(&RequestOptions{
		Channel:       protocol.ChannelLSP,
		Action:        "start",
		SessionID:     sessionID,
		Language:      language,
		WorkspaceRoot: workspaceRoot,
		PayloadJSON:   "{}",
	})
	if err != nil {
		return nil, err
	}
	var wire lspStartWire
	if err := decodeResult(response, &wire); err != nil {
		return nil, err
	}
	return &LSPStartResult{
		SessionID:     wire.SessionID,
		Language:      wire.Language,
		WorkspaceRoot: wire.WorkspaceRoot,
		Command:       wire.Command,
		Args:          newStringList(wire.Args),
		Source:        wire.Source,
		PID:           wire.PID,
	}, nil
}

// SendLSPMessage writes one complete LSP JSON message to a session's stdin.
//
// messageJSON must be the JSON-RPC message itself, for example
// {"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}. The client adds
// the Content-Length framing on the agent side; the payload is sent unchanged.
// The server's byte count acknowledgement is not returned by this method.
func (s *Session) SendLSPMessage(sessionID, messageJSON string) error {
	if strings.TrimSpace(sessionID) == "" {
		return fmt.Errorf("session id must not be empty")
	}
	if !json.Valid([]byte(messageJSON)) {
		return fmt.Errorf("LSP message must be valid JSON")
	}
	response, err := s.doRequest(&RequestOptions{
		Channel:     protocol.ChannelLSP,
		Action:      "message",
		SessionID:   sessionID,
		PayloadJSON: messageJSON,
	})
	if err != nil {
		return err
	}
	return responseError(response)
}

// StopLSP stops an LSP session and terminates its process group.
func (s *Session) StopLSP(sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return fmt.Errorf("session id must not be empty")
	}
	response, err := s.doRequest(&RequestOptions{
		Channel:     protocol.ChannelLSP,
		Action:      "stop",
		SessionID:   sessionID,
		PayloadJSON: "{}",
	})
	if err != nil {
		return err
	}
	return responseError(response)
}

// ListLSP returns the running LSP sessions for this connection.
func (s *Session) ListLSP() (*LSPListResult, error) {
	response, err := s.doRequest(&RequestOptions{
		Channel:     protocol.ChannelLSP,
		Action:      "list",
		PayloadJSON: "{}",
	})
	if err != nil {
		return nil, err
	}
	var wire lspListWire
	if err := decodeResult(response, &wire); err != nil {
		return nil, err
	}
	result := &LSPListResult{sessions: make([]LSPSessionInfo, len(wire.Sessions))}
	for i, session := range wire.Sessions {
		result.sessions[i] = LSPSessionInfo{
			SessionID:     session.SessionID,
			Language:      session.Language,
			WorkspaceRoot: session.WorkspaceRoot,
			Command:       session.Command,
			PID:           session.PID,
			Source:        session.Source,
			StartedAt:     session.StartedAt,
		}
	}
	return result, nil
}
