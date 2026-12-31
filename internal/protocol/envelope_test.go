package protocol

import (
	"encoding/json"
	"regexp"
	"testing"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// TestNewID verifies UUID v4 format, uniqueness, and randomness.
func TestNewID(t *testing.T) {
	seen := make(map[string]struct{}, 200)
	for i := 0; i < 200; i++ {
		id := NewID()
		if !uuidPattern.MatchString(id) {
			t.Fatalf("ID is not a UUID v4: %q", id)
		}
		if _, exists := seen[id]; exists {
			t.Fatalf("duplicate ID: %s", id)
		}
		seen[id] = struct{}{}
	}
}

// TestNewEnvelope verifies the empty payload {}, field serialization, and error payload format.
func TestNewEnvelope(t *testing.T) {
	env, err := NewEnvelope(ChannelLSP, ActionMessage, "session-1", nil)
	if err != nil {
		t.Fatalf("NewEnvelope: %v", err)
	}
	if string(env.Payload) != "{}" {
		t.Fatalf("empty payload should be {}, got %s", env.Payload)
	}
	if env.Channel != ChannelLSP || env.Action != ActionMessage || env.SessionID != "session-1" {
		t.Fatalf("invalid envelope fields: %+v", env)
	}
	env.ID = "req-1"
	env.Language = "go"
	env.WorkspaceRoot = "/tmp/workspace"
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatalf("Unmarshal object: %v", err)
	}
	for _, field := range []string{"id", "channel", "action", "sessionId", "language", "workspaceRoot", "payload"} {
		if _, ok := object[field]; !ok {
			t.Fatalf("serialized output is missing field %q: %s", field, raw)
		}
	}

	env, err = NewEnvelope(ChannelTask, "run", "", map[string]any{"command": "echo hi"})
	if err != nil {
		t.Fatalf("NewEnvelope with payload: %v", err)
	}
	var payload struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(env.Payload, &payload); err != nil || payload.Command != "echo hi" {
		t.Fatalf("payload serialization error: %s err=%v", env.Payload, err)
	}
}

// TestNewRawEnvelopeCopiesPayload verifies that constructing a raw envelope copies the bytes.
func TestNewRawEnvelopeCopiesPayload(t *testing.T) {
	source := json.RawMessage(`{"jsonrpc":"2.0","id":1}`)
	env := NewRawEnvelope(ChannelLSP, ActionMessage, "", source)
	source[0] = 'X'
	if env.Payload[0] != '{' {
		t.Fatalf("NewRawEnvelope should copy the payload, got %s", env.Payload)
	}
	empty := NewRawEnvelope(ChannelLSP, ActionMessage, "", nil)
	if string(empty.Payload) != "{}" {
		t.Fatalf("empty raw payload should be {}, got %s", empty.Payload)
	}
}

// TestErrorPayload verifies the error payload structure.
func TestErrorPayload(t *testing.T) {
	raw, err := json.Marshal(NewErrorPayload("invalid_request", "bad"))
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var decoded ErrorPayload
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if decoded.OK || decoded.Error.Code != "invalid_request" || decoded.Error.Message != "bad" {
		t.Fatalf("unexpected error payload: %+v", decoded)
	}
}
