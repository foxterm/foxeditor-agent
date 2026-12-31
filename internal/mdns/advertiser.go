package mdns

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// Advertiser publishes a FoxEditor service over mDNS.
type Advertiser struct {
	service   Service
	options   Options
	socket    *mdnsSocket
	logger    *log.Logger
	closeOnce sync.Once
	done      chan struct{}
	wg        sync.WaitGroup
}

// StartAdvertiser starts advertising service. The returned Advertiser stays
// active until Close is called or ctx is canceled.
func StartAdvertiser(ctx context.Context, service Service, opts Options) (*Advertiser, error) {
	if err := validateService(service); err != nil {
		return nil, err
	}
	opts = opts.normalized()
	if len(service.IPs) == 0 {
		service.IPs = localIPv4Addresses()
	}
	if len(service.IPs) == 0 {
		return nil, errors.New("no IPv4 address available to advertise")
	}
	service.IPs = uniqueIPs(service.IPs)
	logger := opts.Logger
	if logger == nil {
		logger = log.Default()
	}
	socket, err := openMDNSSocket(opts.Port, opts.IncludeLoopback)
	if err != nil {
		return nil, err
	}
	advertiser := &Advertiser{
		service: service,
		options: opts,
		socket:  socket,
		logger:  logger,
		done:    make(chan struct{}),
	}
	advertiser.wg.Add(2)
	go advertiser.readLoop()
	go advertiser.announceLoop()
	if ctx != nil {
		go func() {
			select {
			case <-ctx.Done():
				_ = advertiser.Close()
			case <-advertiser.done:
			}
		}()
	}
	return advertiser, nil
}

func (a *Advertiser) readLoop() {
	defer a.wg.Done()
	buffer := make([]byte, 9000)
	for {
		payload, source, ifIndex, err := a.socket.readPacket(buffer)
		if err != nil {
			select {
			case <-a.done:
				return
			default:
				return
			}
		}
		if source == nil {
			continue
		}
		var query dnsmessage.Message
		if err := query.Unpack(payload); err != nil || query.Header.Response {
			continue
		}
		response, err := a.responseFor(query)
		if err != nil || response == nil {
			continue
		}
		packed, err := response.Pack()
		if err != nil {
			continue
		}
		if source.Port != a.options.Port {
			a.socket.sendOnInterface(packed, ifIndex, source)
			continue
		}
		if ifIndex > 0 {
			a.socket.sendOnInterface(packed, ifIndex, a.socket.group)
		} else {
			a.socket.sendMulticast(packed)
		}
	}
}

func (a *Advertiser) announceLoop() {
	defer a.wg.Done()
	if payload, err := a.announcement(false); err == nil {
		a.socket.sendMulticast(payload)
	}
	announceTicker := time.NewTicker(a.options.AnnounceInterval)
	defer announceTicker.Stop()
	refreshTicker := time.NewTicker(30 * time.Second)
	defer refreshTicker.Stop()
	for {
		select {
		case <-a.done:
			return
		case <-announceTicker.C:
			if payload, err := a.announcement(false); err == nil {
				a.socket.sendMulticast(payload)
			}
		case <-refreshTicker.C:
			if err := a.socket.refreshInterfaces(); err == nil {
				if payload, err := a.announcement(false); err == nil {
					a.socket.sendMulticast(payload)
				}
			}
		}
	}
}

// Close sends a goodbye announcement and releases the socket.
func (a *Advertiser) Close() error {
	if a == nil {
		return nil
	}
	var closeErr error
	a.closeOnce.Do(func() {
		close(a.done)
		if payload, err := a.announcement(true); err == nil {
			a.socket.sendMulticast(payload)
		}
		closeErr = a.socket.Close()
		a.wg.Wait()
	})
	return closeErr
}

func (a *Advertiser) responseFor(query dnsmessage.Message) (*dnsmessage.Message, error) {
	serviceName := ServiceFQDN
	instanceName := instanceFQDN(a.service.Instance)
	hostName := hostFQDN(a.service.Host)
	wantPTR := false
	wantInstance := false
	wantHost := false
	wantMeta := false
	for _, question := range query.Questions {
		name := question.Name.String()
		switch {
		case name == ServiceFQDN && (question.Type == dnsmessage.TypePTR || question.Type == dnsmessage.TypeALL):
			wantPTR = true
		case name == instanceName && (question.Type == dnsmessage.TypeSRV || question.Type == dnsmessage.TypeTXT || question.Type == dnsmessage.TypeALL):
			wantInstance = true
		case name == hostName && (question.Type == dnsmessage.TypeA || question.Type == dnsmessage.TypeALL):
			wantHost = true
		case name == MetaQuery && (question.Type == dnsmessage.TypePTR || question.Type == dnsmessage.TypeALL):
			wantMeta = true
		}
	}
	if !wantPTR && !wantInstance && !wantHost && !wantMeta {
		return nil, nil
	}
	response := &dnsmessage.Message{
		Header: dnsmessage.Header{
			ID:               0,
			Response:         true,
			Authoritative:    true,
			RecursionDesired: false,
		},
	}
	ttl := serviceTTL(a.service)
	ttlPTR := PTRTTL
	if a.options.Port != DefaultPort {
		// Custom-port tests should not leave long-lived caches.
		ttlPTR = ttl
	}
	if wantMeta {
		record, err := ptrRecord(MetaQuery, ServiceFQDN, ttlPTR)
		if err != nil {
			return nil, err
		}
		response.Answers = append(response.Answers, record)
	}
	if wantPTR {
		record, err := ptrRecord(serviceName, instanceName, ttlPTR)
		if err != nil {
			return nil, err
		}
		response.Answers = append(response.Answers, record)
	}
	if wantInstance {
		srv, err := srvRecord(instanceName, hostName, a.service.Port, ttl)
		if err != nil {
			return nil, err
		}
		response.Answers = append(response.Answers, srv)
		txt, err := txtRecord(instanceName, a.service.TXT, ttl)
		if err != nil {
			return nil, err
		}
		response.Answers = append(response.Answers, txt)
	}
	if wantPTR && !wantInstance {
		srv, err := srvRecord(instanceName, hostName, a.service.Port, ttl)
		if err != nil {
			return nil, err
		}
		response.Additionals = append(response.Additionals, srv)
		txt, err := txtRecord(instanceName, a.service.TXT, ttl)
		if err != nil {
			return nil, err
		}
		response.Additionals = append(response.Additionals, txt)
	}
	addAAnswers := wantHost
	addAAdditionals := wantPTR || (wantInstance && !wantHost)
	if addAAnswers || addAAdditionals {
		for _, ip := range a.service.IPs {
			aRecord, err := aRecord(hostName, ip, ttl)
			if err != nil {
				return nil, err
			}
			if addAAnswers {
				response.Answers = append(response.Answers, aRecord)
			} else {
				response.Additionals = append(response.Additionals, aRecord)
			}
		}
	}
	return response, nil
}

func (a *Advertiser) announcement(goodbye bool) ([]byte, error) {
	ttl := serviceTTL(a.service)
	ttlPTR := PTRTTL
	if a.options.Port != DefaultPort || goodbye {
		ttlPTR = ttl
	}
	if goodbye {
		ttl = 0
		ttlPTR = 0
	}
	serviceName := ServiceFQDN
	instanceName := instanceFQDN(a.service.Instance)
	hostName := hostFQDN(a.service.Host)
	message := &dnsmessage.Message{
		Header: dnsmessage.Header{
			ID:            0,
			Response:      true,
			Authoritative: true,
		},
	}
	ptr, err := ptrRecord(serviceName, instanceName, ttlPTR)
	if err != nil {
		return nil, err
	}
	srv, err := srvRecord(instanceName, hostName, a.service.Port, ttl)
	if err != nil {
		return nil, err
	}
	txt, err := txtRecord(instanceName, a.service.TXT, ttl)
	if err != nil {
		return nil, err
	}
	message.Answers = append(message.Answers, ptr, srv, txt)
	for _, ip := range a.service.IPs {
		record, err := aRecord(hostName, ip, ttl)
		if err != nil {
			return nil, err
		}
		message.Answers = append(message.Answers, record)
	}
	return message.Pack()
}

// TXTForKeyValue builds a TXT slice from key/value pairs in stable order.
func TXTForKeyValue(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sortStrings(keys)
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+"="+values[key])
	}
	return out
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

func interfaceName(index int) string {
	iface, err := net.InterfaceByIndex(index)
	if err != nil {
		return fmt.Sprintf("if%d", index)
	}
	return iface.Name
}
