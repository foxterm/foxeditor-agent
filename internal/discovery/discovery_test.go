package discovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"testing"
	"time"
)

// TestQueryRoundTripAndMAC verifies query encoding, decoding and MAC checks.
func TestQueryRoundTripAndMAC(t *testing.T) {
	k := deriveKeys("fxe_discovery_test")
	nonce, err := randomNonce()
	if err != nil {
		t.Fatalf("randomNonce: %v", err)
	}
	packet := encodeQuery(k, nonce)
	if len(packet) != queryPacketSize {
		t.Fatalf("unexpected query size: %d", len(packet))
	}
	got, ok := decodeQuery(k, packet)
	if !ok || got != nonce {
		t.Fatalf("query did not round-trip: ok=%v", ok)
	}
	if _, ok := decodeQuery(deriveKeys("fxe_other"), packet); ok {
		t.Fatalf("a query signed with another token should be rejected")
	}
	tampered := append([]byte(nil), packet...)
	tampered[headerSize] ^= 0x01
	if _, ok := decodeQuery(k, tampered); ok {
		t.Fatalf("a tampered query should be rejected")
	}
	if _, ok := decodeQuery(k, packet[:len(packet)-1]); ok {
		t.Fatalf("a truncated query should be rejected")
	}
}

// TestResponseRoundTripAndMAC verifies response encoding, decoding and MAC checks.
func TestResponseRoundTripAndMAC(t *testing.T) {
	k := deriveKeys("fxe_discovery_test")
	fingerprint := sha256.Sum256([]byte("test certificate"))
	msg := responseMessage{
		Nonce:       [NonceSize]byte{1, 2, 3},
		TLSPort:     58921,
		Fingerprint: fingerprint,
		Version:     "0.1.0",
		Hostname:    "agent-host",
	}
	packet := encodeResponse(k, msg)
	if len(packet) > maxResponsePacketSize {
		t.Fatalf("response exceeds the maximum size: %d", len(packet))
	}
	got, ok := decodeResponse(k, packet)
	if !ok {
		t.Fatalf("response did not decode")
	}
	if got.Nonce != msg.Nonce || got.TLSPort != msg.TLSPort || got.Fingerprint != msg.Fingerprint || got.Version != msg.Version || got.Hostname != msg.Hostname {
		t.Fatalf("response fields changed: %+v", got)
	}
	if _, ok := decodeResponse(deriveKeys("fxe_other"), packet); ok {
		t.Fatalf("a response signed with another token should be rejected")
	}
	tampered := append([]byte(nil), packet...)
	tampered[len(tampered)-MACSize-1] ^= 0x01
	if _, ok := decodeResponse(k, tampered); ok {
		t.Fatalf("a tampered response should be rejected")
	}
	if _, ok := decodeResponse(k, packet[:len(packet)-MACSize]); ok {
		t.Fatalf("a response without its MAC should be rejected")
	}
}

// TestServerAndClientDiscovery verifies that an authenticated UDP query yields
// the TLS port and certificate fingerprint.
func TestServerAndClientDiscovery(t *testing.T) {
	const token = "fxe_discovery_test"
	fingerprint := sha256.Sum256([]byte("test certificate"))
	server, err := NewServer(ServerOptions{
		Token:       token,
		Version:     "test",
		Hostname:    "agent-host",
		TLSPort:     58921,
		Fingerprint: fingerprint,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	conn, err := Listen("127.0.0.1", 0)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	ctx, cancel := context.WithCancel(context.Background())
	serveResult := make(chan error, 1)
	go func() { serveResult <- server.Serve(ctx, conn) }()
	t.Cleanup(func() {
		cancel()
		_ = conn.Close()
		select {
		case err := <-serveResult:
			if err != nil {
				t.Errorf("Serve returned an error: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Errorf("Serve did not return after cancellation")
		}
	})

	targets := []*net.UDPAddr{{IP: net.ParseIP("127.0.0.1"), Port: port}}
	none, err := Discover(context.Background(), "fxe_wrong", port, 200*time.Millisecond, targets)
	if err != nil {
		t.Fatalf("Discover with wrong token: %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("a wrong token must not produce results: %+v", none)
	}

	results, err := Discover(context.Background(), token, port, 2*time.Second, targets)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected one result, got %d: %+v", len(results), results)
	}
	result := results[0]
	if result.Address != "127.0.0.1" || result.Port != 58921 {
		t.Fatalf("unexpected endpoint: %+v", result)
	}
	if result.Version != "test" || result.Hostname != "agent-host" {
		t.Fatalf("unexpected metadata: %+v", result)
	}
	if result.Fingerprint != hex.EncodeToString(fingerprint[:]) {
		t.Fatalf("unexpected fingerprint: %s", result.Fingerprint)
	}
	if result.URL() != "wss://127.0.0.1:58921/ws" {
		t.Fatalf("unexpected URL: %s", result.URL())
	}
}
