package agent

import (
	"encoding/json"
	"fmt"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

// wireHostInfo is the JSON shape shared by system/ready, system/auth and
// system/info payloads.
type wireHostInfo struct {
	OK              bool            `json:"ok"`
	Authenticated   bool            `json:"authenticated"`
	AgentVersion    string          `json:"agentVersion"`
	ProtocolVersion string          `json:"protocolVersion"`
	Hostname        string          `json:"hostname"`
	OS              string          `json:"os"`
	Arch            string          `json:"arch"`
	PID             int             `json:"pid"`
	StartedAt       string          `json:"startedAt"`
	UptimeSeconds   int64           `json:"uptimeSeconds"`
	Features        map[string]bool `json:"features"`
}

func hostInfoFromWire(wire wireHostInfo) *HostInfo {
	return &HostInfo{
		Authenticated:   wire.Authenticated,
		AgentVersion:    wire.AgentVersion,
		ProtocolVersion: wire.ProtocolVersion,
		Hostname:        wire.Hostname,
		OS:              wire.OS,
		Arch:            wire.Arch,
		PID:             wire.PID,
		StartedAt:       wire.StartedAt,
		UptimeSeconds:   int(wire.UptimeSeconds),
		Features:        featureSetFromMap(wire.Features),
	}
}

func parseHostInfo(payload []byte) (*HostInfo, error) {
	var wire wireHostInfo
	if err := json.Unmarshal(payload, &wire); err != nil {
		return nil, fmt.Errorf("failed to decode host metadata: %w", err)
	}
	return hostInfoFromWire(wire), nil
}

func featureSetFromMap(features map[string]bool) *FeatureSet {
	return &FeatureSet{
		System:    features[protocol.ChannelSystem],
		FS:        features[protocol.ChannelFS],
		LSP:       features[protocol.ChannelLSP],
		Installer: features[protocol.ChannelInstaller],
		Terminal:  features[protocol.ChannelTerminal],
		Task:      features[protocol.ChannelTask],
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
	response, err := s.doRequest(&RequestOptions{
		Channel:     protocol.ChannelSystem,
		Action:      "info",
		PayloadJSON: "{}",
	})
	if err != nil {
		return nil, err
	}
	var wire wireHostInfo
	if err := decodeResult(response, &wire); err != nil {
		return nil, err
	}
	info := hostInfoFromWire(wire)
	s.setHostInfo(info)
	return cloneHostInfo(info), nil
}

// Features requests the current feature switch map from the agent.
func (s *Session) Features() (*FeatureSet, error) {
	response, err := s.doRequest(&RequestOptions{
		Channel:     protocol.ChannelSystem,
		Action:      "features",
		PayloadJSON: "{}",
	})
	if err != nil {
		return nil, err
	}
	var wire struct {
		Features map[string]bool `json:"features"`
	}
	if err := decodeResult(response, &wire); err != nil {
		return nil, err
	}
	return featureSetFromMap(wire.Features), nil
}

// Ping sends a system/ping request and returns the agent's current UTC time.
func (s *Session) Ping() (*PingResult, error) {
	response, err := s.doRequest(&RequestOptions{
		Channel:     protocol.ChannelSystem,
		Action:      "ping",
		PayloadJSON: "{}",
	})
	if err != nil {
		return nil, err
	}
	var wire struct {
		Time string `json:"time"`
	}
	if err := decodeResult(response, &wire); err != nil {
		return nil, err
	}
	return &PingResult{Time: wire.Time}, nil
}

// DoctorReport contains the raw environment diagnostics returned by Doctor.
type DoctorReport struct {
	// PayloadJSON is the complete report exactly as returned by the agent.
	PayloadJSON string
}

// Doctor requests the agent doctor report and returns its raw payload JSON.
//
// The report is large and evolves with the agent; the raw JSON keeps this API
// stable while allowing Swift or Go callers to decode the fields they need.
func (s *Session) Doctor() (*DoctorReport, error) {
	response, err := s.doRequest(&RequestOptions{
		Channel:     protocol.ChannelSystem,
		Action:      "doctor",
		PayloadJSON: "{}",
	})
	if err != nil {
		return nil, err
	}
	if err := responseError(response); err != nil {
		return nil, err
	}
	return &DoctorReport{PayloadJSON: response.PayloadJSON}, nil
}
