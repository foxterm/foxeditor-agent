package mdns

import (
	"context"
	"net"
	"os"
	"testing"
	"time"
)

func freeUDPPort(t *testing.T) int {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("allocate UDP port: %v", err)
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	_ = conn.Close()
	return port
}

func TestAdvertiseAndBrowse(t *testing.T) {
	port := freeUDPPort(t)
	options := Options{Port: port, IncludeLoopback: true, AnnounceInterval: time.Hour}
	service := Service{
		Instance: "FoxEditor-test",
		Host:     "foxeditor-test",
		Port:     18999,
		TXT:      TXTForKeyValue(map[string]string{"id": "0123456789abcdef", "proto": "1", "alpn": "foxeditor"}),
		IPs:      []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	advertiser, err := StartAdvertiser(ctx, service, options)
	if err != nil {
		t.Fatalf("start advertiser: %v", err)
	}
	defer advertiser.Close()
	time.Sleep(100 * time.Millisecond)

	endpoints, err := Browse(ctx, 2*time.Second, options)
	if err != nil {
		t.Fatalf("browse: %v", err)
	}
	if len(endpoints) != 1 {
		t.Fatalf("got %d endpoints, want 1: %+v", len(endpoints), endpoints)
	}
	endpoint := endpoints[0]
	if endpoint.Instance != service.Instance {
		t.Fatalf("instance = %q, want %q", endpoint.Instance, service.Instance)
	}
	if endpoint.Port != service.Port {
		t.Fatalf("port = %d, want %d", endpoint.Port, service.Port)
	}
	if endpoint.Host != "foxeditor-test.local" {
		t.Fatalf("host = %q", endpoint.Host)
	}
	if endpoint.TXTValue("id") != "0123456789abcdef" || endpoint.TXTValue("alpn") != "foxeditor" {
		t.Fatalf("unexpected TXT: %+v", endpoint.TXT)
	}
	if len(endpoint.IPs) != 1 || !endpoint.IPs[0].Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("IPs = %v", endpoint.IPs)
	}
}

func TestTXTForKeyValueIsStable(t *testing.T) {
	values := TXTForKeyValue(map[string]string{"v": "1", "id": "abc", "proto": "1"})
	want := []string{"id=abc", "proto=1", "v=1"}
	if len(values) != len(want) {
		t.Fatalf("got %v", values)
	}
	for i := range want {
		if values[i] != want[i] {
			t.Fatalf("values[%d] = %q, want %q (all: %v)", i, values[i], want[i], values)
		}
	}
}

// TestSharedStandardPort is opt-in because it uses the real mDNS port and may
// interact with the machine's mDNSResponder/Avahi. It verifies that the
// responder can share 5353 with the system daemon.
func TestSharedStandardPort(t *testing.T) {
	if os.Getenv("FOXEDITOR_TEST_MDNS_5353") != "1" {
		t.Skip("set FOXEDITOR_TEST_MDNS_5353=1 to test shared port 5353")
	}
	options := Options{Port: DefaultPort, IncludeLoopback: true, AnnounceInterval: time.Hour}
	service := Service{
		Instance: "FoxEditor-test5353",
		Host:     "foxeditor-test5353",
		Port:     19000,
		TXT:      TXTForKeyValue(map[string]string{"id": "test5353", "proto": "1"}),
		IPs:      []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	advertiser, err := StartAdvertiser(ctx, service, options)
	if err != nil {
		t.Fatalf("advertise on shared port 5353: %v", err)
	}
	defer advertiser.Close()
	time.Sleep(100 * time.Millisecond)
	endpoints, err := Browse(ctx, 2*time.Second, options)
	if err != nil {
		t.Fatalf("browse shared port 5353: %v", err)
	}
	found := false
	for _, endpoint := range endpoints {
		if endpoint.Instance == service.Instance && endpoint.Port == service.Port {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("service not found on shared port 5353: %+v", endpoints)
	}
}
