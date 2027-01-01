package agent

import (
	"time"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

// RuntimeInfo is a snapshot of the Agent process's memory, CPU and child
// session load. Byte counts are the Go runtime's and operating system's view
// of the process; PeakRSSBytes is the process high-water mark from getrusage.
type RuntimeInfo struct {
	// Timestamp is when the snapshot was made in RFC 3339 format.
	Timestamp string
	// PID is the Agent process id.
	PID int
	// StartedAt is the Agent start time in RFC 3339 format.
	StartedAt string
	// UptimeSeconds is how long the Agent has been running.
	UptimeSeconds int
	// GoVersion is the Go toolchain that built the Agent.
	GoVersion string
	// Processors is the number of logical CPUs available to the Agent.
	Processors int
	// MaxProcs is the current GOMAXPROCS value.
	MaxProcs int
	// Goroutines is the current number of goroutines.
	Goroutines int
	// GarbageCollections is the number of completed GC cycles.
	GarbageCollections int
	// HeapObjects is the number of allocated heap objects.
	HeapObjects int64
	// HeapAllocBytes is the bytes of live heap objects.
	HeapAllocBytes int64
	// HeapInuseBytes is the bytes in non-idle heap spans.
	HeapInuseBytes int64
	// HeapSysBytes is the bytes obtained from the OS for the heap.
	HeapSysBytes int64
	// StackInuseBytes is the bytes in use by goroutine stacks.
	StackInuseBytes int64
	// SysBytes is the total bytes obtained from the OS by the Go runtime.
	SysBytes int64
	// PeakRSSBytes is the process's maximum resident set size.
	PeakRSSBytes int64
	// UserCPUSeconds is cumulative user CPU time for the Agent process.
	UserCPUSeconds float64
	// SystemCPUSeconds is cumulative system CPU time for the Agent process.
	SystemCPUSeconds float64
	// ActiveConnections is the number of authenticated QUIC connections.
	ActiveConnections int
	// LanguageServers is the number of running LSP processes.
	LanguageServers int
	// TerminalSessions is the number of retained terminal sessions.
	TerminalSessions int
}

// Runtime requests a fresh process load snapshot from the Agent.
func (s *Session) Runtime() (*RuntimeInfo, error) {
	var wire protocol.RuntimeInfo
	if err := s.doRequestTyped(&requestOptions{
		Channel: protocol.ChannelSystem,
		Action:  "runtime",
		payload: &protocol.SystemRequest{},
	}, &wire); err != nil {
		return nil, err
	}
	return runtimeInfoFromProtocol(wire), nil
}

func runtimeInfoFromProtocol(info protocol.RuntimeInfo) *RuntimeInfo {
	return &RuntimeInfo{
		Timestamp:          info.Timestamp.UTC().Format(time.RFC3339Nano),
		PID:                info.PID,
		StartedAt:          info.StartedAt.UTC().Format(time.RFC3339Nano),
		UptimeSeconds:      int(info.UptimeSeconds),
		GoVersion:          info.GoVersion,
		Processors:         info.Processors,
		MaxProcs:           info.MaxProcs,
		Goroutines:         info.Goroutines,
		GarbageCollections: int(info.GarbageCollections),
		HeapObjects:        int64(info.HeapObjects),
		HeapAllocBytes:     int64(info.HeapAllocBytes),
		HeapInuseBytes:     int64(info.HeapInuseBytes),
		HeapSysBytes:       int64(info.HeapSysBytes),
		StackInuseBytes:    int64(info.StackInuseBytes),
		SysBytes:           int64(info.SysBytes),
		PeakRSSBytes:       int64(info.PeakRSSBytes),
		UserCPUSeconds:     info.UserCPUSeconds,
		SystemCPUSeconds:   info.SystemCPUSeconds,
		ActiveConnections:  info.ActiveConnections,
		LanguageServers:    info.LanguageServers,
		TerminalSessions:   info.TerminalSessions,
	}
}
