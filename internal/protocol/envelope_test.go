package protocol

import (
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

// TestNewRawEnvelopeCopiesPayload verifies that constructing an envelope copies
// the payload bytes and preserves envelope fields.
func TestNewRawEnvelopeCopiesPayload(t *testing.T) {
	source := []byte(`{"jsonrpc":"2.0","id":1}`)
	env := NewRawEnvelope(ChannelLSP, ActionMessage, "session-1", source)
	source[0] = 'X'
	if string(env.Payload) != `{"jsonrpc":"2.0","id":1}` {
		t.Fatalf("NewRawEnvelope should copy the payload, got %s", env.Payload)
	}
	if env.Channel != ChannelLSP || env.Action != ActionMessage || env.SessionID != "session-1" {
		t.Fatalf("invalid envelope fields: %+v", env)
	}
	empty := NewRawEnvelope(ChannelLSP, ActionMessage, "", nil)
	if len(empty.Payload) != 0 {
		t.Fatalf("empty raw payload should stay empty, got %q", empty.Payload)
	}
}
