package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/foxterm/foxeditor-agent/internal/config"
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
// restart notice to stderr.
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
	if !strings.Contains(stderr.String(), "restarted") {
		t.Fatalf("token --rotate should print a restart notice to stderr: %q", stderr.String())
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
	if !strings.Contains(stdout.String(), "foxeditor-agent") || !strings.Contains(stdout.String(), "service install|uninstall|status") {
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
