package discovery

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"time"
)

const (
	queryRetryInterval = 500 * time.Millisecond
	readPollInterval   = 200 * time.Millisecond
	resultGracePeriod  = 500 * time.Millisecond
)

// Result describes a verified agent discovered on the LAN.
type Result struct {
	// Address is the IP address that answered the discovery query.
	Address string `json:"address"`
	// Port is the TLS-enabled WebSocket port reported by the agent.
	Port int `json:"port"`
	// Hostname is reported by the agent for display.
	Hostname string `json:"hostname"`
	// Version is the agent version.
	Version string `json:"version"`
	// Fingerprint is the lowercase hex SHA-256 fingerprint of the agent's TLS certificate.
	Fingerprint string `json:"fingerprint"`
}

// URL returns the WebSocket URL for this verified agent.
func (r Result) URL() string {
	return "wss://" + net.JoinHostPort(r.Address, strconv.Itoa(r.Port)) + "/ws"
}

// Discover sends authenticated discovery queries and returns verified agents.
// When targets is empty, it broadcasts on IPv4 interfaces and also queries
// loopback so that a locally running agent can be found.
func Discover(ctx context.Context, token string, port int, timeout time.Duration, targets []*net.UDPAddr) ([]Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if token == "" {
		return nil, errors.New("discovery token must not be empty")
	}
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid discovery port %d", port)
	}
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	if len(targets) == 0 {
		var err error
		targets, err = defaultTargets(port)
		if err != nil {
			return nil, err
		}
	}

	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return nil, fmt.Errorf("listen for discovery replies: %w", err)
	}
	defer func() { _ = conn.Close() }()

	nonce, err := randomNonce()
	if err != nil {
		return nil, fmt.Errorf("generate discovery nonce: %w", err)
	}
	k := deriveKeys(token)
	query := encodeQuery(k, nonce)
	send := func() {
		for _, target := range targets {
			if target == nil {
				continue
			}
			_, _ = conn.WriteToUDP(query, target)
		}
	}
	send()

	started := time.Now()
	lastSend := started
	var lastResult time.Time
	deadline := started.Add(timeout)
	seen := make(map[string]struct{})
	results := make([]Result, 0)
	buf := make([]byte, 2048)

	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		now := time.Now()
		if !lastResult.IsZero() {
			if quietDeadline := lastResult.Add(resultGracePeriod); quietDeadline.Before(deadline) {
				deadline = quietDeadline
			}
		}
		if !now.Before(deadline) {
			break
		}
		if len(results) == 0 && now.Sub(lastSend) >= queryRetryInterval {
			send()
			lastSend = now
		}
		wait := readPollInterval
		if remaining := time.Until(deadline); remaining < wait {
			wait = remaining
		}
		if wait <= 0 {
			break
		}
		if err := conn.SetReadDeadline(time.Now().Add(wait)); err != nil {
			return nil, fmt.Errorf("set discovery read deadline: %w", err)
		}
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				continue
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("read discovery reply: %w", err)
		}
		msg, ok := decodeResponse(k, buf[:n])
		if !ok || msg.Nonce != nonce || msg.TLSPort == 0 {
			continue
		}
		address := from.IP.String()
		fingerprint := hex.EncodeToString(msg.Fingerprint[:])
		key := address + ":" + strconv.Itoa(int(msg.TLSPort)) + ":" + fingerprint
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		lastResult = time.Now()
		results = append(results, Result{
			Address:     address,
			Port:        int(msg.TLSPort),
			Hostname:    msg.Hostname,
			Version:     msg.Version,
			Fingerprint: fingerprint,
		})
	}

	sort.Slice(results, func(i, j int) bool {
		if results[i].Address != results[j].Address {
			return results[i].Address < results[j].Address
		}
		if results[i].Port != results[j].Port {
			return results[i].Port < results[j].Port
		}
		return results[i].Fingerprint < results[j].Fingerprint
	})
	return results, nil
}

// defaultTargets returns the IPv4 broadcast addresses of active interfaces plus
// the loopback address.
func defaultTargets(port int) ([]*net.UDPAddr, error) {
	seen := make(map[string]struct{})
	targets := make([]*net.UDPAddr, 0, 4)
	add := func(ip net.IP) {
		if ip == nil {
			return
		}
		ip4 := ip.To4()
		if ip4 == nil {
			return
		}
		key := ip4.String()
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		targets = append(targets, &net.UDPAddr{IP: ip4, Port: port})
	}

	add(net.IPv4bcast)
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("list network interfaces: %w", err)
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, addrErr := iface.Addrs()
		if addrErr != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() {
				continue
			}
			mask := ipNet.Mask
			if len(mask) == net.IPv6len {
				mask = mask[12:]
			}
			if len(mask) != net.IPv4len {
				continue
			}
			broadcast := make(net.IP, net.IPv4len)
			for i := range broadcast {
				broadcast[i] = ip4[i] | ^mask[i]
			}
			add(broadcast)
		}
	}
	add(net.IPv4(127, 0, 0, 1))

	sort.Slice(targets, func(i, j int) bool {
		return targets[i].IP.String() < targets[j].IP.String()
	})
	return targets, nil
}
