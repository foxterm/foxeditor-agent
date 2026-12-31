package protocol

import (
	"time"
)

//go:generate go run github.com/tinylib/msgp@v1.6.5 -file message.go

// ALPN is the QUIC application protocol identifier. A major incompatible
// protocol change uses a new value, so old peers fail in the QUIC handshake.
const ALPN = "foxeditor"

// ProtocolVersionNumber is the numeric application protocol version used in
// the QUIC token handshake. ProtocolVersion in envelope.go remains the public
// display string for the existing channel protocol.
const ProtocolVersionNumber uint16 = 1

// Message types carried in the length-prefixed msgp frame on a QUIC stream.
const (
	// PayloadFormatJSON means Message.Payload is raw JSON, used by LSP
	// JSON-RPC messages.
	PayloadFormatJSON uint8 = 0
	// PayloadFormatMsgp means Message.Payload is a msgp-encoded typed payload.
	PayloadFormatMsgp uint8 = 1
)

const (
	MessageTypeRequest uint8 = 1 + iota
	MessageTypeResponse
	MessageTypeEvent
	MessageTypePing
	MessageTypePong
	MessageTypeGoAway
	MessageTypeAuthHello
	MessageTypeAuthChallenge
	MessageTypeAuthFinish
	MessageTypeAuthOK
	MessageTypeData
	MessageTypeTunnelEnd
)

// Message is the binary envelope exchanged on a QUIC stream. Payload carries a
// typed msgp channel payload, except for raw LSP JSON-RPC messages.
type Message struct {
	Type          uint8
	Flags         uint8
	PayloadFormat uint8
	ID            string
	Channel       string
	Action        string
	SessionID     string
	Language      string
	WorkspaceRoot string
	OK            bool
	ErrorCode     string
	ErrorMessage  string
	Seq           uint64
	Payload       []byte
}

// Envelope converts the binary message to the channel handler envelope.
func (m Message) Envelope() Envelope {
	payload := m.Payload
	return Envelope{
		ID:            m.ID,
		Channel:       m.Channel,
		Action:        m.Action,
		SessionID:     m.SessionID,
		Language:      m.Language,
		WorkspaceRoot: m.WorkspaceRoot,
		PayloadFormat: m.PayloadFormat,
		Seq:           m.Seq,
		Payload:       payload,
	}
}

// RequestMessage builds a request message from an envelope.
func RequestMessage(env Envelope) Message {
	return messageFromEnvelope(MessageTypeRequest, env)
}

// ResponseMessage builds a response message from an envelope.
func ResponseMessage(env Envelope) Message {
	return messageFromEnvelope(MessageTypeResponse, env)
}

// EventMessage builds a server-initiated event message from an envelope.
func EventMessage(env Envelope) Message {
	return messageFromEnvelope(MessageTypeEvent, env)
}

func messageFromEnvelope(messageType uint8, env Envelope) Message {
	payload := []byte(env.Payload)
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	return Message{
		Type:          messageType,
		PayloadFormat: env.PayloadFormat,
		Seq:           env.Seq,
		ID:            env.ID,
		Channel:       env.Channel,
		Action:        env.Action,
		SessionID:     env.SessionID,
		Language:      env.Language,
		WorkspaceRoot: env.WorkspaceRoot,
		Payload:       payload,
	}
}

// AuthHello is the first client message on the control stream.
type AuthHello struct {
	Version      uint16
	ClientNonce  [32]byte
	TokenID      [8]byte
	Capabilities uint64
}

// AuthChallenge is the server response to AuthHello. ServerProof covers the
// exact AuthHello payload and the challenge fields.
type AuthChallenge struct {
	Version      uint16
	ServerNonce  [32]byte
	ServerID     [16]byte
	Capabilities uint64
	ServerProof  [32]byte
}

// AuthFinish proves that the client knows the access token.
type AuthFinish struct {
	ClientProof [32]byte
}

// AuthOK completes the authentication handshake.
type AuthOK struct {
	Version      uint16
	Capabilities uint64
}

// ForwardRequest is the typed payload for forward/open and forward/close.
type ForwardRequest struct {
	Host     string
	Port     int
	TunnelID string
}

// ForwardInfo describes one open forward tunnel.
type ForwardInfo struct {
	TunnelID string
	Host     string
	Port     int
}

// ForwardOpenResult is the typed response for forward/open.
type ForwardOpenResult struct {
	OK       bool
	TunnelID string
}

// ForwardConnectResult acknowledges the first message on a forward tunnel
// stream before the stream switches to raw data frames.
type ForwardConnectResult struct {
	OK bool
}

// ForwardCloseResult is the typed response for forward/close.
type ForwardCloseResult struct {
	OK       bool
	TunnelID string
	Closed   bool
}

// ForwardListResult is the typed response for forward/list.
type ForwardListResult struct {
	OK      bool
	Tunnels []ForwardInfo
}

// TerminalRequest is the typed payload for terminal channel requests.
type TerminalRequest struct {
	SessionID     string
	WorkspaceRoot string
	Data          []byte
	Text          string
	HasText       bool
	Encoding      string
	Cols          int
	Rows          int
	Shell         string
	Args          []string
	HasArgs       bool
	Cwd           string
	Env           map[string]string
}

// TerminalCreateResult is the typed response for terminal create.
type TerminalCreateResult struct {
	OK        bool
	SessionID string
	Shell     string
	Cwd       string
	Cols      int
	Rows      int
	PID       int
}

// TerminalInputResult is the typed response for terminal input.
type TerminalInputResult struct {
	OK    bool
	Bytes int
}

// TerminalResizeResult is the typed response for terminal resize.
type TerminalResizeResult struct {
	OK   bool
	Cols int
	Rows int
}

// TerminalCloseResult is the typed response for terminal close.
type TerminalCloseResult struct {
	OK        bool
	SessionID string
	Closed    bool
}

// TerminalInfo is one terminal entry in a list result.
type TerminalInfo struct {
	SessionID string
	Shell     string
	Cwd       string
	Cols      int
	Rows      int
	PID       int
	StartedAt time.Time
}

// TerminalListResult is the typed response for terminal list.
type TerminalListResult struct {
	OK       bool
	Sessions []TerminalInfo
}

// TerminalOutputEvent is the typed terminal/output event payload.
type TerminalOutputEvent struct {
	OK       bool
	Data     []byte
	Encoding string
}

// TerminalExitEvent is the typed terminal/exit event payload.
type TerminalExitEvent struct {
	OK       bool
	ExitCode int
	Signal   string
}

// TaskRequest is the typed payload for task channel requests.
type TaskRequest struct {
	SessionID     string
	WorkspaceRoot string
	Command       string
	Args          []string
	HasArgs       bool
	Shell         string
	Cwd           string
	Env           map[string]string
}

// TaskStartResult is the typed response for task run/start/exec.
type TaskStartResult struct {
	OK        bool
	SessionID string
	PID       int
	Command   string
	Mode      string
	Cwd       string
}

// TaskCancelResult is the typed response for task cancel.
type TaskCancelResult struct {
	OK         bool
	SessionID  string
	Cancelling bool
}

// TaskInfo is one task entry in a list result.
type TaskInfo struct {
	SessionID string
	Command   string
	Mode      string
	Cwd       string
	PID       int
	StartedAt time.Time
}

// TaskListResult is the typed response for task list.
type TaskListResult struct {
	OK    bool
	Tasks []TaskInfo
}

// TaskOutputEvent is the typed task/output event payload.
type TaskOutputEvent struct {
	OK       bool
	Stream   string
	Data     []byte
	Encoding string
}

// TaskExitEvent is the typed task/exit event payload.
type TaskExitEvent struct {
	OK       bool
	ExitCode int
	Signal   string
}

// SystemRequest is the typed payload for system channel requests that carry
// no parameters.
type SystemRequest struct{}

// HostInfo is the typed host metadata returned by system/info and ready.
type HostInfo struct {
	OK              bool
	Authenticated   bool
	AgentVersion    string
	ProtocolVersion string
	Hostname        string
	OS              string
	Arch            string
	PID             int
	StartedAt       time.Time
	UptimeSeconds   int64
	Features        map[string]bool
}

// FeaturesResult is the typed response for system/features.
type FeaturesResult struct {
	OK       bool
	Features map[string]bool
}

// PingResult is the typed response for system/ping.
type PingResult struct {
	OK   bool
	Time time.Time
}

// FSRequest is the typed payload for filesystem channel requests.
type FSRequest struct {
	WorkspaceRoot  string
	Path           string
	Encoding       string
	Content        []byte
	From           string
	To             string
	Recursive      bool
	Overwrite      bool
	IncludeIgnored bool
	ID             string
	WatchID        string
	SessionID      string
}

// FSEntry is one direct child returned by fs list.
type FSEntry struct {
	Name         string
	Path         string
	RelativePath string
	IsDir        bool
	IsSymlink    bool
	Size         int64
	ModTime      time.Time
	Mode         string
}

// FSListResult is the typed response for fs list.
type FSListResult struct {
	OK            bool
	WorkspaceRoot string
	Path          string
	Entries       []FSEntry
}

// FSReadResult is the typed response for fs read. Content carries raw bytes.
type FSReadResult struct {
	OK            bool
	WorkspaceRoot string
	Path          string
	Encoding      string
	Content       []byte
	Size          int64
	ModTime       time.Time
	Mode          string
}

// FSWriteResult is the typed response for fs write.
type FSWriteResult struct {
	OK            bool
	WorkspaceRoot string
	Path          string
	Encoding      string
	Size          int64
	ModTime       time.Time
}

// FSPathResult is the typed response for fs mkdir and fs delete.
type FSPathResult struct {
	OK            bool
	WorkspaceRoot string
	Path          string
}

// FSRenameResult is the typed response for fs rename.
type FSRenameResult struct {
	OK            bool
	WorkspaceRoot string
	From          string
	To            string
}

// FSWatchResult is the typed response for fs watch.
type FSWatchResult struct {
	OK            bool
	WatchID       string
	WorkspaceRoot string
	Path          string
}

// FSUnwatchResult is the typed response for fs unwatch.
type FSUnwatchResult struct {
	OK        bool
	WatchID   string
	Unwatched bool
}

// FSChange is one file change merged within a debounce window.
type FSChange struct {
	Path         string
	RelativePath string
	Op           string
}

// FSChangedEvent is the typed payload of fs/changed.
type FSChangedEvent struct {
	OK            bool
	WatchID       string
	WorkspaceRoot string
	Path          string
	Changes       []FSChange
	Time          time.Time
}

// FSErrorEvent is the typed payload of fs/error.
type FSErrorEvent struct {
	OK      bool
	Code    string
	Message string
}

// LSPRequest is the typed payload for LSP channel control requests. LSP
// message requests carry the raw JSON-RPC message as the envelope payload
// instead, because LSP itself is a JSON protocol.
type LSPRequest struct {
	SessionID     string
	Language      string
	WorkspaceRoot string
}

// LSPStartResult is the typed response for lsp start.
type LSPStartResult struct {
	OK            bool
	SessionID     string
	Language      string
	WorkspaceRoot string
	Command       string
	Args          []string
	Source        string
	PID           int
}

// LSPSendResult is the typed response for lsp message.
type LSPSendResult struct {
	OK    bool
	Bytes int
}

// LSPStopResult is the typed response for lsp stop.
type LSPStopResult struct {
	OK        bool
	SessionID string
	Stopped   bool
}

// LSPSessionInfo is one running language server in lsp list.
type LSPSessionInfo struct {
	SessionID     string
	Language      string
	WorkspaceRoot string
	Command       string
	PID           int
	Source        string
	StartedAt     time.Time
}

// LSPListResult is the typed response for lsp list.
type LSPListResult struct {
	OK       bool
	Sessions []LSPSessionInfo
}

// LSPStderrEvent is the typed payload of lsp/stderr.
type LSPStderrEvent struct {
	OK   bool
	Text string
}

// LSPExitEvent is the typed payload of lsp/exit.
type LSPExitEvent struct {
	OK       bool
	ExitCode int
	Signal   string
}

// InstallerRequest is the typed payload for installer channel requests.
type InstallerRequest struct {
	Language  string
	SessionID string
}

// InstallerLanguage is one language in an installer list result.
type InstallerLanguage struct {
	Language     string
	Name         string
	Description  string
	Binary       string
	Method       string
	Installed    bool
	Available    bool
	Source       string
	Path         string
	DefaultArgs  []string
	Requirements []string
	Repo         string
}

// InstallerListResult is the typed response for installer list and status.
type InstallerListResult struct {
	OK        bool
	Languages []InstallerLanguage
}

// InstallerInstallResult is the typed response for installer install.
type InstallerInstallResult struct {
	OK       bool
	Language string
	Binary   string
	Path     string
	Binaries []string
}

// InstallerUninstallResult is the typed response for installer uninstall.
type InstallerUninstallResult struct {
	OK           bool
	Language     string
	Removed      bool
	RemovedPaths []string
}

// InstallerProgressEvent is the typed payload of installer/progress.
type InstallerProgressEvent struct {
	OK       bool
	Language string
	Percent  int
	Status   string
	Done     bool
	Error    string
}

// DoctorShell describes the login shell environment reported by doctor.
type DoctorShell struct {
	Shell     string
	ShellName string
	LoginPath string
	Error     string
}

// DoctorTool describes one development tool detected by doctor.
type DoctorTool struct {
	Name      string
	Available bool
	Path      string
	Version   string
	Error     string
}

// DoctorReport is the typed response for system/doctor.
type DoctorReport struct {
	OK              bool
	GeneratedAt     time.Time
	ProtocolVersion string
	AgentVersion    string
	OS              string
	Arch            string
	Hostname        string
	Shell           DoctorShell
	Tools           []DoctorTool
	LSPs            []InstallerLanguage
}

// ErrorResponse is the typed payload of failed request responses and error
// events. The same code and message are also carried in the message envelope.
type ErrorResponse struct {
	OK      bool
	Code    string
	Message string
}

// SessionResumeRequest asks to reattach a logical session after a transport
// reconnect and to replay events after LastSeq.
type SessionResumeRequest struct {
	SessionID string
	LastSeq   uint64
}

// SessionResumeResult reports the outcome of one session reattachment.
type SessionResumeResult struct {
	OK          bool
	SessionID   string
	Accepted    bool
	FirstSeq    uint64
	LastSeq     uint64
	Replayed    int
	Missed      uint64
	ErrorReason string
}
