package lsp

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/shellenv"
)

// ToolInfo describes a development toolchain detected by doctor.
type ToolInfo struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Path      string `json:"path,omitempty"`
	Version   string `json:"version,omitempty"`
	Error     string `json:"error,omitempty"`
}

// DoctorReport is the environment health report shared by the doctor command and the system doctor action.
type DoctorReport struct {
	GeneratedAt     time.Time        `json:"generatedAt"`
	ProtocolVersion string           `json:"protocolVersion"`
	AgentVersion    string           `json:"agentVersion"`
	OS              string           `json:"os"`
	Arch            string           `json:"arch"`
	Hostname        string           `json:"hostname"`
	Shell           shellenv.Info    `json:"shell"`
	Tools           []ToolInfo       `json:"tools"`
	LSPs            []LanguageStatus `json:"lsps"`
}

// toolProbe defines a tool to detect and its version command.
type toolProbe struct {
	Name string
	Args []string
}

var toolProbes = []toolProbe{
	{Name: "go", Args: []string{"version"}},
	{Name: "node", Args: []string{"--version"}},
	{Name: "npm", Args: []string{"--version"}},
	{Name: "git", Args: []string{"--version"}},
	{Name: "clang", Args: []string{"--version"}},
	{Name: "rustc", Args: []string{"--version"}},
	{Name: "cargo", Args: []string{"--version"}},
	{Name: "python3", Args: []string{"--version"}},
	{Name: "php", Args: []string{"--version"}},
	{Name: "lua", Args: []string{"-v"}},
}

// Doctor collects OS, architecture, shell, toolchain, and language server status.
// This function does not modify any configuration or install any software.
func Doctor(ctx context.Context, resolver *Resolver, installer *Installer, agentVersion string) DoctorReport {
	hostname, _ := os.Hostname()
	shellInfo := shellenv.Detect(ctx)
	pathValue := shellInfo.LoginPath
	if strings.TrimSpace(pathValue) == "" {
		pathValue = os.Getenv("PATH")
	}
	tools := make([]ToolInfo, 0, len(toolProbes))
	for _, probe := range toolProbes {
		info := ToolInfo{Name: probe.Name}
		path, err := shellenv.FindInPath(probe.Name, pathValue)
		if err != nil {
			info.Error = err.Error()
			tools = append(tools, info)
			continue
		}
		info.Available = true
		info.Path = path
		version, versionErr := probeToolVersion(ctx, path, probe.Args, pathValue)
		if version != "" {
			info.Version = version
		}
		if versionErr != nil {
			info.Error = versionErr.Error()
		}
		tools = append(tools, info)
	}

	statuses := []LanguageStatus{}
	if installer != nil {
		statuses = installer.Statuses(ctx, resolver)
	}
	if statuses == nil {
		statuses = []LanguageStatus{}
	}
	return DoctorReport{
		GeneratedAt:     time.Now().UTC(),
		ProtocolVersion: protocol.ProtocolVersion,
		AgentVersion:    agentVersion,
		OS:              runtime.GOOS,
		Arch:            runtime.GOARCH,
		Hostname:        hostname,
		Shell:           shellInfo,
		Tools:           tools,
		LSPs:            statuses,
	}
}

// probeToolVersion runs the version command and takes the first non-empty output line. Each probe waits at most 3 seconds,
// preventing a tool from hanging doctor in a broken environment.
func probeToolVersion(ctx context.Context, path string, args []string, pathValue string) (string, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	command := exec.CommandContext(probeCtx, path, args...)
	command.Env = shellenv.BuildEnv(os.Environ(), map[string]string{"PATH": pathValue})
	output, err := command.CombinedOutput()
	version := firstNonEmptyLine(string(output))
	if len(version) > 240 {
		version = version[:240] + "..."
	}
	if err != nil {
		if probeCtx.Err() != nil {
			return version, probeCtx.Err()
		}
		return version, err
	}
	return version, nil
}

// firstNonEmptyLine returns the first non-empty text line in the output.
func firstNonEmptyLine(output string) string {
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line != "" {
			return line
		}
	}
	return ""
}
