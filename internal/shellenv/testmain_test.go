package shellenv

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain isolates HOME and the login shell so tests do not trigger the real
// user's shell startup files. Tests that need a custom PATH can override SHELL
// and FAKE_LOGIN_PATH again inside the case.
func TestMain(m *testing.M) {
	isolateTestEnvironment(m, "foxeditor-shellenv-home-*")
}

// isolateTestEnvironment creates a temporary HOME and fake login shell, and
// cleans them up after the tests finish.
func isolateTestEnvironment(m *testing.M, pattern string) {
	originalPath := os.Getenv("PATH")
	tempHome, err := os.MkdirTemp("", pattern)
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
