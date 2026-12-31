package agent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

// wireFSChange is the JSON shape of one filesystem change in fs/changed.
type wireFSChange struct {
	Path         string `json:"path"`
	RelativePath string `json:"relativePath"`
	Op           string `json:"op"`
}

// wireEventPayload collects the typed fields used by agent events. The Error
// field stays raw because it is an object on error events and a plain string on
// installer failure progress events.
type wireEventPayload struct {
	OK            bool            `json:"ok"`
	Error         json.RawMessage `json:"error"`
	Data          string          `json:"data"`
	Encoding      string          `json:"encoding"`
	Stream        string          `json:"stream"`
	ExitCode      int             `json:"exitCode"`
	Signal        string          `json:"signal"`
	Text          string          `json:"text"`
	WatchID       string          `json:"watchId"`
	WorkspaceRoot string          `json:"workspaceRoot"`
	Path          string          `json:"path"`
	Changes       []wireFSChange  `json:"changes"`
	Time          string          `json:"time"`
	Language      string          `json:"language"`
	Percent       int             `json:"percent"`
	Status        string          `json:"status"`
	Done          bool            `json:"done"`
}

// buildEvent converts an event envelope into the public Event type.
//
// Raw LSP message events carry arbitrary JSON-RPC payloads that may contain
// fields with the same names as agent event fields but different types, so
// their payload is never interpreted beyond exposing PayloadJSON. Unknown or
// malformed payloads also fall back to PayloadJSON without failing the session.
func buildEvent(env wireEnvelope) *Event {
	event := &Event{
		Channel:       env.Channel,
		Action:        env.Action,
		SessionID:     env.SessionID,
		Language:      env.Language,
		WorkspaceRoot: env.WorkspaceRoot,
		PayloadJSON:   string(env.Payload),
	}
	if len(env.Payload) == 0 {
		return event
	}
	if env.Channel == protocol.ChannelLSP && env.Action == protocol.ActionMessage {
		return event
	}
	// Terminal and task output events carry Base64 data by protocol. Decoding
	// the data field directly into []byte lets encoding/json perform the Base64
	// conversion without first allocating an intermediate Base64 string. Any
	// unexpected payload shape falls back to the general decoder below.
	if env.Action == protocol.ActionOutput &&
		(env.Channel == protocol.ChannelTerminal || env.Channel == protocol.ChannelTask) {
		var output struct {
			OK     bool            `json:"ok"`
			Error  json.RawMessage `json:"error"`
			Data   []byte          `json:"data"`
			Stream string          `json:"stream"`
		}
		if err := json.Unmarshal(env.Payload, &output); err == nil {
			event.OK = output.OK
			event.Stream = output.Stream
			event.ErrorCode, event.ErrorMessage = parseEventError(output.Error)
			if len(output.Data) > 0 {
				event.Data = output.Data
			}
			return event
		}
	}

	var payload wireEventPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		return event
	}
	event.OK = payload.OK
	event.ErrorCode, event.ErrorMessage = parseEventError(payload.Error)
	event.Stream = payload.Stream
	event.ExitCode = payload.ExitCode
	event.Signal = payload.Signal
	event.Text = payload.Text
	event.Path = payload.Path
	event.Time = payload.Time
	event.Percent = payload.Percent
	event.Status = payload.Status
	event.Done = payload.Done
	if payload.WatchID != "" {
		event.WatchID = payload.WatchID
	} else if env.Channel == protocol.ChannelFS {
		event.WatchID = env.SessionID
	}
	if event.Language == "" {
		event.Language = payload.Language
	}
	if env.Channel == protocol.ChannelFS && payload.WorkspaceRoot != "" {
		event.WorkspaceRoot = payload.WorkspaceRoot
	}
	if payload.Data != "" {
		switch strings.ToLower(strings.TrimSpace(payload.Encoding)) {
		case "", "base64", "b64":
			if decoded, err := base64.StdEncoding.DecodeString(payload.Data); err == nil {
				event.Data = decoded
			}
		case "utf8", "utf-8", "text":
			event.Data = []byte(payload.Data)
		default:
			event.Data = []byte(payload.Data)
		}
	}
	if len(payload.Changes) > 0 {
		event.changes = make([]FSChange, len(payload.Changes))
		for i, change := range payload.Changes {
			event.changes[i] = FSChange{
				Path:         change.Path,
				RelativePath: change.RelativePath,
				Op:           change.Op,
			}
		}
	}
	return event
}

// parseEventError extracts the stable code and message from an error object,
// or the message alone from an installer error string.
func parseEventError(raw json.RawMessage) (code, message string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return "", ""
	}
	if trimmed[0] == '{' {
		var object wireErrorObject
		if err := json.Unmarshal(trimmed, &object); err == nil {
			return object.Code, object.Message
		}
		return "", ""
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		return "", text
	}
	return "", ""
}
