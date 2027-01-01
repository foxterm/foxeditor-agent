package server

import (
	"os"
	"runtime"
	"time"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

type processUsage struct {
	PeakRSSBytes     int64
	UserCPUSeconds   float64
	SystemCPUSeconds float64
}

// runtimeInfo builds the process load snapshot returned by system/runtime. It includes Go runtime
// memory statistics, the operating system's peak RSS and cumulative CPU time, plus the number of
// active connections and child sessions so a client can show the Agent's current load.
func (s *Server) runtimeInfo() *protocol.RuntimeInfo {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	usage := readProcessUsage()
	now := time.Now().UTC()
	uptime := now.Sub(s.started)
	if uptime < 0 {
		uptime = 0
	}

	s.mu.Lock()
	connections := len(s.connections)
	s.mu.Unlock()
	languageServers := 0
	if s.pool != nil {
		languageServers = len(s.pool.List().Sessions)
	}
	terminalSessions := 0
	if s.terminal != nil {
		terminalSessions = len(s.terminal.List().Sessions)
	}

	return &protocol.RuntimeInfo{
		OK:                 true,
		Timestamp:          now,
		PID:                os.Getpid(),
		StartedAt:          s.started.UTC(),
		UptimeSeconds:      int64(uptime.Seconds()),
		GoVersion:          runtime.Version(),
		Processors:         runtime.NumCPU(),
		MaxProcs:           runtime.GOMAXPROCS(0),
		Goroutines:         runtime.NumGoroutine(),
		GarbageCollections: stats.NumGC,
		HeapObjects:        stats.HeapObjects,
		HeapAllocBytes:     stats.HeapAlloc,
		HeapInuseBytes:     stats.HeapInuse,
		HeapSysBytes:       stats.HeapSys,
		StackInuseBytes:    stats.StackInuse,
		SysBytes:           stats.Sys,
		PeakRSSBytes:       uint64(max(usage.PeakRSSBytes, 0)),
		UserCPUSeconds:     usage.UserCPUSeconds,
		SystemCPUSeconds:   usage.SystemCPUSeconds,
		ActiveConnections:  connections,
		LanguageServers:    languageServers,
		TerminalSessions:   terminalSessions,
	}
}
