package agent

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain isolates HOME and the login shell so tests that create terminals or
// tasks never read or modify the real user environment.
func TestMain(m *testing.M) {
	originalPath := os.Getenv("PATH")
	tempHome, err := os.MkdirTemp("", "foxeditor-agent-client-home-*")
	if err != nil {
		panic(err)
	}
	fakeShell := filepath.Join(tempHome, "fake-shell")
	script := "#!/bin/sh\nprintf '__FOXEDITOR_PATH_BEGIN__%s__FOXEDITOR_PATH_END__' \"$FAKE_LOGIN_PATH\"\n"
	if err := os.WriteFile(fakeShell, []byte(script), 0o755); err != nil {
		panic(err)
	}
	_ = os.Setenv("HOME", tempHome)
	_ = os.Setenv("SHELL", fakeShell)
	_ = os.Setenv("FAKE_LOGIN_PATH", originalPath)
	code := m.Run()
	_ = os.RemoveAll(tempHome)
	os.Exit(code)
}
