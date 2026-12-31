package mdns

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"syscall"
	"time"

	"golang.org/x/net/ipv4"
	"golang.org/x/sys/unix"
)

const (
	// DefaultPort is the standard mDNS port.
	DefaultPort = 5353
	// multicastGroup is the IPv4 mDNS group address.
	multicastGroup = "224.0.0.251"
)

type mdnsSocket struct {
	conn            *net.UDPConn
	pc              *ipv4.PacketConn
	port            int
	group           *net.UDPAddr
	includeLoopback bool

	mu     sync.Mutex
	joined map[int]net.Interface
	closed bool

	writeMu sync.Mutex
}

func openMDNSSocket(port int, includeLoopback bool) (*mdnsSocket, error) {
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("invalid mDNS port %d", port)
	}
	group := &net.UDPAddr{IP: net.ParseIP(multicastGroup), Port: port}
	listenConfig := net.ListenConfig{
		Control: func(_, _ string, raw syscall.RawConn) error {
			var setErr error
			if err := raw.Control(func(fd uintptr) {
				if err := unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); err != nil {
					setErr = err
					return
				}
				if err := unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEPORT, 1); err != nil {
					setErr = err
				}
			}); err != nil {
				return err
			}
			return setErr
		},
	}
	packetConn, err := listenConfig.ListenPacket(context.Background(), "udp4", fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		return nil, fmt.Errorf("bind mDNS UDP port %d: %w", port, err)
	}
	udpConn, ok := packetConn.(*net.UDPConn)
	if !ok {
		_ = packetConn.Close()
		return nil, errors.New("mDNS listener is not a UDP connection")
	}
	pc := ipv4.NewPacketConn(udpConn)
	_ = pc.SetControlMessage(ipv4.FlagInterface, true)
	_ = pc.SetMulticastTTL(255)
	_ = pc.SetMulticastLoopback(true)
	socket := &mdnsSocket{
		conn:            udpConn,
		pc:              pc,
		port:            port,
		group:           group,
		includeLoopback: includeLoopback,
		joined:          make(map[int]net.Interface),
	}
	if err := socket.refreshInterfaces(); err != nil {
		_ = socket.Close()
		return nil, err
	}
	return socket, nil
}

func (s *mdnsSocket) refreshInterfaces() error {
	ifaces, err := net.Interfaces()
	if err != nil {
		return fmt.Errorf("list network interfaces: %w", err)
	}
	wanted := make(map[int]net.Interface)
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagMulticast == 0 {
			continue
		}
		if iface.Flags&net.FlagLoopback != 0 && !s.includeLoopback {
			continue
		}
		wanted[iface.Index] = iface
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("mDNS socket is closed")
	}
	for index, iface := range s.joined {
		if _, ok := wanted[index]; ok {
			continue
		}
		_ = s.pc.LeaveGroup(&iface, s.group)
		delete(s.joined, index)
	}
	for index, iface := range wanted {
		if _, ok := s.joined[index]; ok {
			continue
		}
		ifaceCopy := iface
		if err := s.pc.JoinGroup(&ifaceCopy, s.group); err != nil {
			continue
		}
		s.joined[index] = ifaceCopy
	}
	if len(s.joined) == 0 {
		return errors.New("no multicast-capable network interface available for mDNS")
	}
	return nil
}

func (s *mdnsSocket) interfaceIndexes() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]int, 0, len(s.joined))
	for index := range s.joined {
		out = append(out, index)
	}
	return out
}

func (s *mdnsSocket) sendMulticast(payload []byte) {
	indexes := s.interfaceIndexes()
	if len(indexes) == 0 {
		s.sendOnInterface(payload, 0, s.group)
		return
	}
	for _, index := range indexes {
		s.sendOnInterface(payload, index, s.group)
	}
}

func (s *mdnsSocket) sendOnInterface(payload []byte, ifIndex int, dst *net.UDPAddr) {
	if dst == nil {
		dst = s.group
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var control *ipv4.ControlMessage
	if ifIndex > 0 {
		control = &ipv4.ControlMessage{IfIndex: ifIndex}
	}
	_, _ = s.pc.WriteTo(payload, control, dst)
}

// readPacket returns the payload, source address, and interface index.
func (s *mdnsSocket) readPacket(buffer []byte) ([]byte, *net.UDPAddr, int, error) {
	n, control, source, err := s.pc.ReadFrom(buffer)
	if err != nil {
		return nil, nil, 0, err
	}
	udpSource, _ := source.(*net.UDPAddr)
	ifIndex := 0
	if control != nil {
		ifIndex = control.IfIndex
	}
	payload := make([]byte, n)
	copy(payload, buffer[:n])
	return payload, udpSource, ifIndex, nil
}

func (s *mdnsSocket) setReadDeadline(deadline time.Time) error {
	return s.conn.SetReadDeadline(deadline)
}

func (s *mdnsSocket) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	joined := make([]net.Interface, 0, len(s.joined))
	for _, iface := range s.joined {
		joined = append(joined, iface)
	}
	s.joined = nil
	s.mu.Unlock()
	for _, iface := range joined {
		ifaceCopy := iface
		_ = s.pc.LeaveGroup(&ifaceCopy, s.group)
	}
	return s.conn.Close()
}
