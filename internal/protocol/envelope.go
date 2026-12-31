// Package protocol defines the FoxEditor Agent wire envelope, typed channel
// payloads and authentication messages carried in msgp frames.
//
// Server responses reuse the id from the request; server-initiated events carry
// no id and are correlated via channel, action, and sessionId. Most channel
// payloads are typed msgp structures; LSP message payloads remain raw JSON-RPC
// by nature of the Language Server Protocol.
package protocol

import (
	"crypto/rand"
	"crypto/sha256"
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
	ChannelForward   = "forward"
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

// Envelope is the channel-level multiplexing envelope carried inside Message.
type Envelope struct {
	// ID is the unique request identifier (UUID v4); responses must echo the same value.
	ID string
	// Channel is the target channel; see the Channel* constants.
	Channel string
	// Action is the action name within the channel.
	Action string
	// SessionID correlates LSP processes, terminals, tasks, and file-watching sessions.
	SessionID string
	// Language is the language identifier used when installing and launching LSP servers.
	Language string
	// WorkspaceRoot is the scope root for filesystem operations and the default working directory for LSP and tasks.
	WorkspaceRoot string
	// PayloadFormat identifies how Payload is encoded.
	PayloadFormat uint8
	// Seq is the per-session input sequence for idempotent request retries. It
	// is zero for requests that do not need deduplication.
	Seq uint64
	// Payload is the channel-specific typed payload bytes. Raw LSP JSON-RPC messages are placed into this field unchanged.
	Payload []byte
}

// NewRawEnvelope constructs an envelope from an already-encoded payload. The
// supplied bytes are copied so the caller can reuse the original slice.
func NewRawEnvelope(channel, action, sessionID string, payload []byte) Envelope {
	clone := make([]byte, len(payload))
	copy(clone, payload)
	return Envelope{
		Channel:   channel,
		Action:    action,
		SessionID: sessionID,
		Payload:   clone,
	}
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
