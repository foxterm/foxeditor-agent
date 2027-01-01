package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foxterm/foxeditor-agent/internal/config"
	"github.com/foxterm/foxeditor-agent/internal/lsp"
)

// TestTokenCommandOutput verifies the token command's output fields, URI, and
// permissions of the config generated on first run.
func TestTokenCommandOutput(t *testing.T) {
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"token"}, &stdout, &stderr); code != 0 {
		t.Fatalf("token command should succeed, exit=%d stderr=%s", code, stderr.String())
	}
	output := stdout.String()
	for _, prefix := range []string{"Host: 127.0.0.1\n", "Port: 58920\n", "Token: fxe_", "URI: foxeditor://connect?host=127.0.0.1&port=58920&token=fxe_"} {
		if !strings.Contains(output, prefix) {
			t.Fatalf("token output is missing %q:\n%s", prefix, output)
		}
	}
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) != 4 {
		t.Fatalf("token output should have 4 lines, got %d:\n%s", len(lines), output)
	}
	token := strings.TrimPrefix(lines[2], "Token: ")
	if len(token) != len(config.TokenPrefix)+config.TokenBytes*2 {
		t.Fatalf("wrong token length: %d", len(token))
	}
	if !strings.HasSuffix(lines[3], "&token="+token) {
		t.Fatalf("token in URI does not match output: %s", lines[3])
	}
	info, err := os.Stat(home + "/" + config.ConfigFileName)
	if err != nil {
		t.Fatalf("config file was not generated: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config file permissions should be 0600, got %o", info.Mode().Perm())
	}
}

// TestTokenRotate verifies that --rotate generates a new token and prints a
// reload notice to stderr.
func TestTokenRotate(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	var first, second, stderr bytes.Buffer
	if code := run([]string{"token"}, &first, &stderr); code != 0 {
		t.Fatalf("initial token failed: %d %s", code, stderr.String())
	}
	tokenBefore := extractToken(first.String())
	stderr.Reset()
	if code := run([]string{"token", "--rotate"}, &second, &stderr); code != 0 {
		t.Fatalf("token --rotate failed: %d %s", code, stderr.String())
	}
	tokenAfter := extractToken(second.String())
	if tokenBefore == "" || tokenAfter == "" || tokenBefore == tokenAfter {
		t.Fatalf("token rotation had no effect: before=%q after=%q", tokenBefore, tokenAfter)
	}
	if !strings.Contains(stderr.String(), "reloads") {
		t.Fatalf("token --rotate should print a reload notice to stderr: %q", stderr.String())
	}
}

func extractToken(output string) string {
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(line, "Token: ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "Token: "))
		}
	}
	return ""
}

// TestHelpAndUnknownCommand verifies the exit codes for help and unknown
// commands.
func TestHelpAndUnknownCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("help should return 0")
	}
	if !strings.Contains(stdout.String(), "foxeditor-agent") || !strings.Contains(stdout.String(), "service install|restart|uninstall|status") {
		t.Fatalf("help output is incomplete:\n%s", stdout.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"unknown-command"}, &stdout, &stderr); code != 2 {
		t.Fatalf("unknown command should return 2, got %d", code)
	}
	if !strings.Contains(stderr.String(), "unknown command") {
		t.Fatalf("unknown command should print an error: %q", stderr.String())
	}
}

// TestConnectionURI verifies that IPv6 hosts and tokens are escaped correctly.
func TestConnectionURI(t *testing.T) {
	uri := connectionURI(&config.Config{Host: "::1", Port: 58920, Token: "fxe_abc"})
	if uri != "foxeditor://connect?host=%3A%3A1&port=58920&token=fxe_abc" {
		t.Fatalf("IPv6 URI escaping is wrong: %s", uri)
	}
}

// TestLSPUsageListsEveryLanguage keeps the CLI help in sync with the LSP
// registry, so newly registered servers are discoverable from the command line.
func TestLSPUsageListsEveryLanguage(t *testing.T) {
	var output bytes.Buffer
	printLSPUsage(&output)
	usage := output.String()
	for _, def := range lsp.Definitions() {
		if !strings.Contains(usage, def.ID) {
			t.Fatalf("lsp help is missing language %q:\n%s", def.ID, usage)
		}
	}
}

// TestRunServiceWithSudoUsesAbsolutePath verifies that Linux service
// elevation passes the absolute executable path to sudo, so sudo's PATH reset
// cannot hide a user-local foxeditor-agent install.
func TestRunServiceWithSudoUsesAbsolutePath(t *testing.T) {
	binDir := t.TempDir()
	sudoPath := filepath.Join(binDir, "sudo")
	if err := os.WriteFile(sudoPath, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0o755); err != nil {
		t.Fatalf("write fake sudo: %v", err)
	}
	t.Setenv("PATH", binDir)
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	var stdout, stderr bytes.Buffer
	if code := runServiceWithSudo([]string{"install"}, &stdout, &stderr); code != 0 {
		t.Fatalf("runServiceWithSudo exit=%d stderr=%q", code, stderr.String())
	}
	args := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(args) != 4 || args[0] != "--" || args[1] != executable || args[2] != "service" || args[3] != "install" {
		t.Fatalf("unexpected sudo arguments: %q", args)
	}
}

// TestRunServiceElevatesLinuxServiceActions verifies that non-root Linux
// install, restart and uninstall commands actually take the sudo elevation branch.
func TestRunServiceElevatesLinuxServiceActions(t *testing.T) {
	for _, action := range []string{"install", "restart", "uninstall"} {
		t.Run(action, func(t *testing.T) {
			called := false
			elevate := func(got []string, _, _ io.Writer) int {
				called = true
				if len(got) != 1 || got[0] != action {
					t.Fatalf("elevate args = %v, want [%s]", got, action)
				}
				return 0
			}
			var stdout, stderr bytes.Buffer
			if code := runServicePlatform([]string{action}, &stdout, &stderr, "linux", 1000, elevate); code != 0 {
				t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
			}
			if !called {
				t.Fatalf("Linux %s did not use the sudo elevation branch", action)
			}
		})
	}
}
