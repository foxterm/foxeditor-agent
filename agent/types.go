package agent

// ProtocolError describes a stable error returned by the agent protocol.
//
// Code is a machine-readable error code such as not_found or outside_workspace.
// Message is the human-readable English detail. Error formats the pair as
// "code: message" so the code is preserved when gomobile maps Go errors to
// NSError.
type ProtocolError struct {
	// Code is the stable machine-readable error code.
	Code string
	// Message is the human-readable English error message.
	Message string
}

// Error implements the error interface.
func (e *ProtocolError) Error() string {
	if e == nil {
		return "<nil>"
	}
	switch {
	case e.Code == "" && e.Message == "":
		return "agent protocol error"
	case e.Code == "":
		return e.Message
	case e.Message == "":
		return e.Code
	default:
		return e.Code + ": " + e.Message
	}
}

// requestOptions carries the fields of one typed request. Session methods
// populate both the envelope fields and the typed payload; callers use the
// generated methods rather than constructing it directly.
type requestOptions struct {
	// Channel is one of system, lsp or terminal.
	Channel string
	// Action is the channel-specific action name.
	Action string
	// SessionID is the optional session id for session-scoped operations.
	SessionID string
	// Language is the optional language identifier for LSP actions.
	Language string
	// WorkspaceRoot is the optional workspace root for LSP and terminal actions.
	WorkspaceRoot string

	// payload is the typed payload encoded as msgp. It is intentionally
	// unexported so the public Go and gomobile API stays unchanged.
	payload any
	// seq is the per-session input sequence used for idempotent retries.
	seq uint64
	// bypassReconnectWait lets the reconnect loop send session/resume requests
	// while the session is still marked as reconnecting.
	bypassReconnectWait bool
}

// HostInfo describes the agent host that answered a QUIC connection.
//
// The same fields are returned in the initial system/ready event, in
// system/info responses and in system/auth responses.
type HostInfo struct {
	// Authenticated is true when the agent confirmed the token handshake.
	Authenticated bool
	// AgentVersion is the running agent version.
	AgentVersion string
	// ProtocolVersion is the channel protocol version, currently "1.0".
	ProtocolVersion string
	// Hostname is the operating system host name.
	Hostname string
	// OS is the operating system identifier reported by Go (darwin or linux).
	OS string
	// Arch is the processor architecture (amd64 or arm64).
	Arch string
	// PID is the agent process id.
	PID int
	// StartedAt is the agent start time in RFC 3339 format.
	StartedAt string
	// UptimeSeconds is the number of seconds the agent has been running.
	UptimeSeconds int
	// Features reports which channels are enabled. It is never nil for a
	// successfully connected session.
	Features *FeatureSet
}

// FeatureSet reports the feature switches advertised by the agent.
type FeatureSet struct {
	// System indicates the system channel, which is always enabled.
	System bool
	// LSP indicates the language server channel.
	LSP bool
	// Terminal indicates the interactive terminal channel.
	Terminal bool
}

// PingResult is returned by Session.Ping.
type PingResult struct {
	// Time is the agent's current UTC time in RFC 3339 format.
	Time string
}

// Event is a server-initiated message delivered to an EventHandler.
//
// Envelope fields are populated for every event. The typed fields below are
// populated for the known agent events. PayloadJSON contains the raw JSON-RPC
// payload for lsp/message events; typed msgp events populate the typed fields
// and leave PayloadJSON empty.
//
// LSP message events (channel lsp, action message) carry an arbitrary JSON-RPC
// message in PayloadJSON. Their payload is intentionally not interpreted, so
// OK, ErrorCode and the other typed fields are not meaningful for those events.
type Event struct {
	// Channel is one of system, lsp or terminal.
	Channel string
	// Action is the event action name.
	Action string
	// SessionID correlates LSP, terminal and LSP install events.
	SessionID string
	// Language is the language identifier for LSP events.
	Language string
	// WorkspaceRoot is the workspace root supplied by the agent when present.
	WorkspaceRoot string
	// Seq is the per-session event sequence number. It increases across
	// reconnects and can be used to deduplicate replayed events. Control events
	// that do not belong to a logical session use zero.
	Seq int64
	// PayloadJSON is the raw JSON-RPC payload for lsp/message events; it is
	// empty for typed msgp events.
	PayloadJSON string
	// OK is the payload's ok flag for known agent events. It is not meaningful
	// for raw LSP message events.
	OK bool
	// ErrorCode is the stable protocol error code when the payload contains an
	// error object.
	ErrorCode string
	// ErrorMessage is the error detail from an error object or an installer
	// failure string.
	ErrorMessage string
	// Data contains decoded output bytes for terminal output events.
	// The wire payload is Base64; the client decodes it before delivery.
	Data []byte
	// Text contains the decoded text for known text events such as lsp/stderr.
	Text string
	// ExitCode is the process exit code for lsp and terminal exit events.
	ExitCode int
	// Signal is the terminating signal name when available.
	Signal string
	// Percent is the installation progress percentage for LSP install progress events.
	Percent int
	// Status is the human-readable LSP install progress status.
	Status string
	// Done reports whether an LSP install progress event is the final event.
	Done bool
	// DroppedEvents is set by the SDK's bounded event queue on the first event
	// delivered for a session/channel after one or more preceding events for
	// that same session/channel were dropped. It is the number of lost events
	// (zero when no loss occurred). The SDK attaches the count to the next
	// delivered event rather than emitting a separate synthetic event.
	DroppedEvents int
	// DroppedBytes is the approximate payload size of the events counted by
	// DroppedEvents. It is SDK-local metadata and is not carried on the wire.
	DroppedBytes int64
}

// EventHandler receives asynchronous events from a Session.
//
// Callbacks are invoked sequentially on a background goroutine. Swift and
// Objective-C callers should dispatch UI work to the main thread. A callback
// may call Session methods, including Close, and those requests are serviced
// even while the callback is waiting. The SDK event queue is bounded; a slow
// callback can cause high-volume terminal output or LSP stderr to be
// dropped, with DroppedEvents/DroppedBytes reported on the next event for that
// session/channel. Return quickly to avoid such loss.
//
// OnEvent receives server-initiated events after the initial system/ready
// event, which is consumed by ConnectLocal and exposed through Session.Host. Under
// queue pressure events may be dropped as described on eventQueue; the next
// event for the affected session/channel carries the loss counts. OnClosed is
// called once after an unexpected connection loss, after queued events have
// been delivered. It is not called when the application calls Session.Close
// explicitly. The session releases its reference to the handler after OnClosed
// or after an explicit Close, so an app that owns both the session and the
// handler should call Close to break the reference cycle.
type EventHandler interface {
	// OnEvent delivers one server-initiated event.
	OnEvent(event *Event)
	// OnClosed reports an unexpected connection loss and the reason.
	OnClosed(reason string)
}
