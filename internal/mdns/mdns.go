// Package mdns implements the mDNS/DNS-SD subset used by FoxEditor Agent:
// service advertisement and browsing for _foxeditor._udp.local. It uses the
// standard multicast DNS port and shares it with the system responder through
// SO_REUSEADDR/SO_REUSEPORT.
package mdns

import (
	"errors"
	"fmt"
	"log"
	"net"
	"sort"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	// ServiceType is the DNS-SD service type. QUIC runs over UDP.
	ServiceType = "_foxeditor._udp"
	// ServiceFQDN is the fully qualified service type.
	ServiceFQDN = ServiceType + ".local."
	// MetaQuery is the DNS-SD service-type enumeration name.
	MetaQuery = "_services._dns-sd._udp.local."
	// DefaultTTL is used for SRV, TXT, and A records.
	DefaultTTL = 120 * time.Second
	// PTRTTL is used for service PTR records.
	PTRTTL = 4500 * time.Second
)

// Options configures mDNS sockets and announcement timing.
type Options struct {
	// Port is the mDNS port. Zero uses 5353. Tests may use another port.
	Port int
	// IncludeLoopback enables multicast on loopback interfaces.
	IncludeLoopback bool
	// Logger receives operational errors. Nil discards output.
	Logger *log.Logger
	// AnnounceInterval is the periodic re-announce interval. Zero uses 60s.
	AnnounceInterval time.Duration
}

func (o Options) normalized() Options {
	if o.Port == 0 {
		o.Port = DefaultPort
	}
	if o.AnnounceInterval <= 0 {
		o.AnnounceInterval = 60 * time.Second
	}
	return o
}

// Service describes the advertised FoxEditor Agent endpoint.
type Service struct {
	// Instance is the DNS-SD instance label, without the service suffix.
	Instance string
	// Host is the target host label, without the .local suffix.
	Host string
	// Port is the QUIC UDP port.
	Port int
	// TXT contains key=value strings. Do not put the access token here.
	TXT []string
	// IPs are the host IPv4 addresses. Empty derives non-loopback addresses.
	IPs []net.IP
	// TTL overrides DefaultTTL for SRV/TXT/A when non-zero.
	TTL time.Duration
}

// Endpoint is one discovered service instance.
type Endpoint struct {
	Instance string
	Host     string
	Port     int
	IPs      []net.IP
	TXT      map[string]string
}

// TXTValue returns a TXT value by key.
func (e Endpoint) TXTValue(key string) string {
	if e.TXT == nil {
		return ""
	}
	return e.TXT[key]
}

func validateService(service Service) error {
	if strings.TrimSpace(service.Instance) == "" {
		return errors.New("mDNS instance name must not be empty")
	}
	if strings.Contains(service.Instance, ".") || len(service.Instance) > 63 {
		return errors.New("mDNS instance name must be a single DNS label")
	}
	if strings.TrimSpace(service.Host) == "" {
		return errors.New("mDNS host name must not be empty")
	}
	if strings.Contains(service.Host, ".") || len(service.Host) > 63 {
		return errors.New("mDNS host name must be a single DNS label")
	}
	if service.Port < 1 || service.Port > 65535 {
		return fmt.Errorf("invalid advertised port %d", service.Port)
	}
	for _, txt := range service.TXT {
		if len(txt) > 255 {
			return errors.New("mDNS TXT entry exceeds 255 bytes")
		}
	}
	return nil
}

func instanceFQDN(instance string) string {
	return instance + "." + ServiceFQDN
}

func hostFQDN(host string) string {
	return host + ".local."
}

func dnsName(value string) (dnsmessage.Name, error) {
	name, err := dnsmessage.NewName(value)
	if err != nil {
		return dnsmessage.Name{}, fmt.Errorf("invalid DNS name %q: %w", value, err)
	}
	return name, nil
}

func resourceHeader(name string, resourceType dnsmessage.Type, ttl time.Duration, flush bool) (dnsmessage.ResourceHeader, error) {
	parsed, err := dnsName(name)
	if err != nil {
		return dnsmessage.ResourceHeader{}, err
	}
	class := dnsmessage.ClassINET
	if flush {
		class = dnsmessage.Class(0x8000 | uint16(dnsmessage.ClassINET))
	}
	return dnsmessage.ResourceHeader{
		Name:  parsed,
		Type:  resourceType,
		Class: class,
		TTL:   uint32(ttl / time.Second),
	}, nil
}

func ptrRecord(name, target string, ttl time.Duration) (dnsmessage.Resource, error) {
	header, err := resourceHeader(name, dnsmessage.TypePTR, ttl, false)
	if err != nil {
		return dnsmessage.Resource{}, err
	}
	targetName, err := dnsName(target)
	if err != nil {
		return dnsmessage.Resource{}, err
	}
	return dnsmessage.Resource{Header: header, Body: &dnsmessage.PTRResource{PTR: targetName}}, nil
}

func srvRecord(name, target string, port int, ttl time.Duration) (dnsmessage.Resource, error) {
	header, err := resourceHeader(name, dnsmessage.TypeSRV, ttl, true)
	if err != nil {
		return dnsmessage.Resource{}, err
	}
	targetName, err := dnsName(target)
	if err != nil {
		return dnsmessage.Resource{}, err
	}
	return dnsmessage.Resource{
		Header: header,
		Body: &dnsmessage.SRVResource{
			Priority: 0,
			Weight:   0,
			Port:     uint16(port),
			Target:   targetName,
		},
	}, nil
}

func txtRecord(name string, txt []string, ttl time.Duration) (dnsmessage.Resource, error) {
	header, err := resourceHeader(name, dnsmessage.TypeTXT, ttl, true)
	if err != nil {
		return dnsmessage.Resource{}, err
	}
	return dnsmessage.Resource{Header: header, Body: &dnsmessage.TXTResource{TXT: txt}}, nil
}

func aRecord(name string, ip net.IP, ttl time.Duration) (dnsmessage.Resource, error) {
	ipv4 := ip.To4()
	if ipv4 == nil {
		return dnsmessage.Resource{}, fmt.Errorf("not an IPv4 address: %s", ip)
	}
	header, err := resourceHeader(name, dnsmessage.TypeA, ttl, true)
	if err != nil {
		return dnsmessage.Resource{}, err
	}
	copyAddress := [4]byte{}
	copy(copyAddress[:], ipv4)
	return dnsmessage.Resource{Header: header, Body: &dnsmessage.AResource{A: copyAddress}}, nil
}

func serviceTTL(service Service) time.Duration {
	if service.TTL > 0 {
		return service.TTL
	}
	return DefaultTTL
}

// localIPv4Addresses returns all non-loopback IPv4 addresses.
func localIPv4Addresses() []net.IP {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []net.IP
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addrs {
			var ip net.IP
			switch value := address.(type) {
			case *net.IPNet:
				ip = value.IP
			case *net.IPAddr:
				ip = value.IP
			}
			if ip == nil || ip.To4() == nil || ip.IsLoopback() {
				continue
			}
			out = append(out, ip.To4())
		}
	}
	return uniqueIPs(out)
}

func uniqueIPs(ips []net.IP) []net.IP {
	seen := make(map[string]struct{}, len(ips))
	out := make([]net.IP, 0, len(ips))
	for _, ip := range ips {
		if ip == nil {
			continue
		}
		key := ip.String()
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, append(net.IP(nil), ip...))
	}
	return out
}

func queryMessage(name string, queryType dnsmessage.Type) ([]byte, error) {
	parsed, err := dnsName(name)
	if err != nil {
		return nil, err
	}
	message := dnsmessage.Message{
		Header: dnsmessage.Header{
			ID:                 0,
			Response:           false,
			OpCode:             dnsmessage.OpCode(0),
			RecursionDesired:   false,
			RecursionAvailable: false,
		},
		Questions: []dnsmessage.Question{{
			Name:  parsed,
			Type:  queryType,
			Class: dnsmessage.ClassINET,
		}},
	}
	return message.Pack()
}

func parseTXT(entries []string) map[string]string {
	out := make(map[string]string, len(entries))
	for _, entry := range entries {
		key, value, found := strings.Cut(entry, "=")
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if !found {
			value = ""
		}
		out[key] = value
	}
	return out
}

func sortedIPs(ips []net.IP) []net.IP {
	out := uniqueIPs(ips)
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}
