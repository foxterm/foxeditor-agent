package shellenv

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestExtractMarkedPath verifies that PATH can be extracted from shell output
// that contains banner noise.
func TestExtractMarkedPath(t *testing.T) {
	output := "Welcome to your shell!\n" + pathBeginMarker + "/usr/local/bin:/usr/bin:/bin" + pathEndMarker + "\nprompt"
	pathValue, err := extractMarkedPath(output)
	if err != nil {
		t.Fatalf("extractMarkedPath: %v", err)
	}
	if pathValue != "/usr/local/bin:/usr/bin:/bin" {
		t.Fatalf("wrong PATH extraction: %q", pathValue)
	}
	if _, err := extractMarkedPath("no markers here"); err == nil {
		t.Fatalf("missing markers should return an error")
	}
}

// TestPathQueryCommandUsesFishSyntax verifies the query command difference
// between fish and POSIX shells.
func TestPathQueryCommandUsesFishSyntax(t *testing.T) {
	fish := pathQueryCommand("/opt/homebrew/bin/fish")
	if !strings.Contains(fish, "string join : $PATH") {
		t.Fatalf("wrong fish query command: %s", fish)
	}
	posix := pathQueryCommand("/bin/zsh")
	if !strings.Contains(posix, `"$PATH"`) || strings.Contains(posix, "string join") {
		t.Fatalf("wrong POSIX query command: %s", posix)
	}
}

// TestBuildEnvMergesPathAndOverrides verifies PATH prepending, environment
// overrides, and deduplication.
func TestBuildEnvMergesPathAndOverrides(t *testing.T) {
	base := []string{"PATH=/usr/bin:/bin", "HOME=/home/tester", "TERM=dumb"}
	env := BuildEnv(base, map[string]string{"TERM": "xterm-256color", "FOX_NEW": "1"}, "/managed/bin", "/usr/bin")
	expectedPrefix := "PATH=/managed/bin:/usr/bin:/bin"
	if !contains(env, expectedPrefix) {
		t.Fatalf("wrong PATH merge: %v", env)
	}
	if !contains(env, "TERM=xterm-256color") {
		t.Fatalf("environment override failed: %v", env)
	}
	if !contains(env, "FOX_NEW=1") {
		t.Fatalf("adding an environment variable failed: %v", env)
	}
	// PATH in overrides must have the final say.
	env = BuildEnv(base, map[string]string{"PATH": "/custom/bin"}, "/managed/bin")
	if !contains(env, "PATH=/custom/bin") {
		t.Fatalf("explicit PATH override failed: %v", env)
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// TestFindInPath verifies that only regular executable files are found.
func TestFindInPath(t *testing.T) {
	dir := t.TempDir()
	executable := filepath.Join(dir, "tool")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "not-executable"), []byte("x"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "a-directory"), 0o755); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	pathValue := strings.Join([]string{t.TempDir(), dir}, string(os.PathListSeparator))
	found, err := FindInPath("tool", pathValue)
	if err != nil || found != executable {
		t.Fatalf("FindInPath(tool) = %q, %v", found, err)
	}
	if _, err := FindInPath("not-executable", pathValue); err == nil {
		t.Fatalf("non-executable file must not be found")
	}
	if _, err := FindInPath("a-directory", pathValue); err == nil {
		t.Fatalf("a directory must not be found")
	}
	if found, err := FindInPath(executable, ""); err != nil || found != executable {
		t.Fatalf("direct path lookup failed: %q %v", found, err)
	}
}

// TestLoginPathWithFakeShell verifies the interactive login query flow using a
// fake shell.
func TestLoginPathWithFakeShell(t *testing.T) {
	dir := t.TempDir()
	queryOutput := filepath.Join(dir, "linux-x64", "darwin-arm64")
	fakeShell := filepath.Join(dir, "fake-shell")
	script := "#!/bin/sh\nprintf '__FOXEDITOR_PATH_BEGIN__%s__FOXEDITOR_PATH_END__' \"$FAKE_LOGIN_PATH\"\n"
	if err := os.WriteFile(fakeShell, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake shell: %v", err)
	}
	t.Setenv("SHELL", fakeShell)
	t.Setenv("FAKE_LOGIN_PATH", queryOutput)
	pathValue, err := LoginPath(context.Background())
	if err != nil {
		t.Fatalf("LoginPath: %v", err)
	}
	if pathValue != queryOutput {
		t.Fatalf("LoginPath returned %q, want %q", pathValue, queryOutput)
	}
	info := Detect(context.Background())
	if info.Error != "" || info.LoginPath != queryOutput || info.Shell != fakeShell {
		t.Fatalf("wrong Detect result: %+v", info)
	}
}

// TestCommandArgsAndResolveShell verifies shell command arguments and file
// resolution.
func TestCommandArgsAndResolveShell(t *testing.T) {
	args := CommandArgs("/bin/sh", "echo hi")
	if len(args) != 2 || args[0] != "-lc" || args[1] != "echo hi" {
		t.Fatalf("wrong CommandArgs: %#v", args)
	}
	shell, err := ResolveShell("/bin/sh", "")
	if err != nil || shell == "" {
		t.Fatalf("ResolveShell(/bin/sh): %q %v", shell, err)
	}
}
