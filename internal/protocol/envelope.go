// Package protocol defines the unified JSON envelope shared by the FoxEditor Agent and the client.
//
// Every WebSocket text message is an Envelope. Server responses reuse the id from the
// request; server-initiated events carry no id and are correlated via channel, action,
// and sessionId.
package protocol

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"sync/atomic"
	"time"
)

// Protocol version. Increment this value on breaking changes and update the README in sync.
const ProtocolVersion = "1.0"

// Fixed names of the six core channels.
const (
	ChannelSystem    = "system"
	ChannelFS        = "fs"
	ChannelLSP       = "lsp"
	ChannelInstaller = "installer"
	ChannelTerminal  = "terminal"
	ChannelTask      = "task"
)

// Common action names pushed by the server.
const (
	ActionChanged  = "changed"
	ActionProgress = "progress"
	ActionOutput   = "output"
	ActionExit     = "exit"
	ActionMessage  = "message"
	ActionStderr   = "stderr"
	ActionError    = "error"
	ActionReady    = "ready"
)

// Envelope is the unified multiplexing envelope on the WebSocket.
type Envelope struct {
	// ID is the unique request identifier (UUID v4); responses must echo the same value.
	ID string `json:"id,omitempty"`
	// Channel is the target channel; see the Channel* constants.
	Channel string `json:"channel"`
	// Action is the action name within the channel.
	Action string `json:"action"`
	// SessionID correlates LSP processes, terminals, tasks, and file-watching sessions.
	SessionID string `json:"sessionId,omitempty"`
	// Language is the language identifier used when installing and launching LSP servers.
	Language string `json:"language,omitempty"`
	// WorkspaceRoot is the scope root for filesystem operations and the default working directory for LSP and tasks.
	WorkspaceRoot string `json:"workspaceRoot,omitempty"`
	// Payload is the channel-specific JSON payload. Raw LSP messages are placed into this field unchanged.
	Payload json.RawMessage `json:"payload"`
}

// ErrorInfo is structured error information exposed to clients.
type ErrorInfo struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ErrorPayload is the unified payload format for all failure responses.
type ErrorPayload struct {
	OK    bool      `json:"ok"`
	Error ErrorInfo `json:"error"`
}

// NewErrorPayload constructs a standard error payload.
func NewErrorPayload(code, message string) ErrorPayload {
	if message == "" {
		message = DefaultErrorMessage(code)
	}
	return ErrorPayload{
		OK:    false,
		Error: ErrorInfo{Code: code, Message: message},
	}
}

// EmptyPayload returns JSON representing an empty object, avoiding null.
func EmptyPayload() json.RawMessage {
	return json.RawMessage("{}")
}

// NewEnvelope constructs an envelope from any serializable object. A nil payload becomes {}.
func NewEnvelope(channel, action, sessionID string, payload any) (Envelope, error) {
	env := Envelope{
		Channel:   channel,
		Action:    action,
		SessionID: sessionID,
		Payload:   EmptyPayload(),
	}
	if payload == nil {
		return env, nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return Envelope{}, fmt.Errorf("failed to serialize payload: %w", err)
	}
	env.Payload = raw
	return env, nil
}

// NewRawEnvelope constructs an envelope from already-encoded JSON.
// The function copies the supplied bytes so the caller can safely reuse the original slice.
func NewRawEnvelope(channel, action, sessionID string, payload json.RawMessage) Envelope {
	clone := make(json.RawMessage, len(payload))
	copy(clone, payload)
	if len(clone) == 0 {
		clone = EmptyPayload()
	}
	return Envelope{
		Channel:   channel,
		Action:    action,
		SessionID: sessionID,
		Payload:   clone,
	}
}

// NormalizePayload normalizes a missing payload to {}.
func NormalizePayload(payload json.RawMessage) json.RawMessage {
	if len(payload) == 0 {
		return EmptyPayload()
	}
	return payload
}

// fallbackIDCounter only participates in unique ID generation when the system cryptographic randomness source is unavailable.
var fallbackIDCounter atomic.Uint64

// NewID generates a UUID v4. It prefers crypto/rand and falls back to a SHA-256 digest of
// the process ID, nanosecond time, and an atomic counter, preserving in-process uniqueness.
func NewID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		seed := fmt.Sprintf("%d|%d|%d", time.Now().UnixNano(), os.Getpid(), fallbackIDCounter.Add(1))
		sum := sha256.Sum256([]byte(seed))
		copy(b[:], sum[:16])
	}
	// Set the version and variant bits per RFC 9562.
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
