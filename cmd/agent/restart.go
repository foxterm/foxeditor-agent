package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// executableWatchInterval is how often a service process checks whether the
// executable it was launched from has been replaced.
const executableWatchInterval = 2 * time.Second

// executableIdentity describes the file behind the watched executable path.
// The resolved path catches Homebrew symlink retargeting; os.SameFile catches
// an atomic replacement at the same path.
type executableIdentity struct {
	resolved string
	info     os.FileInfo
}

func readExecutableIdentity(path string) (executableIdentity, error) {
	info, err := os.Stat(path)
	if err != nil {
		return executableIdentity{}, err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		resolved = path
	}
	return executableIdentity{resolved: resolved, info: info}, nil
}

func (id executableIdentity) equal(other executableIdentity) bool {
	if id.info == nil || other.info == nil || id.resolved != other.resolved {
		return false
	}
	return os.SameFile(id.info, other.info)
}

// resolveExecutablePath returns the absolute path of argv[0] without resolving
// its final symlink, so service definitions and upgrade watchers keep using the
// stable path supplied by the package manager.
func resolveExecutablePath(arg0 string) (string, error) {
	path := strings.TrimSpace(arg0)
	if path == "" {
		return "", errors.New("empty executable path")
	}
	if !filepath.IsAbs(path) {
		if found, err := exec.LookPath(path); err == nil {
			path = found
		} else {
			exe, exeErr := os.Executable()
			if exeErr != nil {
				return "", fmt.Errorf("cannot resolve executable %q: %w", arg0, err)
			}
			path = exe
		}
	}
	return filepath.Abs(path)
}

// watchExecutable calls onChange once the file at path no longer refers to
// initial. It ignores transient stat failures while a package manager swaps
// files and returns when ctx is canceled or a change is reported.
func watchExecutable(
	ctx context.Context,
	path string,
	initial executableIdentity,
	interval time.Duration,
	onChange func(),
) {
	if interval <= 0 {
		interval = executableWatchInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			current, err := readExecutableIdentity(path)
			if err != nil {
				continue
			}
			if !initial.equal(current) {
				onChange()
				return
			}
		}
	}
}

// restartExecutable replaces the current process with the executable at path,
// preserving argv and environment. It only returns on error.
func restartExecutable(path string) error {
	args := append([]string(nil), os.Args...)
	if len(args) == 0 {
		args = []string{path}
	} else {
		args[0] = path
	}
	return syscall.Exec(path, args, os.Environ())
}
