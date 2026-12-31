package agent

import (
	"time"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

// buildEvent converts an event envelope into the public Event type.
//
// Typed events are msgp-encoded and populate the typed fields. LSP message
// events carry arbitrary JSON-RPC payloads that are intentionally not
// interpreted; for those, PayloadJSON is the only populated payload field.
func buildEvent(env wireEnvelope) *Event {
	event := &Event{
		Channel:       env.Channel,
		Action:        env.Action,
		SessionID:     env.SessionID,
		Language:      env.Language,
		WorkspaceRoot: env.WorkspaceRoot,
		Seq:           int64(env.Seq),
		PayloadJSON:   string(env.Payload),
	}
	if env.PayloadFormat == protocol.PayloadFormatMsgp {
		event.PayloadJSON = ""
		buildTypedEventPayload(env, event)
	}
	return event
}

func buildTypedEventPayload(env wireEnvelope, event *Event) {
	switch env.Channel {
	case protocol.ChannelFS:
		switch env.Action {
		case protocol.ActionChanged:
			var payload protocol.FSChangedEvent
			if _, err := payload.UnmarshalMsg(env.Payload); err != nil {
				return
			}
			event.OK = payload.OK
			event.Path = payload.Path
			event.Time = payload.Time.UTC().Format(time.RFC3339Nano)
			if payload.WatchID != "" {
				event.WatchID = payload.WatchID
			} else {
				event.WatchID = env.SessionID
			}
			if payload.WorkspaceRoot != "" {
				event.WorkspaceRoot = payload.WorkspaceRoot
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
		case protocol.ActionError:
			var payload protocol.FSErrorEvent
			if _, err := payload.UnmarshalMsg(env.Payload); err != nil {
				return
			}
			event.OK = payload.OK
			event.ErrorCode = payload.Code
			event.ErrorMessage = payload.Message
		}
	case protocol.ChannelInstaller:
		if env.Action == protocol.ActionProgress {
			var payload protocol.InstallerProgressEvent
			if _, err := payload.UnmarshalMsg(env.Payload); err != nil {
				return
			}
			event.OK = payload.OK
			event.Language = payload.Language
			event.Percent = payload.Percent
			event.Status = payload.Status
			event.Done = payload.Done
			event.ErrorMessage = payload.Error
		}
	case protocol.ChannelLSP:
		switch env.Action {
		case protocol.ActionError:
			var payload protocol.ErrorResponse
			if _, err := payload.UnmarshalMsg(env.Payload); err != nil {
				return
			}
			event.OK = payload.OK
			event.ErrorCode = payload.Code
			event.ErrorMessage = payload.Message
		case protocol.ActionStderr:
			var payload protocol.LSPStderrEvent
			if _, err := payload.UnmarshalMsg(env.Payload); err != nil {
				return
			}
			event.OK = payload.OK
			event.Text = payload.Text
		case protocol.ActionExit:
			var payload protocol.LSPExitEvent
			if _, err := payload.UnmarshalMsg(env.Payload); err != nil {
				return
			}
			event.OK = payload.OK
			event.ExitCode = payload.ExitCode
			event.Signal = payload.Signal
		}
	case protocol.ChannelTerminal:
		switch env.Action {
		case protocol.ActionOutput:
			var payload protocol.TerminalOutputEvent
			if _, err := payload.UnmarshalMsg(env.Payload); err != nil {
				return
			}
			event.OK = payload.OK
			if len(payload.Data) > 0 {
				event.Data = append([]byte(nil), payload.Data...)
			}
		case protocol.ActionExit:
			var payload protocol.TerminalExitEvent
			if _, err := payload.UnmarshalMsg(env.Payload); err != nil {
				return
			}
			event.OK = payload.OK
			event.ExitCode = payload.ExitCode
			event.Signal = payload.Signal
		}
	case protocol.ChannelTask:
		switch env.Action {
		case protocol.ActionOutput:
			var payload protocol.TaskOutputEvent
			if _, err := payload.UnmarshalMsg(env.Payload); err != nil {
				return
			}
			event.OK = payload.OK
			event.Stream = payload.Stream
			if len(payload.Data) > 0 {
				event.Data = append([]byte(nil), payload.Data...)
			}
		case protocol.ActionExit:
			var payload protocol.TaskExitEvent
			if _, err := payload.UnmarshalMsg(env.Payload); err != nil {
				return
			}
			event.OK = payload.OK
			event.ExitCode = payload.ExitCode
			event.Signal = payload.Signal
		}
	}
}
