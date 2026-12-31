package agent

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/foxterm/foxeditor-agent/internal/config"
	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/server"
)

// describeServers formats a discovery result for test failure messages.
func describeServers(list *ServerList) string {
	parts := make([]string, 0, list.Count())
	for index := 0; index < list.Count(); index++ {
		server := list.At(index)
		parts = append(parts, fmt.Sprintf("%s:%d/%s", server.Address, server.Port, server.Fingerprint))
	}
	return strings.Join(parts, ", ")
}

// tamperFingerprint returns a valid-length fingerprint with a different first
// digit.
func tamperFingerprint(value string) string {
	if value == "" {
		return value
	}
	replacement := "0"
	if value[0] == '0' {
		replacement = "1"
	}
	return replacement + value[1:]
}

// colonFingerprint formats a hex fingerprint with colon separators.
func colonFingerprint(value string) string {
	parts := make([]string, 0, len(value)/2)
	for index := 0; index+2 <= len(value); index += 2 {
		parts = append(parts, value[index:index+2])
	}
	return strings.Join(parts, ":")
}

// TestLANDiscoveryTLSAndPinning runs a real local+LAN server, discovers it over
// UDP, connects through the discovered wss endpoint and verifies certificate
// pinning failures.
func TestLANDiscoveryTLSAndPinning(t *testing.T) {
	localPort := freeTCPPort(t)
	lanPort := freeTCPPort(t)
	for lanPort == localPort {
		lanPort = freeTCPPort(t)
	}
	discoveryPort := freeUDPPort(t)

	cfg := clientTestConfig()
	cfg.Port = localPort
	cfg.LAN = config.LANConfig{
		Enabled:          true,
		Host:             "127.0.0.1",
		Port:             lanPort,
		DiscoveryEnabled: true,
		DiscoveryPort:    discoveryPort,
	}
	service, err := server.New(cfg, server.Options{
		Version: "test",
		LSPRoot: t.TempDir(),
		TLSDir:  t.TempDir(),
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runResult := make(chan error, 1)
	go func() {
		runResult <- service.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-runResult:
			if err != nil {
				t.Errorf("server.Run returned an error: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("server.Run did not stop after cancellation")
		}
	})
	waitForTCP(t, fmt.Sprintf("127.0.0.1:%d", localPort), 5*time.Second)

	client := NewClient(clientTestToken)
	servers, err := client.DiscoverServers(discoveryPort, 3000)
	if err != nil {
		t.Fatalf("DiscoverServers: %v", err)
	}
	var discovered *Server
	for index := 0; index < servers.Count(); index++ {
		candidate := servers.At(index)
		if candidate.Address == "127.0.0.1" && candidate.Port == lanPort {
			discovered = candidate
			break
		}
	}
	if discovered == nil {
		t.Fatalf("the LAN agent was not discovered; got %s", describeServers(servers))
	}
	if len(discovered.Fingerprint) != 64 {
		t.Fatalf("unexpected fingerprint length: %q", discovered.Fingerprint)
	}
	if _, err := hex.DecodeString(discovered.Fingerprint); err != nil {
		t.Fatalf("fingerprint is not hex: %q (%v)", discovered.Fingerprint, err)
	}
	if discovered.Hostname == "" || discovered.Version != "test" {
		t.Fatalf("incomplete discovered metadata: %+v", discovered)
	}

	wrongTokenServers, err := NewClient("fxe_wrong").DiscoverServers(discoveryPort, 300)
	if err != nil {
		t.Fatalf("DiscoverServers with a wrong token: %v", err)
	}
	if wrongTokenServers.Count() != 0 {
		t.Fatalf("a wrong token must not discover agents: %s", describeServers(wrongTokenServers))
	}

	handler := newClientTestHandler()
	session, err := client.Connect(discovered, handler)
	if err != nil {
		t.Fatalf("Connect through discovery: %v", err)
	}
	t.Cleanup(func() {
		_ = session.Close()
	})
	endpoint := session.Server()
	if endpoint == nil || endpoint.Address != "127.0.0.1" || endpoint.Port != lanPort {
		t.Fatalf("unexpected session endpoint: %+v", endpoint)
	}
	if endpoint.Fingerprint != discovered.Fingerprint || strings.Contains(endpoint.Fingerprint, ":") {
		t.Fatalf("session fingerprint was not normalized: %q", endpoint.Fingerprint)
	}
	host := session.Host()
	if host == nil || host.AgentVersion != "test" {
		t.Fatalf("unexpected host info over TLS: %+v", host)
	}
	if _, err := session.Ping(); err != nil {
		t.Fatalf("Ping over the pinned TLS connection: %v", err)
	}

	second, err := client.ConnectEndpoint("127.0.0.1", lanPort, colonFingerprint(discovered.Fingerprint), nil)
	if err != nil {
		t.Fatalf("ConnectEndpoint with a colon-separated fingerprint: %v", err)
	}
	if second.Server().Fingerprint != discovered.Fingerprint {
		t.Fatalf("session fingerprint was not normalized: %q", second.Server().Fingerprint)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("closing the second TLS session: %v", err)
	}

	wrongPin := *discovered
	wrongPin.Fingerprint = tamperFingerprint(wrongPin.Fingerprint)
	if _, err := client.Connect(&wrongPin, nil); err == nil || !strings.Contains(strings.ToLower(err.Error()), "fingerprint") {
		t.Fatalf("a mismatched certificate fingerprint must fail the handshake, got %v", err)
	}

	_, err = NewClient("fxe_wrong").ConnectEndpoint("127.0.0.1", lanPort, discovered.Fingerprint, nil)
	requireProtocolError(t, err, protocol.CodeUnauthorized)

	if err := session.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	handler.expectNoClose(t, 150*time.Millisecond)
}
