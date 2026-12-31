package agent

import (
	"encoding/json"
	"errors"
	"testing"
)

// TestDecodeTypedResponseFastPath verifies the compact leading-status path.
func TestDecodeTypedResponseFastPath(t *testing.T) {
	var result struct {
		Path string `json:"path"`
		Size int    `json:"size"`
	}
	envelope := wireEnvelope{Payload: json.RawMessage(`{"ok":true,"path":"/tmp/a","size":7}`)}
	if err := decodeTypedResponse(envelope, &result); err != nil {
		t.Fatalf("decodeTypedResponse: %v", err)
	}
	if result.Path != "/tmp/a" || result.Size != 7 {
		t.Fatalf("unexpected decoded result: %+v", result)
	}
}

// TestDecodeTypedResponseFallback verifies status parsing when the ok field is
// not the first field or the response is an error.
func TestDecodeTypedResponseFallback(t *testing.T) {
	var result struct {
		Path string `json:"path"`
		Size int    `json:"size"`
	}
	envelope := wireEnvelope{Payload: json.RawMessage(`{"path":"/tmp/a","size":7,"ok":true}`)}
	if err := decodeTypedResponse(envelope, &result); err != nil {
		t.Fatalf("decodeTypedResponse: %v", err)
	}
	if result.Path != "/tmp/a" || result.Size != 7 {
		t.Fatalf("unexpected decoded result: %+v", result)
	}

	errorEnvelope := wireEnvelope{
		Payload: json.RawMessage(`{"ok":false,"error":{"code":"not_found","message":"missing"}}`),
	}
	err := decodeTypedResponse(errorEnvelope, &struct{}{})
	var protocolErr *ProtocolError
	if !errors.As(err, &protocolErr) || protocolErr.Code != "not_found" {
		t.Fatalf("expected not_found protocol error, got %v", err)
	}

	if err := decodeTypedResponse(wireEnvelope{Payload: json.RawMessage(`{"ok":true}`)}, nil); err != nil {
		t.Fatalf("status-only success should decode: %v", err)
	}
	if err := decodeTypedResponse(wireEnvelope{}, &result); err == nil {
		t.Fatal("empty response should fail")
	}
}
