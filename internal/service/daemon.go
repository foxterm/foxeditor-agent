// Package service installs foxeditor-agent as a macOS LaunchAgent or Linux
// systemd system service, and provides uninstall and status queries.
//
// The macOS service is always installed under the current desktop user's
// ~/Library/LaunchAgents and must not be run as root (otherwise the launchd
// domain and configuration directory ownership will be wrong). The Linux system
// service lives in /etc/systemd/system and requires root (sudo is recommended;
// SUDO_USER is used as the run account).
package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/foxterm/foxeditor-agent/internal/shellenv"
)

// Service identity and installation path constants.
const (
	// LaunchdLabel is the LaunchAgent Label and the base name of the plist file.
	LaunchdLabel = "app.foxterm.foxeditor.agent"
	// LaunchdPlistRel is the plist path relative to the user's home directory.
	LaunchdPlistRel = "Library/LaunchAgents/app.foxterm.foxeditor.agent.plist"
	// legacyLaunchdLabel and legacyLaunchdPlistRel identify the pre-release
	// label that was replaced by LaunchdLabel. Install/uninstall remove the
	// legacy job so an upgraded machine cannot end up with two agents.
	legacyLaunchdLabel    = "app.foxterm.agent"
	legacyLaunchdPlistRel = "Library/LaunchAgents/app.foxterm.agent.plist"
	// SystemdUnitPath is the Linux system service file path.
	SystemdUnitPath = "/etc/systemd/system/foxeditor-agent.service"
	// SystemdUnitName is the unit name used by systemctl.
	SystemdUnitName = "foxeditor-agent.service"
)

// Status describes whether the service is installed and running.
type Status struct {
	Platform  string `json:"platform"`
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	Path      string `json:"path"`
	Detail    string `json:"detail"`
}

// Manager wraps the service management context for a host.
type Manager struct {
	GOOS       string
	Executable string
	Home       string
	User       string
	Group      string
	UID        string
	GID        string
}

// identity describes the account the service runs as.
type identity struct {
	username string
	group    string
	home     string
	uid      string
	gid      string
}

// resolveIdentity selects the service run account. When invoked as root via
// sudo on Linux, the service should run under the SUDO_USER account; otherwise
// the current account is used.
func resolveIdentity() (identity, error) {
	username := ""
	if os.Geteuid() == 0 {
		if sudoUser := strings.TrimSpace(os.Getenv("SUDO_USER")); sudoUser != "" && sudoUser != "root" {
			username = sudoUser
		}
	}
	var account *user.User
	var err error
	if username != "" {
		account, err = user.Lookup(username)
	} else {
		account, err = user.Current()
	}
	if err != nil {
		return identity{}, fmt.Errorf("cannot determine service account: %w", err)
	}
	groupName := account.Gid
	if group, lookupErr := user.LookupGroupId(account.Gid); lookupErr == nil && group.Name != "" {
		groupName = group.Name
	}
	home := account.HomeDir
	if home == "" {
		home = shellenv.Home()
	}
	return identity{
		username: account.Username,
		group:    groupName,
		home:     home,
		uid:      account.Uid,
		gid:      account.Gid,
	}, nil
}

// Current creates a service manager from the current executable and account.
func Current() (*Manager, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("cannot determine current executable path: %w", err)
	}
	executable = StableExecutablePath(executable)
	account, err := resolveIdentity()
	if err != nil {
		return nil, err
	}
	return &Manager{
		GOOS:       runtime.GOOS,
		Executable: executable,
		Home:       account.home,
		User:       account.username,
		Group:      account.group,
		UID:        account.uid,
		GID:        account.gid,
	}, nil
}

// StableExecutablePath returns a path that remains valid across package-manager
// upgrades. Homebrew Cellar paths are mapped back to the version-independent
// opt symlink; other executables keep the symlink-resolved path.
func StableExecutablePath(executable string) string {
	resolved := executable
	if eval, err := filepath.EvalSymlinks(executable); err == nil {
		resolved = eval
	}
	if opt, ok := homebrewOptPath(resolved); ok {
		return opt
	}
	return resolved
}

// homebrewOptPath maps <prefix>/Cellar/foxeditor-agent/<version>/<rest> to the
// stable <prefix>/opt/foxeditor-agent/<rest> symlink when it resolves to the
// same file.
func homebrewOptPath(resolved string) (string, bool) {
	if !filepath.IsAbs(resolved) {
		return "", false
	}
	parts := strings.Split(filepath.ToSlash(resolved), "/")
	for i := 0; i+3 < len(parts); i++ {
		if parts[i] != "Cellar" || parts[i+1] != "foxeditor-agent" {
			continue
		}
		rest := parts[i+3:]
		if len(rest) == 0 {
			continue
		}
		candidateParts := append([]string{}, parts[:i]...)
		candidateParts = append(candidateParts, "opt", "foxeditor-agent")
		candidateParts = append(candidateParts, rest...)
		candidate := filepath.FromSlash(strings.Join(candidateParts, "/"))
		candidateResolved, err := filepath.EvalSymlinks(candidate)
		if err != nil || candidateResolved != resolved {
			continue
		}
		return candidate, true
	}
	return "", false
}

// Install installs and starts the system service, returning the service file path.
func (m *Manager) Install() (string, error) {
	switch m.GOOS {
	case "darwin":
		return m.installLaunchd()
	case "linux":
		return m.installSystemd()
	default:
		return "", fmt.Errorf("unsupported operating system: %s", m.GOOS)
	}
}

// Restart rewrites the service definition from the current executable and
// restarts the service. Rewriting migrates old versioned Homebrew paths to the
// stable opt path and refreshes the auto-restart flag.
func (m *Manager) Restart() (string, error) {
	status, err := m.Status()
	if err != nil {
		return "", err
	}
	if !status.Installed {
		return "", errors.New("service is not installed; run `foxeditor-agent service install` first")
	}
	return m.Install()
}

// Uninstall stops and removes the system service. It is idempotent and returns
// nil when the service is not installed.
func (m *Manager) Uninstall() error {
	switch m.GOOS {
	case "darwin":
		return m.uninstallLaunchd()
	case "linux":
		return m.uninstallSystemd()
	default:
		return fmt.Errorf("unsupported operating system: %s", m.GOOS)
	}
}

// Status queries the service status. Not being installed is not treated as an error.
func (m *Manager) Status() (Status, error) {
	switch m.GOOS {
	case "darwin":
		return m.statusLaunchd(), nil
	case "linux":
		return m.statusSystemd(), nil
	default:
		return Status{}, fmt.Errorf("unsupported operating system: %s", m.GOOS)
	}
}

// launchdPlistPath returns the plist path of the current user's LaunchAgent.
func (m *Manager) launchdPlistPath() string {
	return filepath.Join(m.Home, filepath.FromSlash(LaunchdPlistRel))
}

// launchdDomain returns the current GUI domain.
func (m *Manager) launchdDomain() string {
	return "gui/" + m.UID
}

// installLaunchd writes the plist and loads it via launchctl bootstrap.
func (m *Manager) installLaunchd() (string, error) {
	if os.Geteuid() == 0 {
		return "", errors.New("the macOS service must be installed by the desktop login user; do not use sudo")
	}
	launchctl, err := exec.LookPath("launchctl")
	if err != nil {
		return "", fmt.Errorf("launchctl not found: %w", err)
	}
	logDir := filepath.Join(m.Home, ".foxeditor", "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return "", fmt.Errorf("failed to create service log directory: %w", err)
	}
	plistPath := m.launchdPlistPath()
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		return "", fmt.Errorf("failed to create LaunchAgents directory: %w", err)
	}
	content := buildLaunchdPlist(m.Executable, m.Home)
	if err := writeManagedFile(plistPath, []byte(content), 0o644); err != nil {
		return "", fmt.Errorf("failed to write LaunchAgent plist: %w", err)
	}

	domain := m.launchdDomain()
	// Retire the legacy label before loading the new agent.
	if err := m.removeLegacyLaunchd(launchctl, domain); err != nil {
		return plistPath, err
	}
	// A bootout failure usually means the service was not loaded before; ignore
	// it and continue with bootstrap.
	_, _ = runServiceCommand(launchctl, "bootout", domain+"/"+LaunchdLabel)
	time.Sleep(120 * time.Millisecond)
	if _, bootstrapErr := runServiceCommand(launchctl, "bootstrap", domain, plistPath); bootstrapErr != nil {
		// Some systems need more time to release the old job after bootout, so retry once.
		time.Sleep(250 * time.Millisecond)
		if _, retryErr := runServiceCommand(launchctl, "bootstrap", domain, plistPath); retryErr != nil {
			return plistPath, fmt.Errorf("launchctl bootstrap failed: %w", bootstrapErr)
		}
	}
	return plistPath, nil
}

// uninstallLaunchd unloads the LaunchAgent and removes the plist. Log files are
// kept for diagnostics.
func (m *Manager) uninstallLaunchd() error {
	if os.Geteuid() == 0 {
		return errors.New("the macOS service must be uninstalled by the desktop login user; do not use sudo")
	}
	plistPath := m.launchdPlistPath()
	if launchctl, err := exec.LookPath("launchctl"); err == nil {
		_, _ = runServiceCommand(launchctl, "bootout", m.launchdDomain()+"/"+LaunchdLabel)
		_, _ = runServiceCommand(launchctl, "bootout", m.launchdDomain()+"/"+legacyLaunchdLabel)
	}
	if err := os.Remove(plistPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to remove LaunchAgent plist: %w", err)
	}
	legacyPath := filepath.Join(m.Home, filepath.FromSlash(legacyLaunchdPlistRel))
	if err := os.Remove(legacyPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to remove legacy LaunchAgent plist: %w", err)
	}
	return nil
}

// removeLegacyLaunchd unloads the pre-release label and deletes its plist.
// Failures to bootout are ignored because the old job may never have been loaded.
func (m *Manager) removeLegacyLaunchd(launchctl, domain string) error {
	_, _ = runServiceCommand(launchctl, "bootout", domain+"/"+legacyLaunchdLabel)
	legacyPath := filepath.Join(m.Home, filepath.FromSlash(legacyLaunchdPlistRel))
	if err := os.Remove(legacyPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to remove legacy LaunchAgent plist: %w", err)
	}
	return nil
}

// statusLaunchd determines the status from the plist and launchctl print.
func (m *Manager) statusLaunchd() Status {
	plistPath := m.launchdPlistPath()
	status := Status{Platform: m.GOOS, Path: plistPath}
	if _, err := os.Stat(plistPath); err == nil {
		status.Installed = true
	} else {
		status.Detail = "not installed"
		return status
	}
	launchctl, err := exec.LookPath("launchctl")
	if err != nil {
		status.Detail = "launchctl not found: " + err.Error()
		return status
	}
	output, err := runServiceCommand(launchctl, "print", m.launchdDomain()+"/"+LaunchdLabel)
	if err != nil {
		status.Detail = "installed but not loaded"
		return status
	}
	status.Running = strings.Contains(output, "state = running")
	if state := extractStateLine(output); state != "" {
		status.Detail = state
	} else {
		status.Detail = "loaded"
	}
	return status
}

// extractStateLine extracts the state line from launchctl print output.
func extractStateLine(output string) string {
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "state =") {
			return line
		}
	}
	return ""
}

// buildLaunchdPlist generates the LaunchAgent XML plist. All paths are XML-escaped.
func buildLaunchdPlist(executable, home string) string {
	logDir := filepath.Join(home, ".foxeditor", "logs")
	stdoutPath := filepath.Join(logDir, "agent.out.log")
	stderrPath := filepath.Join(logDir, "agent.err.log")
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString(`<plist version="1.0">` + "\n")
	b.WriteString("<dict>\n")
	b.WriteString("  <key>Label</key>\n  <string>" + xmlEscape(LaunchdLabel) + "</string>\n")
	b.WriteString("  <key>ProgramArguments</key>\n  <array>\n")
	b.WriteString("    <string>" + xmlEscape(executable) + "</string>\n")
	b.WriteString("    <string>start</string>\n")
	b.WriteString("    <string>--auto-restart</string>\n")
	b.WriteString("  </array>\n")
	b.WriteString("  <key>RunAtLoad</key>\n  <true/>\n")
	b.WriteString("  <key>KeepAlive</key>\n  <true/>\n")
	b.WriteString("  <key>ProcessType</key>\n  <string>Background</string>\n")
	b.WriteString("  <key>ThrottleInterval</key>\n  <integer>10</integer>\n")
	b.WriteString("  <key>StandardOutPath</key>\n  <string>" + xmlEscape(stdoutPath) + "</string>\n")
	b.WriteString("  <key>StandardErrorPath</key>\n  <string>" + xmlEscape(stderrPath) + "</string>\n")
	b.WriteString("  <key>EnvironmentVariables</key>\n  <dict>\n")
	b.WriteString("    <key>HOME</key>\n    <string>" + xmlEscape(home) + "</string>\n")
	b.WriteString("  </dict>\n")
	b.WriteString("</dict>\n</plist>\n")
	return b.String()
}

// xmlEscape escapes an XML text node.
func xmlEscape(value string) string {
	var buffer bytes.Buffer
	_ = xml.EscapeText(&buffer, []byte(value))
	return buffer.String()
}

// installSystemd writes the unit file, enables it and restarts it. Non-root
// calls fail immediately.
func (m *Manager) installSystemd() (string, error) {
	if os.Geteuid() != 0 {
		return "", fmt.Errorf("the Linux system service requires root; run: sudo %q service install", m.Executable)
	}
	systemctl, err := exec.LookPath("systemctl")
	if err != nil {
		return "", fmt.Errorf("systemctl not found: %w", err)
	}
	unit := buildSystemdUnit(m.Executable, m.Home, m.User, m.Group)
	if err := os.MkdirAll(filepath.Dir(SystemdUnitPath), 0o755); err != nil {
		return "", fmt.Errorf("failed to create systemd directory: %w", err)
	}
	if err := writeManagedFile(SystemdUnitPath, []byte(unit), 0o644); err != nil {
		return "", fmt.Errorf("failed to write systemd unit: %w", err)
	}
	cleanup := func() {
		_ = os.Remove(SystemdUnitPath)
		_, _ = runServiceCommand(systemctl, "daemon-reload")
	}
	if _, err := runServiceCommand(systemctl, "daemon-reload"); err != nil {
		cleanup()
		return "", fmt.Errorf("systemctl daemon-reload failed: %w", err)
	}
	if _, err := runServiceCommand(systemctl, "enable", SystemdUnitName); err != nil {
		cleanup()
		return "", fmt.Errorf("systemctl enable failed: %w", err)
	}
	// enable alone does not restart a unit that is already active, so a
	// reinstall after an upgrade would leave the old binary running.
	if _, err := runServiceCommand(systemctl, "restart", SystemdUnitName); err != nil {
		cleanup()
		return "", fmt.Errorf("systemctl restart failed: %w", err)
	}
	return SystemdUnitPath, nil
}

// uninstallSystemd stops, disables, and removes the unit file. Operations are
// idempotent.
func (m *Manager) uninstallSystemd() error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("the Linux system service requires root; run: sudo %q service uninstall", m.Executable)
	}
	systemctl, err := exec.LookPath("systemctl")
	if err != nil {
		return fmt.Errorf("systemctl not found: %w", err)
	}
	// Even if the service is not currently loaded, a disable --now failure does
	// not prevent removing the unit file afterwards.
	_, _ = runServiceCommand(systemctl, "disable", "--now", SystemdUnitName)
	if removeErr := os.Remove(SystemdUnitPath); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
		return fmt.Errorf("failed to remove systemd unit: %w", removeErr)
	}
	_, _ = runServiceCommand(systemctl, "daemon-reload")
	_, _ = runServiceCommand(systemctl, "reset-failed", SystemdUnitName)
	return nil
}

// statusSystemd queries the unit file and ActiveState.
func (m *Manager) statusSystemd() Status {
	status := Status{Platform: m.GOOS, Path: SystemdUnitPath}
	if _, err := os.Stat(SystemdUnitPath); err == nil {
		status.Installed = true
	} else {
		status.Detail = "not installed"
		return status
	}
	systemctl, err := exec.LookPath("systemctl")
	if err != nil {
		status.Detail = "systemctl not found: " + err.Error()
		return status
	}
	output, err := runServiceCommand(systemctl, "is-active", SystemdUnitName)
	state := strings.TrimSpace(output)
	if err != nil && state == "" {
		state = "unknown"
	}
	status.Running = state == "active"
	status.Detail = "state: " + state
	return status
}

// buildSystemdUnit generates the systemd unit. When account information is
// non-empty, User/Group are written, and Environment=HOME=... ensures the
// ~/.foxeditor configuration path is correct.
func buildSystemdUnit(executable, home, username, group string) string {
	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=FoxEditor Local Agent\n")
	b.WriteString("Documentation=https://github.com/foxterm/foxeditor-agent\n")
	b.WriteString("After=network-online.target\n")
	b.WriteString("Wants=network-online.target\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("Type=simple\n")
	if username != "" {
		b.WriteString("User=" + systemdPlain(username) + "\n")
	}
	if group != "" {
		b.WriteString("Group=" + systemdPlain(group) + "\n")
	}
	if home != "" {
		b.WriteString("Environment=\"HOME=" + systemdValue(home) + "\"\n")
	}
	b.WriteString("ExecStart=" + systemdExecArgument(executable) + " start --auto-restart\n")
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=3\n")
	b.WriteString("LimitNOFILE=65536\n\n")
	b.WriteString("[Install]\n")
	b.WriteString("WantedBy=multi-user.target\n")
	return b.String()
}

// systemdPlain escapes a systemd field value that is not parsed through quotes.
func systemdPlain(value string) string {
	value = strings.ReplaceAll(value, "%", "%%")
	value = strings.ReplaceAll(value, "\n", "")
	value = strings.ReplaceAll(value, "\r", "")
	return value
}

// systemdValue escapes a systemd value inside double quotes.
func systemdValue(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	value = strings.ReplaceAll(value, "%", "%%")
	value = strings.ReplaceAll(value, "\n", "")
	value = strings.ReplaceAll(value, "\r", "")
	return value
}

// systemdExecArgument applies quote and specifier escaping to a single ExecStart argument.
func systemdExecArgument(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	value = strings.ReplaceAll(value, "$", "$$")
	value = strings.ReplaceAll(value, "%", "%%")
	return `"` + value + `"`
}

// writeManagedFile atomically writes a service file with the fixed permission perm.
func writeManagedFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".foxeditor-service-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return os.Chmod(path, perm)
}

// runServiceCommand runs launchctl/systemctl with a 20-second timeout and returns
// the combined output.
func runServiceCommand(path string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, path, args...)
	output, err := command.CombinedOutput()
	text := strings.TrimSpace(string(output))
	if err != nil {
		if ctx.Err() != nil {
			return text, fmt.Errorf("command timed out: %s %s", filepath.Base(path), strings.Join(args, " "))
		}
		if text != "" {
			return text, fmt.Errorf("%s %s failed: %w (%s)", filepath.Base(path), strings.Join(args, " "), err, text)
		}
		return text, fmt.Errorf("%s %s failed: %w", filepath.Base(path), strings.Join(args, " "), err)
	}
	return text, nil
}
