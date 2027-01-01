package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestWatchExecutableDetectsReplacement verifies that an atomic binary
// replacement is noticed by the upgrade watcher.
func TestWatchExecutableDetectsReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "foxeditor-agent")
	if err := os.WriteFile(path, []byte("old"), 0o755); err != nil {
		t.Fatalf("write initial binary: %v", err)
	}
	initial, err := readExecutableIdentity(path)
	if err != nil {
		t.Fatalf("read initial identity: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	changed := make(chan struct{}, 1)
	go watchExecutable(ctx, path, initial, 5*time.Millisecond, func() {
		changed <- struct{}{}
	})

	replacement := filepath.Join(dir, "foxeditor-agent.new")
	if err := os.WriteFile(replacement, []byte("new"), 0o755); err != nil {
		t.Fatalf("write replacement binary: %v", err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatalf("replace binary: %v", err)
	}

	select {
	case <-changed:
	case <-time.After(2 * time.Second):
		t.Fatalf("watcher did not detect the replaced executable")
	}
}

// TestResolveExecutablePathKeepsSymlink verifies that the watcher keeps the
// stable path supplied by the package manager rather than its Cellar target.
func TestResolveExecutablePathKeepsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("binary"), 0o755); err != nil {
		t.Fatalf("write target: %v", err)
	}
	link := filepath.Join(dir, "foxeditor-agent")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	got, err := resolveExecutablePath(link)
	if err != nil {
		t.Fatalf("resolveExecutablePath: %v", err)
	}
	if got != link {
		t.Fatalf("resolveExecutablePath = %q, want %q", got, link)
	}
}
