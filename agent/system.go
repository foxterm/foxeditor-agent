package agent

import (
	"time"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

// hostInfoFromProtocol converts typed host metadata into the public HostInfo
// shape, formatting the msgp time values as RFC 3339 strings.
func hostInfoFromProtocol(info protocol.HostInfo) *HostInfo {
	return &HostInfo{
		Authenticated:   info.Authenticated,
		AgentVersion:    info.AgentVersion,
		ProtocolVersion: info.ProtocolVersion,
		Hostname:        info.Hostname,
		OS:              info.OS,
		Arch:            info.Arch,
		PID:             info.PID,
		StartedAt:       info.StartedAt.UTC().Format(time.RFC3339Nano),
		UptimeSeconds:   int(info.UptimeSeconds),
		Features:        featureSetFromMap(info.Features),
	}
}

func featureSetFromMap(features map[string]bool) *FeatureSet {
	return &FeatureSet{
		System:    features[protocol.ChannelSystem],
		FS:        features[protocol.ChannelFS],
		LSP:       features[protocol.ChannelLSP],
		Installer: features[protocol.ChannelInstaller],
		Terminal:  features[protocol.ChannelTerminal],
		Task:      features[protocol.ChannelTask],
		Forward:   features[protocol.ChannelForward],
	}
}

func cloneHostInfo(info *HostInfo) *HostInfo {
	if info == nil {
		return nil
	}
	copied := *info
	if info.Features != nil {
		features := *info.Features
		copied.Features = &features
	}
	return &copied
}

// Info requests a fresh host information snapshot from the agent.
//
// The returned value is also cached for subsequent Host calls.
func (s *Session) Info() (*HostInfo, error) {
	var wire protocol.HostInfo
	if err := s.doRequestTyped(&requestOptions{
		Channel: protocol.ChannelSystem,
		Action:  "info",
		payload: &protocol.SystemRequest{},
	}, &wire); err != nil {
		return nil, err
	}
	info := hostInfoFromProtocol(wire)
	s.setHostInfo(info)
	return cloneHostInfo(info), nil
}

// Features requests the current feature switch map from the agent.
func (s *Session) Features() (*FeatureSet, error) {
	var wire protocol.FeaturesResult
	if err := s.doRequestTyped(&requestOptions{
		Channel: protocol.ChannelSystem,
		Action:  "features",
		payload: &protocol.SystemRequest{},
	}, &wire); err != nil {
		return nil, err
	}
	return featureSetFromMap(wire.Features), nil
}

// Ping sends a system/ping request and returns the agent's current UTC time.
func (s *Session) Ping() (*PingResult, error) {
	var wire protocol.PingResult
	if err := s.doRequestTyped(&requestOptions{
		Channel: protocol.ChannelSystem,
		Action:  "ping",
		payload: &protocol.SystemRequest{},
	}, &wire); err != nil {
		return nil, err
	}
	return &PingResult{Time: wire.Time.UTC().Format(time.RFC3339Nano)}, nil
}

// DoctorReport contains the environment diagnostics returned by Doctor.
type DoctorReport struct {
	// GeneratedAt is the report time in RFC 3339 format.
	GeneratedAt string
	// ProtocolVersion is the agent protocol version.
	ProtocolVersion string
	// AgentVersion is the agent build version.
	AgentVersion string
	// OS and Arch describe the agent platform.
	OS   string
	Arch string
	// Hostname is the agent host name.
	Hostname string
	// Shell, ShellName and LoginPath describe the login shell environment.
	Shell     string
	ShellName string
	LoginPath string
	// ShellError is set when detecting the login shell environment failed.
	ShellError string

	tools []DoctorToolInfo
	lsps  []InstallerLanguage
}

// DoctorToolInfo describes one development tool detected by Doctor.
type DoctorToolInfo struct {
	// Name is the tool name, such as go or node.
	Name string
	// Available reports whether the tool was found.
	Available bool
	// Path is the resolved executable path.
	Path string
	// Version is the parsed tool version.
	Version string
	// Error is set when probing the tool failed.
	Error string
}

// ToolCount returns the number of detected tools.
func (r *DoctorReport) ToolCount() int {
	if r == nil {
		return 0
	}
	return len(r.tools)
}

// ToolAt returns a copy of the tool at index, or nil when out of range.
func (r *DoctorReport) ToolAt(index int) *DoctorToolInfo {
	if r == nil || index < 0 || index >= len(r.tools) {
		return nil
	}
	tool := r.tools[index]
	return &tool
}

// LSPCount returns the number of language server statuses.
func (r *DoctorReport) LSPCount() int {
	if r == nil {
		return 0
	}
	return len(r.lsps)
}

// LSPAt returns a copy of the language server status at index, or nil when out
// of range.
func (r *DoctorReport) LSPAt(index int) *InstallerLanguage {
	if r == nil || index < 0 || index >= len(r.lsps) {
		return nil
	}
	status := r.lsps[index]
	return &status
}

// Doctor requests the agent environment diagnostics report.
func (s *Session) Doctor() (*DoctorReport, error) {
	var wire protocol.DoctorReport
	if err := s.doRequestTyped(&requestOptions{
		Channel: protocol.ChannelSystem,
		Action:  "doctor",
		payload: &protocol.SystemRequest{},
	}, &wire); err != nil {
		return nil, err
	}
	report := &DoctorReport{
		GeneratedAt:     wire.GeneratedAt.UTC().Format(time.RFC3339Nano),
		ProtocolVersion: wire.ProtocolVersion,
		AgentVersion:    wire.AgentVersion,
		OS:              wire.OS,
		Arch:            wire.Arch,
		Hostname:        wire.Hostname,
		Shell:           wire.Shell.Shell,
		ShellName:       wire.Shell.ShellName,
		LoginPath:       wire.Shell.LoginPath,
		ShellError:      wire.Shell.Error,
		tools:           make([]DoctorToolInfo, len(wire.Tools)),
		lsps:            make([]InstallerLanguage, len(wire.LSPs)),
	}
	for i, tool := range wire.Tools {
		report.tools[i] = DoctorToolInfo{
			Name:      tool.Name,
			Available: tool.Available,
			Path:      tool.Path,
			Version:   tool.Version,
			Error:     tool.Error,
		}
	}
	for i, status := range wire.LSPs {
		report.lsps[i] = installerLanguageFromProtocol(status)
	}
	return report, nil
}
