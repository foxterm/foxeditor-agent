package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/server"
)

// benchmarkSession starts an in-process agent and returns an authenticated
// loopback session. The server runs inside the benchmark process, so results
// include both sides of the protocol and the loopback QUIC transport.
func benchmarkSession(b *testing.B) *Session {
	b.Helper()
	cfg := clientTestConfig()
	cfg.Port = freeUDPPort(b)
	cfg.LAN.Enabled = false
	service, err := server.New(cfg, server.Options{Version: "benchmark", LSPRoot: b.TempDir(), TLSDir: b.TempDir()})
	if err != nil {
		b.Fatalf("server.New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := service.Start(ctx); err != nil {
		cancel()
		b.Fatalf("server.Start: %v", err)
	}
	b.Cleanup(func() {
		cancel()
		service.Stop()
	})

	client := NewClient(clientTestToken)
	session, err := client.ConnectLocal(cfg.Port, nil)
	if err != nil {
		b.Fatalf("ConnectEndpoint: %v", err)
	}
	b.Cleanup(func() {
		_ = session.Close()
	})
	return session
}

// BenchmarkPingLoopback measures the complete small-request round trip.
func BenchmarkPingLoopback(b *testing.B) {
	session := benchmarkSession(b)
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		if _, err := session.Ping(); err != nil {
			b.Fatalf("Ping: %v", err)
		}
	}
}

// BenchmarkReadFile1MiB measures a 1 MiB text payload from the server through
// Typed msgp payload decoding and client-side decoding.
func BenchmarkReadFile1MiB(b *testing.B) {
	const size = 1 << 20
	session := benchmarkSession(b)
	workspace := b.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "bench.bin"), bytes.Repeat([]byte("a"), size), 0o644); err != nil {
		b.Fatalf("write fixture: %v", err)
	}
	b.SetBytes(size)
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		result, err := session.ReadFile(workspace, "bench.bin", "base64")
		if err != nil {
			b.Fatalf("ReadFile: %v", err)
		}
		if len(result.Content) != size {
			b.Fatalf("unexpected content length: %d", len(result.Content))
		}
	}
}

// BenchmarkWriteFile1MiB measures client-side Base64 encoding and request
// encoding for a 1 MiB payload, plus the server write path.
func BenchmarkWriteFile1MiB(b *testing.B) {
	const size = 1 << 20
	session := benchmarkSession(b)
	workspace := b.TempDir()
	content := bytes.Repeat([]byte("a"), size)
	b.SetBytes(size)
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		if _, err := session.WriteFile(workspace, "bench.bin", content); err != nil {
			b.Fatalf("WriteFile: %v", err)
		}
	}
}

// BenchmarkBuildEventLargeTerminalOutput isolates event decoding for a 4 KiB
// terminal output chunk.
func BenchmarkBuildEventLargeTerminalOutput(b *testing.B) {
	raw := bytes.Repeat([]byte("abcdefgh"), 512)
	payload, err := json.Marshal(map[string]any{
		"ok":       true,
		"data":     base64.StdEncoding.EncodeToString(raw),
		"encoding": "base64",
	})
	if err != nil {
		b.Fatal(err)
	}
	envelope := wireEnvelope{
		Channel:   protocol.ChannelTerminal,
		Action:    protocol.ActionOutput,
		SessionID: "term-1",
		Payload:   json.RawMessage(payload),
	}
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		event := buildEvent(envelope)
		if len(event.Data) != len(raw) {
			b.Fatalf("unexpected decoded size: %d", len(event.Data))
		}
	}
}

// BenchmarkEventQueuePushPop measures queue overhead when the dispatcher keeps
// up with a stream of small events.
func BenchmarkEventQueuePushPop(b *testing.B) {
	queue := newEventQueue()
	event := &Event{Channel: protocol.ChannelTerminal, Action: protocol.ActionOutput, SessionID: "term-1"}
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		queue.push(dispatchItem{event: event})
		if _, ok := queue.pop(); !ok {
			b.Fatal("queue stopped unexpectedly")
		}
	}
}

// BenchmarkTypedRequestEncoding isolates encoding a typed payload into the
// msgp binary envelope.
func BenchmarkTypedRequestEncoding(b *testing.B) {
	payload, err := json.Marshal(struct {
		Path     string `json:"path"`
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}{Path: "bench.txt", Content: strings.Repeat("abcdefgh", 128), Encoding: "utf8"})
	if err != nil {
		b.Fatal(err)
	}
	message := protocol.Message{
		Type:    protocol.MessageTypeRequest,
		ID:      "benchmark-request",
		Channel: protocol.ChannelFS,
		Action:  "write",
		Payload: payload,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		if _, err := message.MarshalMsg(nil); err != nil {
			b.Fatal(err)
		}
	}
}
