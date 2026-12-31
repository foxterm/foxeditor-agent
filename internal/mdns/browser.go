package mdns

import (
	"context"
	"errors"
	"net"
	"sort"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

type browsedInstance struct {
	instanceFQDN string
	host         string
	port         int
	txt          map[string]string
	sourceIP     net.IP
}

// Browse discovers FoxEditor services for the supplied timeout. It sends PTR
// queries, follows up with SRV/TXT/A queries when a response omits records, and
// returns deduplicated endpoints.
func Browse(ctx context.Context, timeout time.Duration, opts Options) ([]Endpoint, error) {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	opts = opts.normalized()
	socket, err := openMDNSSocket(opts.Port, opts.IncludeLoopback)
	if err != nil {
		return nil, err
	}
	defer socket.Close()
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	instances := make(map[string]*browsedInstance)
	hostIPs := make(map[string][]net.IP)
	sentSRV := make(map[string]bool)
	sentTXT := make(map[string]bool)
	sentA := make(map[string]bool)
	lastPTR := time.Time{}

	sendPTR := func() error {
		payload, err := queryMessage(ServiceFQDN, dnsmessage.TypePTR)
		if err != nil {
			return err
		}
		socket.sendMulticast(payload)
		lastPTR = time.Now()
		return nil
	}
	sendQuery := func(name string, queryType dnsmessage.Type) {
		payload, err := queryMessage(name, queryType)
		if err == nil {
			socket.sendMulticast(payload)
		}
	}
	followUps := func() {
		for name, instance := range instances {
			if instance.port == 0 && !sentSRV[name] {
				sentSRV[name] = true
				sendQuery(name, dnsmessage.TypeSRV)
			}
			if instance.txt == nil && !sentTXT[name] {
				sentTXT[name] = true
				sendQuery(name, dnsmessage.TypeTXT)
			}
			if instance.host != "" && len(hostIPs[instance.host]) == 0 && !sentA[instance.host] {
				sentA[instance.host] = true
				sendQuery(instance.host, dnsmessage.TypeA)
			}
		}
	}
	if err := sendPTR(); err != nil {
		return nil, err
	}
	buffer := make([]byte, 9000)
	for {
		if ctx.Err() != nil {
			break
		}
		now := time.Now()
		if !now.Before(deadline) {
			break
		}
		if now.Sub(lastPTR) >= 500*time.Millisecond {
			_ = sendPTR()
		}
		slice := 250 * time.Millisecond
		if remaining := time.Until(deadline); remaining < slice {
			slice = remaining
		}
		if slice <= 0 {
			break
		}
		_ = socket.setReadDeadline(time.Now().Add(slice))
		payload, source, _, err := socket.readPacket(buffer)
		if err != nil {
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				followUps()
				continue
			}
			break
		}
		var message dnsmessage.Message
		if err := message.Unpack(payload); err != nil || !message.Header.Response {
			continue
		}
		processBrowseMessage(&message, source, instances, hostIPs)
		followUps()
	}
	endpoints := make([]Endpoint, 0, len(instances))
	for name, instance := range instances {
		if instance.port == 0 {
			continue
		}
		host := instance.host
		if host == "" {
			host = name
		}
		ips := sortedIPs(hostIPs[host])
		if len(ips) == 0 && instance.sourceIP != nil {
			ips = []net.IP{instance.sourceIP}
		}
		instanceLabel := strings.TrimSuffix(name, "."+ServiceFQDN)
		endpoints = append(endpoints, Endpoint{
			Instance: instanceLabel,
			Host:     strings.TrimSuffix(host, "."),
			Port:     instance.port,
			IPs:      ips,
			TXT:      instance.txt,
		})
	}
	sort.Slice(endpoints, func(i, j int) bool {
		if endpoints[i].Instance == endpoints[j].Instance {
			return endpoints[i].Host < endpoints[j].Host
		}
		return endpoints[i].Instance < endpoints[j].Instance
	})
	return endpoints, nil
}

// processBrowseMessage merges records from one mDNS response into the browse
// state. The mDNS port is shared with other services on the host, so only
// records for the FoxEditor service type are considered.
func processBrowseMessage(message *dnsmessage.Message, source *net.UDPAddr, instances map[string]*browsedInstance, hostIPs map[string][]net.IP) {
	records := make([]dnsmessage.Resource, 0, len(message.Answers)+len(message.Additionals))
	records = append(records, message.Answers...)
	records = append(records, message.Additionals...)
	for _, record := range records {
		name := record.Header.Name.String()
		switch body := record.Body.(type) {
		case *dnsmessage.PTRResource:
			if !strings.EqualFold(name, ServiceFQDN) {
				continue
			}
			instanceName := body.PTR.String()
			if !isServiceInstanceName(instanceName) {
				continue
			}
			state, ok := instances[instanceName]
			if !ok {
				state = &browsedInstance{instanceFQDN: instanceName}
				instances[instanceName] = state
			}
			if source != nil {
				state.sourceIP = source.IP
			}
		case *dnsmessage.SRVResource:
			if !isServiceInstanceName(name) {
				continue
			}
			state, ok := instances[name]
			if !ok {
				state = &browsedInstance{instanceFQDN: name}
				instances[name] = state
			}
			state.host = body.Target.String()
			state.port = int(body.Port)
			if source != nil {
				state.sourceIP = source.IP
			}
		case *dnsmessage.TXTResource:
			if !isServiceInstanceName(name) {
				continue
			}
			state, ok := instances[name]
			if !ok {
				state = &browsedInstance{instanceFQDN: name}
				instances[name] = state
			}
			state.txt = parseTXT(body.TXT)
		case *dnsmessage.AResource:
			ip := net.IPv4(body.A[0], body.A[1], body.A[2], body.A[3])
			hostIPs[name] = uniqueIPs(append(hostIPs[name], ip))
		}
	}
}

// isServiceInstanceName reports whether name is an instance name below the
// FoxEditor service type, such as FoxEditor-x._foxeditor._udp.local.
func isServiceInstanceName(name string) bool {
	suffix := "." + ServiceFQDN
	if len(name) <= len(suffix) {
		return false
	}
	return strings.EqualFold(name[len(name)-len(suffix):], suffix)
}
