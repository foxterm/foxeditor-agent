package mdns

import (
	"net"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// TestProcessBrowseMessageIgnoresOtherServices verifies that records for
// unrelated mDNS services sharing port 5353 are not reported as agents.
func TestProcessBrowseMessageIgnoresOtherServices(t *testing.T) {
	const (
		agentInstance     = "FoxEditor-test._foxeditor._udp.local."
		agentHost         = "foxeditor-test.local."
		otherServiceType  = "_apple-mobdev2._tcp.local."
		otherInstance     = "phone." + otherServiceType
		otherHost         = "phone.local."
		otherServicePort  = 32498
		agentServicePort  = 19000
		unrelatedTXTValue = "foo=bar"
	)

	var answers []dnsmessage.Resource
	add := func(record dnsmessage.Resource, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("construct record: %v", err)
		}
		answers = append(answers, record)
	}
	add(ptrRecord(ServiceFQDN, agentInstance, time.Minute))
	add(srvRecord(agentInstance, agentHost, agentServicePort, time.Minute))
	add(txtRecord(agentInstance, []string{"v=0.1.0"}, time.Minute))
	add(aRecord(agentHost, net.IPv4(127, 0, 0, 1), time.Minute))
	add(ptrRecord(otherServiceType, otherInstance, time.Minute))
	add(srvRecord(otherInstance, otherHost, otherServicePort, time.Minute))
	add(txtRecord(otherInstance, []string{unrelatedTXTValue}, time.Minute))
	add(aRecord(otherHost, net.IPv4(192, 0, 2, 1), time.Minute))

	message := dnsmessage.Message{
		Header:  dnsmessage.Header{Response: true},
		Answers: answers,
	}
	instances := make(map[string]*browsedInstance)
	hostIPs := make(map[string][]net.IP)
	processBrowseMessage(&message, nil, instances, hostIPs)

	if len(instances) != 1 {
		t.Fatalf("got %d instances, want only %q: %+v", len(instances), agentInstance, instances)
	}
	agent, ok := instances[agentInstance]
	if !ok {
		t.Fatalf("agent instance missing: %+v", instances)
	}
	if agent.host != agentHost || agent.port != agentServicePort {
		t.Fatalf("agent endpoint = %+v", agent)
	}
	if agent.txt["v"] != "0.1.0" {
		t.Fatalf("agent TXT = %+v", agent.txt)
	}
	if _, exists := instances[otherInstance]; exists {
		t.Fatalf("unrelated mDNS service was included: %+v", instances)
	}
	if ips := hostIPs[agentHost]; len(ips) != 1 || !ips[0].Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("agent host IPs = %v", ips)
	}
}
