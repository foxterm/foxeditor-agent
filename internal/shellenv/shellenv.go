// Package shellenv discovers the user's login shell, resolves its full PATH,
// and provides executable lookup and environment variable merging helpers.
// Language servers, the task runner, and doctor all rely on this logic, so it
// can find tools installed by nvm, Homebrew, asdf, and similar managers even in
// sparse environments such as launchd/systemd.
package shellenv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	pathBeginMarker = "__FOXEDITOR_PATH_BEGIN__"
	pathEndMarker   = "__FOXEDITOR_PATH_END__"
	loginQueryWait  = 5 * time.Second
)

// Info describes the current shell environment. A non-empty Error means the full
// PATH could not be obtained from the login shell; in that case PATH falls back
// to the daemon's own PATH.
type Info struct {
	Shell     string `json:"shell"`
	ShellName string `json:"shellName"`
	LoginPath string `json:"loginPath"`
	Error     string `json:"error,omitempty"`
}

// Home returns the current user's home directory. Compared with os.UserHomeDir,
// it additionally checks HOME, which is more reliable in some minimal runtime
// environments.
func Home() string {
	if home := strings.TrimSpace(os.Getenv("HOME")); home != "" {
		return home
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home
	}
	return "/"
}

// CurrentShell uses, in order, the SHELL environment variable, the system
// account database, and /bin/sh as a fallback.
func CurrentShell() string {
	if shell := strings.TrimSpace(os.Getenv("SHELL")); shell != "" && IsExecutable(shell) {
		return shell
	}
	if shell := accountShell(); shell != "" && IsExecutable(shell) {
		return shell
	}
	for _, candidate := range []string{"/bin/zsh", "/bin/bash", "/bin/sh"} {
		if IsExecutable(candidate) {
			return candidate
		}
	}
	return "/bin/sh"
}

// accountShell queries the login shell from the system account database. It
// uses dscl on macOS and getent on Linux; it returns an empty string when those
// commands are unavailable.
func accountShell() string {
	current, err := user.Current()
	if err != nil || current.Username == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	switch runtime.GOOS {
	case "darwin":
		out, cmdErr := exec.CommandContext(ctx, "dscl", ".", "-read", "/Users/"+current.Username, "UserShell").Output()
		if cmdErr != nil {
			return ""
		}
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "UserShell:") {
				return strings.TrimSpace(strings.TrimPrefix(line, "UserShell:"))
			}
		}
	case "linux":
		out, cmdErr := exec.CommandContext(ctx, "getent", "passwd", current.Username).Output()
		if cmdErr != nil {
			return ""
		}
		parts := strings.Split(strings.TrimSpace(string(out)), ":")
		if len(parts) >= 7 {
			return parts[6]
		}
	}
	return ""
}

// pathQueryCommand constructs the command that retrieves PATH in a login,
// interactive shell. fish's PATH is a list variable and needs string join;
// POSIX shells expand "$PATH" directly.
func pathQueryCommand(shell string) string {
	if filepath.Base(shell) == "fish" {
		return "printf '" + pathBeginMarker + "%s" + pathEndMarker + "' (string join : $PATH)"
	}
	return "printf '" + pathBeginMarker + "%s" + pathEndMarker + "' \"$PATH\""
}

// shellQueryArgs returns the arguments needed to execute a single command. All
// target shells (bash, zsh, fish, sh/dash) support the combined -ilc: login,
// interactive, execute command.
func shellQueryArgs(shell, command string) []string {
	return []string{"-ilc", command}
}

// LoginPath queries the full PATH in the user's login shell. It loads the
// shell's startup files, so it can cover paths that are only set in interactive
// configuration, such as nvm, Homebrew, asdf, and mise.
func LoginPath(ctx context.Context) (string, error) {
	shell := CurrentShell()
	if !IsExecutable(shell) {
		return "", fmt.Errorf("login shell is not executable: %s", shell)
	}
	queryCtx, cancel := context.WithTimeout(ctx, loginQueryWait)
	defer cancel()
	command := exec.CommandContext(queryCtx, shell, shellQueryArgs(shell, pathQueryCommand(shell))...)
	command.Stdin = nil
	var stdout bytes.Buffer
	command.Stdout = &stdout
	// Startup scripts may print prompts to stderr; discard it so it does not pollute PATH.
	command.Stderr = io.Discard
	// Mark the environment to prevent common shell plugins from auto-updating in
	// non-interactive scenarios as much as possible.
	command.Env = append(os.Environ(), "DISABLE_AUTO_UPDATE=true", "ZSH_DISABLE_COMPFIX=true")
	if err := command.Run(); err != nil {
		if errors.Is(queryCtx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("timed out querying login shell PATH (%s)", shell)
		}
		return "", fmt.Errorf("failed to query login shell PATH (%s): %w", shell, err)
	}
	pathValue, err := extractMarkedPath(stdout.String())
	if err != nil {
		return "", fmt.Errorf("failed to parse login shell PATH (%s): %w", shell, err)
	}
	return pathValue, nil
}

// extractMarkedPath extracts the PATH between the markers from the shell's
// stdout, tolerating arbitrary banner output printed before the markers.
func extractMarkedPath(output string) (string, error) {
	begin := strings.Index(output, pathBeginMarker)
	if begin < 0 {
		return "", errors.New("start marker missing from output")
	}
	rest := output[begin+len(pathBeginMarker):]
	end := strings.Index(rest, pathEndMarker)
	if end < 0 {
		return "", errors.New("end marker missing from output")
	}
	pathValue := strings.Trim(rest[:end], "\r\n")
	if pathValue == "" {
		return "", errors.New("PATH is empty")
	}
	return pathValue, nil
}

// Detect obtains the current shell information. A failed query is not returned
// as an error; instead, the reason is recorded in Error and the current process
// PATH is used as a fallback, so doctor can print complete diagnostics.
func Detect(ctx context.Context) Info {
	shell := CurrentShell()
	info := Info{Shell: shell, ShellName: filepath.Base(shell)}
	pathValue, err := LoginPath(ctx)
	if err != nil {
		info.Error = err.Error()
		info.LoginPath = os.Getenv("PATH")
		return info
	}
	info.LoginPath = pathValue
	return info
}

// PathCache caches one successful login PATH query to avoid launching an
// interactive shell for every request. Failed queries are not cached, so later
// calls can retry.
type PathCache struct {
	mu   sync.Mutex
	done bool
	path string
}

// Get returns the cached or newly queried login PATH.
func (c *PathCache) Get(ctx context.Context) (string, error) {
	c.mu.Lock()
	if c.done {
		pathValue := c.path
		c.mu.Unlock()
		return pathValue, nil
	}
	c.mu.Unlock()

	pathValue, err := LoginPath(ctx)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	if !c.done {
		c.path = pathValue
		c.done = true
	}
	result := c.path
	c.mu.Unlock()
	return result, nil
}

// IsExecutable reports whether the path is a regular executable file (following
// symbolic links).
func IsExecutable(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	return info.Mode().Perm()&0o111 != 0
}

// FindInPath looks up an executable in the given PATH string. Names containing a
// path separator are treated as direct paths. It does not use the current
// process PATH, so callers control where the lookup comes from.
func FindInPath(name, pathEnv string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", errors.New("executable name must not be empty")
	}
	if strings.ContainsRune(name, os.PathSeparator) {
		full, err := filepath.Abs(name)
		if err != nil {
			return "", err
		}
		full = filepath.Clean(full)
		if IsExecutable(full) {
			return full, nil
		}
		return "", fmt.Errorf("file is not executable: %s", full)
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, name)
		if IsExecutable(candidate) {
			absolute, err := filepath.Abs(candidate)
			if err != nil {
				return candidate, nil
			}
			return absolute, nil
		}
	}
	return "", fmt.Errorf("executable not found in PATH: %s", name)
}

// BuildEnv merges environment variables. pathPrefix entries are prepended to
// PATH in order; overrides take effect last, so callers can fully replace PATH
// via overrides["PATH"]. The result preserves a deterministic order.
func BuildEnv(base []string, overrides map[string]string, pathPrefix ...string) []string {
	env := append([]string(nil), base...)
	if len(pathPrefix) > 0 {
		current := ""
		for _, item := range env {
			if strings.HasPrefix(item, "PATH=") {
				current = strings.TrimPrefix(item, "PATH=")
				break
			}
		}
		merged := prependPath(pathPrefix, current)
		env = setEnv(env, "PATH", merged)
	}
	if len(overrides) > 0 {
		keys := make([]string, 0, len(overrides))
		for key := range overrides {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			env = setEnv(env, key, overrides[key])
		}
	}
	return env
}

// setEnv replaces an existing environment variable, or appends it otherwise.
func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	for i, item := range env {
		if strings.HasPrefix(item, prefix) {
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}

// prependPath deduplicates and merges PATH segments, preserving first-seen order.
func prependPath(prefix []string, current string) string {
	var parts []string
	seen := make(map[string]struct{})
	addList := func(value string) {
		for _, item := range filepath.SplitList(value) {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			if _, ok := seen[item]; ok {
				continue
			}
			seen[item] = struct{}{}
			parts = append(parts, item)
		}
	}
	for _, item := range prefix {
		addList(item)
	}
	addList(current)
	return strings.Join(parts, string(os.PathListSeparator))
}

// CommandArgs returns the arguments needed to execute a command string through
// the login shell. Both fish and POSIX shells support -lc, so no shell-type
// distinction is needed here; the command syntax is determined by the user's
// chosen shell.
func CommandArgs(shell, command string) []string {
	return []string{"-lc", command}
}

// ResolveShell resolves a shell name or path. An empty string uses the current
// user's login shell; a value containing a path separator is validated directly
// as a file. Returns an absolute path.
func ResolveShell(name, pathEnv string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return CurrentShell(), nil
	}
	expanded := name
	if strings.HasPrefix(expanded, "~/") {
		expanded = filepath.Join(Home(), expanded[2:])
	} else if expanded == "~" {
		expanded = Home()
	}
	full, err := FindInPath(expanded, pathEnv)
	if err != nil {
		return "", err
	}
	return full, nil
}

// EnhancedPath falls back to the current process PATH when the login PATH is
// unavailable, and prepends extra directories. It never returns an error and is
// only meant to help callers build a usable environment when the shell query fails.
func EnhancedPath(loginPath string, extra ...string) string {
	if strings.TrimSpace(loginPath) == "" {
		loginPath = os.Getenv("PATH")
	}
	return prependPath(extra, loginPath)
}
