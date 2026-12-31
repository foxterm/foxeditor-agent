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

// Response is the raw result of Session.Request.
//
// OK, ErrorCode and ErrorMessage describe the protocol-level result. A response
// with OK=false is not treated as a transport error by Request; the caller can
// inspect the stable code. Typed Session methods convert that condition into a
// ProtocolError.
type Response struct {
	// RequestID is the id echoed by the agent.
	RequestID string
	// Channel is the channel echoed by the agent.
	Channel string
	// Action is the action echoed by the agent.
	Action string
	// SessionID is the session id echoed by the agent, when present.
	SessionID string
	// OK is true when the agent accepted the request.
	OK bool
	// ErrorCode is the stable error code when OK is false.
	ErrorCode string
	// ErrorMessage is the human-readable error detail when OK is false.
	ErrorMessage string
	// PayloadJSON is the exact JSON payload returned by the agent.
	PayloadJSON string
}

// RequestOptions describes an arbitrary request envelope.
//
// Channel and Action are required. PayloadJSON must be valid JSON and defaults
// to {} when empty. SessionID, Language and WorkspaceRoot are optional
// top-level fields documented by the agent's WebSocket protocol.
type RequestOptions struct {
	// Channel is one of system, fs, lsp, installer, terminal or task.
	Channel string
	// Action is the channel-specific action name.
	Action string
	// SessionID is the optional session id for session-scoped operations.
	SessionID string
	// Language is the optional language identifier for LSP and installer actions.
	Language string
	// WorkspaceRoot is the optional workspace root for filesystem, LSP, terminal
	// and task actions.
	WorkspaceRoot string
	// PayloadJSON is the channel-specific JSON payload. Empty means {}.
	PayloadJSON string

	// payload is the typed payload used by the generated Session methods. It
	// takes precedence over PayloadJSON. The field is intentionally unexported
	// so the public Go and gomobile API stays unchanged.
	payload any
}

// HostInfo describes the agent host that answered a WebSocket connection.
//
// The same fields are returned in the initial system/ready event, in
// system/info responses and in system/auth responses.
type HostInfo struct {
	// Authenticated is true when the agent confirmed the token handshake.
	Authenticated bool
	// AgentVersion is the running agent version.
	AgentVersion string
	// ProtocolVersion is the WebSocket protocol version, currently "1.0".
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
	// FS indicates the filesystem channel.
	FS bool
	// LSP indicates the language server channel.
	LSP bool
	// Installer indicates the language server installer channel.
	Installer bool
	// Terminal indicates the interactive terminal channel.
	Terminal bool
	// Task indicates the streaming command channel.
	Task bool
}

// PingResult is returned by Session.Ping.
type PingResult struct {
	// Time is the agent's current UTC time in RFC 3339 format.
	Time string
}

// Server describes a discovered or manually configured agent endpoint.
//
// Address, Port and Fingerprint are sufficient for Client.Connect. Hostname and
// Version are informational and are filled for discovered servers. An empty
// Fingerprint selects plain ws:// and is only allowed for loopback addresses.
type Server struct {
	// Address is the host name or IP address of the agent.
	Address string
	// Port is the WebSocket port. For LAN agents this is the TLS port (58921 by
	// default); for a local agent it is the loopback port (58920 by default).
	Port int
	// Hostname is the agent host name, available from discovery.
	Hostname string
	// Version is the agent version, available from discovery.
	Version string
	// Fingerprint is the lowercase SHA-256 TLS certificate fingerprint. It may
	// be passed with or without colon separators; the client normalizes it.
	Fingerprint string
}

// ServerList is a gomobile-friendly list of discovered servers.
type ServerList struct {
	items []Server
}

// Count returns the number of discovered servers.
func (l *ServerList) Count() int {
	if l == nil {
		return 0
	}
	return len(l.items)
}

// At returns a copy of the server at index, or nil when index is out of range.
func (l *ServerList) At(index int) *Server {
	if l == nil || index < 0 || index >= len(l.items) {
		return nil
	}
	item := l.items[index]
	return &item
}

// FSChange describes one coalesced filesystem change inside an fs/changed event.
type FSChange struct {
	// Path is the absolute path of the changed entry.
	Path string
	// RelativePath is the path relative to the watched directory.
	RelativePath string
	// Op contains one or more of create, write, remove, rename and chmod joined
	// by "|".
	Op string
}

// Event is a server-initiated message delivered to an EventHandler.
//
// Envelope fields are populated for every event. The typed fields below are
// populated for the known agent events. PayloadJSON always contains the exact
// payload, so callers can decode fields that are not exposed by this struct.
//
// LSP message events (channel lsp, action message) carry an arbitrary JSON-RPC
// message in PayloadJSON. Their payload is intentionally not interpreted, so
// OK, ErrorCode and the other typed fields are not meaningful for those events.
type Event struct {
	// Channel is one of system, fs, lsp, installer, terminal or task.
	Channel string
	// Action is the event action name.
	Action string
	// SessionID correlates LSP, terminal, task, watch and install events.
	SessionID string
	// Language is the language identifier for LSP and installer events.
	Language string
	// WorkspaceRoot is the workspace root supplied by the agent when present.
	WorkspaceRoot string
	// PayloadJSON is the exact JSON payload of the event.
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
	// Data contains decoded output bytes for terminal and task output events.
	// The wire payload is Base64; the client decodes it before delivery.
	Data []byte
	// Text contains the decoded text for known text events such as lsp/stderr.
	Text string
	// Stream is stdout or stderr for task output events.
	Stream string
	// ExitCode is the process exit code for lsp, terminal and task exit events.
	ExitCode int
	// Signal is the terminating signal name when available.
	Signal string
	// WatchID is the watch identifier for fs changed/error events.
	WatchID string
	// Path is the watched root for fs changed events.
	Path string
	// Time is the RFC 3339 batch time for fs changed events.
	Time string
	// Percent is the installation progress percentage for installer progress events.
	Percent int
	// Status is the human-readable installer progress status.
	Status string
	// Done reports whether an installer progress event is the final event.
	Done bool

	changes []FSChange
}

// ChangeCount returns the number of filesystem changes in an fs/changed event.
func (e *Event) ChangeCount() int {
	if e == nil {
		return 0
	}
	return len(e.changes)
}

// ChangeAt returns a copy of the change at index, or nil when out of range.
func (e *Event) ChangeAt(index int) *FSChange {
	if e == nil || index < 0 || index >= len(e.changes) {
		return nil
	}
	item := e.changes[index]
	return &item
}

// EventHandler receives asynchronous events from a Session.
//
// Callbacks are invoked sequentially on a background goroutine. Swift and
// Objective-C callers should dispatch UI work to the main thread. A callback
// may call Session methods, including Close, but should return quickly; a slow
// callback delays subsequent events while requests are still processed.
//
// OnEvent receives every server-initiated event after the initial system/ready
// event, which is consumed by Connect and exposed through Session.Host. OnClosed
// is called once after an unexpected connection loss, after queued events have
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
