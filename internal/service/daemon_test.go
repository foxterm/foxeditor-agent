package service

import (
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestLaunchdServiceIdentity pins the public LaunchAgent identity.
func TestLaunchdServiceIdentity(t *testing.T) {
	if LaunchdLabel != "app.foxterm.foxeditor.agent" {
		t.Fatalf("unexpected LaunchAgent label: %q", LaunchdLabel)
	}
	if LaunchdPlistRel != "Library/LaunchAgents/app.foxterm.foxeditor.agent.plist" {
		t.Fatalf("unexpected LaunchAgent plist path: %q", LaunchdPlistRel)
	}
	if legacyLaunchdLabel != "app.foxterm.agent" {
		t.Fatalf("unexpected legacy LaunchAgent label: %q", legacyLaunchdLabel)
	}
}

// TestBuildLaunchdPlist verifies the plist label, program arguments, log paths,
// and XML escaping.
func TestBuildLaunchdPlist(t *testing.T) {
	executable := "/Applications/Fox Editor & Tools/foxeditor-agent"
	home := "/Users/fox user"
	plist := buildLaunchdPlist(executable, home)
	checks := []string{
		"<string>" + LaunchdLabel + "</string>",
		"<string>/Applications/Fox Editor &amp; Tools/foxeditor-agent</string>",
		"<string>start</string>",
		"<key>RunAtLoad</key>",
		"<key>KeepAlive</key>",
		"<string>/Users/fox user/.foxeditor/logs/agent.out.log</string>",
		"<string>/Users/fox user/.foxeditor/logs/agent.err.log</string>",
		"<key>HOME</key>",
	}
	for _, want := range checks {
		if !strings.Contains(plist, want) {
			t.Fatalf("plist missing %q:\n%s", want, plist)
		}
	}
	// The XML structure must be decodable.
	var decoded any
	if err := xml.Unmarshal([]byte(plist), &decoded); err != nil {
		// encoding/xml does not fetch external DTDs, so no error should occur.
		t.Fatalf("failed to decode plist XML: %v", err)
	}
	// On macOS, additionally validate the plist syntax with the system plutil.
	if runtime.GOOS == "darwin" {
		if plutil, err := exec.LookPath("plutil"); err == nil {
			path := filepath.Join(t.TempDir(), "agent.plist")
			if err := os.WriteFile(path, []byte(plist), 0o600); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}
			output, lintErr := exec.Command(plutil, "-lint", path).CombinedOutput()
			if lintErr != nil {
				t.Fatalf("plutil -lint failed: %v (%s)", lintErr, output)
			}
		}
	}
}

// TestBuildSystemdUnit verifies the systemd unit's user, HOME, and ExecStart quoting.
func TestBuildSystemdUnit(t *testing.T) {
	unit := buildSystemdUnit("/opt/Fox Editor/foxeditor-agent", "/home/alice", "alice", "alice")
	checks := []string{
		"[Unit]",
		"Description=FoxEditor Remote Agent",
		"Documentation=https://github.com/foxterm/foxeditor-agent",
		"After=network-online.target",
		"[Service]",
		"Type=simple",
		"User=alice",
		"Group=alice",
		`Environment="HOME=/home/alice"`,
		`ExecStart="/opt/Fox Editor/foxeditor-agent" start`,
		"Restart=on-failure",
		"WantedBy=multi-user.target",
	}
	for _, want := range checks {
		if !strings.Contains(unit, want) {
			t.Fatalf("unit missing %q:\n%s", want, unit)
		}
	}
	// Specifier and variable characters must be escaped.
	unit = buildSystemdUnit(`/opt/100%/agent$bin "quoted"`, `/home/a"b`, "alice", "staff")
	if !strings.Contains(unit, `ExecStart="/opt/100%%/agent$$bin \"quoted\"" start`) {
		t.Fatalf("wrong ExecStart escaping:\n%s", unit)
	}
	if !strings.Contains(unit, `Environment="HOME=/home/a\"b"`) {
		t.Fatalf("wrong Environment escaping:\n%s", unit)
	}
}

// TestStatusNotInstalled verifies that querying the not-installed status with an
// empty home directory does not depend on system tools.
func TestStatusNotInstalled(t *testing.T) {
	manager := &Manager{GOOS: "darwin", Home: t.TempDir()}
	status := manager.statusLaunchd()
	if status.Installed || status.Running {
		t.Fatalf("empty home directory must not report installed: %+v", status)
	}
	if status.Path != filepath.Join(manager.Home, filepath.FromSlash(LaunchdPlistRel)) {
		t.Fatalf("wrong plist path: %s", status.Path)
	}
}

// TestUnsupportedOS verifies that an unsupported OS returns an error.
func TestUnsupportedOS(t *testing.T) {
	manager := &Manager{GOOS: "plan9", Executable: "/bin/agent", Home: "/tmp"}
	if _, err := manager.Install(); err == nil {
		t.Fatalf("install on an unsupported OS should fail")
	}
	if err := manager.Uninstall(); err == nil {
		t.Fatalf("uninstall on an unsupported OS should fail")
	}
	if _, err := manager.Status(); err == nil {
		t.Fatalf("status on an unsupported OS should fail")
	}
}
