package agent

import (
	"errors"
	"testing"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

// TestDecodeTypedResponseMsgp verifies typed msgp response decoding and
// protocol error conversion.
func TestDecodeTypedResponseMsgp(t *testing.T) {
	payload, err := (&protocol.HostInfo{
		OK:           true,
		Hostname:     "stub-host",
		AgentVersion: "stub",
	}).MarshalMsg(nil)
	if err != nil {
		t.Fatalf("encode response payload: %v", err)
	}
	envelope := wireEnvelope{
		PayloadFormat: protocol.PayloadFormatMsgp,
		OK:            true,
		Payload:       payload,
	}
	var result protocol.HostInfo
	if err := decodeTypedResponse(envelope, &result); err != nil {
		t.Fatalf("decodeTypedResponse: %v", err)
	}
	if result.Hostname != "stub-host" || result.AgentVersion != "stub" {
		t.Fatalf("unexpected decoded result: %+v", result)
	}

	errorEnvelope := wireEnvelope{
		PayloadFormat: protocol.PayloadFormatMsgp,
		OK:            false,
		ErrorCode:     protocol.CodeNotFound,
		ErrorMessage:  "missing",
	}
	err = decodeTypedResponse(errorEnvelope, &result)
	var protocolErr *ProtocolError
	if !errors.As(err, &protocolErr) || protocolErr.Code != protocol.CodeNotFound || protocolErr.Message != "missing" {
		t.Fatalf("expected typed protocol error, got %v", err)
	}

	if err := decodeTypedResponse(wireEnvelope{OK: true, PayloadFormat: protocol.PayloadFormatMsgp}, nil); err != nil {
		t.Fatalf("status-only success should decode: %v", err)
	}
	if err := decodeTypedResponse(wireEnvelope{OK: true, PayloadFormat: protocol.PayloadFormatMsgp}, &result); err == nil {
		t.Fatal("empty response should fail")
	}
	if err := decodeTypedResponse(wireEnvelope{OK: true, PayloadFormat: protocol.PayloadFormatJSON, Payload: []byte(`{"ok":true}`)}, &result); err == nil {
		t.Fatal("non-msgp response should fail")
	}
}
