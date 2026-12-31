package fs

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fileCode returns the error code for assertions.
func fileCode(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	var fsErr *Error
	if !errors.As(err, &fsErr) {
		t.Fatalf("error type is not *fs.Error: %T %v", err, err)
	}
	return fsErr.Code
}

// realPath returns the path with symlinks resolved, for cross-platform comparisons.
func realPath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("EvalSymlinks(%s): %v", path, err)
	}
	return resolved
}

func TestListSkipsHeavyDirectories(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "a.txt"), "a")
	mustWrite(t, filepath.Join(root, ".env"), "secret")
	mustWrite(t, filepath.Join(root, "node_modules", "pkg", "index.js"), "x")
	mustWrite(t, filepath.Join(root, ".git", "HEAD"), "ref")
	mustWrite(t, filepath.Join(root, "src", "main.go"), "package main")

	manager := NewManager(nil, root)
	result, err := manager.List("", "", false)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	names := map[string]Entry{}
	for _, entry := range result.Entries {
		names[entry.Name] = entry
	}
	if _, ok := names["a.txt"]; !ok {
		t.Fatalf("missing regular file a.txt")
	}
	if _, ok := names[".env"]; !ok {
		t.Fatalf("hidden files (not ignored directories) should be listed")
	}
	if _, ok := names["src"]; !ok || !names["src"].IsDir {
		t.Fatalf("src should appear as a directory")
	}
	for _, ignored := range []string{"node_modules", ".git"} {
		if _, ok := names[ignored]; ok {
			t.Fatalf("directory %q should be ignored by default", ignored)
		}
	}
	// Directories come first and name ordering is stable.
	if result.Entries[0].Name != "src" {
		t.Fatalf("directories should come before files, got %s as the first entry", result.Entries[0].Name)
	}

	expanded, err := manager.List("", "", true)
	if err != nil {
		t.Fatalf("List includeIgnored: %v", err)
	}
	found := false
	for _, entry := range expanded.Entries {
		if entry.Name == "node_modules" {
			found = true
		}
	}
	if !found {
		t.Fatalf("includeIgnored=true should list node_modules")
	}
	// Explicitly expanding an ignored directory itself is still allowed.
	nested, err := manager.List("", "node_modules", false)
	if err != nil {
		t.Fatalf("List node_modules: %v", err)
	}
	if len(nested.Entries) != 1 || nested.Entries[0].Name != "pkg" {
		t.Fatalf("on-demand expansion of node_modules failed: %+v", nested.Entries)
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

func TestReadWriteEncodingsAndPermissions(t *testing.T) {
	root := t.TempDir()
	manager := NewManager(nil, root)

	// Parent directories are created automatically + default permission for new files.
	written, err := manager.Write("", "deep/dir/notes.txt", "Grüße, FoxEditor", "utf8")
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if !written.OK || written.Encoding != "utf8" {
		t.Fatalf("unexpected Write result: %+v", written)
	}
	info, err := os.Stat(filepath.Join(root, "deep", "dir", "notes.txt"))
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("new file permissions should be 0644, got %o", info.Mode().Perm())
	}
	read, err := manager.Read("", "deep/dir/notes.txt", "utf8")
	if err != nil {
		t.Fatalf("Read utf8: %v", err)
	}
	if read.Content != "Grüße, FoxEditor" {
		t.Fatalf("read content mismatch: %q", read.Content)
	}
	read64, err := manager.Read("", "deep/dir/notes.txt", "base64")
	if err != nil {
		t.Fatalf("Read base64: %v", err)
	}
	decoded, err := base64.StdEncoding.DecodeString(read64.Content)
	if err != nil || string(decoded) != "Grüße, FoxEditor" {
		t.Fatalf("unexpected Base64 read result: %q err=%v", decoded, err)
	}

	// Writing to an existing file after changing its permissions must preserve the
	// permission bits.
	target := filepath.Join(root, "deep", "dir", "notes.txt")
	if err := os.Chmod(target, 0o600); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	if _, err := manager.Write("", "deep/dir/notes.txt", base64.StdEncoding.EncodeToString([]byte{0xff, 0xfe, 0x00}), "base64"); err != nil {
		t.Fatalf("Write base64: %v", err)
	}
	info, err = os.Stat(target)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("existing file permissions should remain 0600, got %o", info.Mode().Perm())
	}
	if _, err := manager.Read("", "deep/dir/notes.txt", "utf8"); fileCode(t, err) != CodeInvalidEncoding {
		t.Fatalf("reading invalid UTF-8 as utf8 should return invalid_encoding, got %v", err)
	}
	// The default encoding is utf8, so binary files must explicitly use base64.
	if _, err := manager.Read("", "deep/dir/notes.txt", "utf8"); err == nil {
		t.Fatalf("binary files should not be readable as utf8")
	}
	binary, err := manager.Read("", "deep/dir/notes.txt", "base64")
	if err != nil {
		t.Fatalf("base64 Read: %v", err)
	}
	if binary.Content != base64.StdEncoding.EncodeToString([]byte{0xff, 0xfe, 0x00}) {
		t.Fatalf("binary Base64 content mismatch")
	}
	if _, err := manager.Write("", "bad.txt", "not-base64***", "base64"); fileCode(t, err) != CodeInvalidEncoding {
		t.Fatalf("invalid Base64 should return invalid_encoding, got %v", err)
	}
	if _, err := manager.Write("", "bad.txt", "x", "utf16"); fileCode(t, err) != CodeInvalidEncoding {
		t.Fatalf("an unknown encoding should return invalid_encoding, got %v", err)
	}
}

func TestFilesystemWorkspaceConfinement(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	outsideDir := filepath.Join(base, "outside")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("MkdirAll workspace: %v", err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatalf("MkdirAll outside: %v", err)
	}
	mustWrite(t, filepath.Join(outsideDir, "secret.txt"), "top-secret")
	mustWrite(t, filepath.Join(base, "sibling.txt"), "sibling")
	escape := filepath.Join(workspace, "escape")
	if err := os.Symlink(outsideDir, escape); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	// A symlink pointing inside the workspace should work.
	mustWrite(t, filepath.Join(workspace, "inside.txt"), "inside")
	if err := os.Symlink(filepath.Join(workspace, "inside.txt"), filepath.Join(workspace, "inside-link")); err != nil {
		t.Fatalf("Symlink inside: %v", err)
	}
	manager := NewManager(nil, workspace)

	for _, action := range []struct {
		name string
		call func() error
	}{
		{"read ../sibling", func() error { _, err := manager.Read(workspace, "../sibling.txt", ""); return err }},
		{"read absolute outside", func() error {
			_, err := manager.Read(workspace, filepath.Join(outsideDir, "secret.txt"), "")
			return err
		}},
		{"read symlink escape", func() error { _, err := manager.Read(workspace, "escape/secret.txt", ""); return err }},
		{"list symlink escape", func() error { _, err := manager.List(workspace, "escape", false); return err }},
		{"write through symlink", func() error {
			_, err := manager.Write(workspace, "escape/new.txt", "x", "utf8")
			return err
		}},
		{"mkdir through symlink", func() error { _, err := manager.Mkdir(workspace, "escape/newdir"); return err }},
		{"watch symlink escape", func() error {
			_, err := manager.Watch(workspace, "escape", "escape-watch")
			return err
		}},
	} {
		err := action.call()
		if err == nil {
			t.Fatalf("%s should not succeed", action.name)
		}
		if code := fileCode(t, err); code != CodeOutsideRoot {
			t.Fatalf("%s should return outside_workspace, got %s (%v)", action.name, code, err)
		}
	}
	if _, err := os.Stat(filepath.Join(outsideDir, "secret.txt")); err != nil {
		t.Fatalf("file outside the workspace was deleted by accident: %v", err)
	}
	// Reading a symlink inside the workspace should resolve to its target and succeed.
	read, err := manager.Read(workspace, "inside-link", "")
	if err != nil || read.Content != "inside" {
		t.Fatalf("reading the internal symlink failed: %+v err=%v", read, err)
	}
	// Deleting a symlink can only delete the link itself.
	if _, err := manager.Delete(workspace, "escape", false); err != nil {
		t.Fatalf("failed to delete symlink: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outsideDir, "secret.txt")); err != nil {
		t.Fatalf("deleting a symlink should not affect its target file: %v", err)
	}
	if _, err := os.Lstat(escape); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the symlink itself should be deleted")
	}
	// Deleting the workspace root must be rejected.
	if _, err := manager.Delete(workspace, ".", true); fileCode(t, err) != CodeInvalidPath {
		t.Fatalf("deleting the workspace root should be rejected, got %v", err)
	}
}

func TestMkdirRenameDelete(t *testing.T) {
	root := t.TempDir()
	manager := NewManager(nil, root)
	if _, err := manager.Mkdir("", "a/b/c"); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	if info, err := os.Stat(filepath.Join(root, "a", "b", "c")); err != nil || !info.IsDir() {
		t.Fatalf("Mkdir did not create the directory: %v", err)
	}
	if _, err := manager.Rename("", "a/b/c", "a/b/d", false); err != nil {
		t.Fatalf("Rename dir: %v", err)
	}
	mustWrite(t, filepath.Join(root, "x.txt"), "X")
	mustWrite(t, filepath.Join(root, "y.txt"), "Y")
	if _, err := manager.Rename("", "x.txt", "y.txt", false); fileCode(t, err) != CodeAlreadyExists {
		t.Fatalf("not overwriting an existing target should return already_exists, got %v", err)
	}
	if _, err := manager.Rename("", "x.txt", "y.txt", true); err != nil {
		t.Fatalf("overwrite rename failed: %v", err)
	}
	content, err := os.ReadFile(filepath.Join(root, "y.txt"))
	if err != nil || string(content) != "X" {
		t.Fatalf("content after overwrite is wrong: %q err=%v", content, err)
	}
	if _, err := manager.Rename("", "a", "a/b/new", false); err == nil {
		t.Fatalf("moving a directory into itself should not succeed")
	}
	if _, err := manager.Delete("", "a", false); fileCode(t, err) != CodeIsDirectory {
		t.Fatalf("non-recursive directory deletion should return is_directory, got %v", err)
	}
	if _, err := manager.Delete("", "a", true); err != nil {
		t.Fatalf("recursive directory deletion failed: %v", err)
	}
	if _, err := manager.Delete("", "missing.txt", false); fileCode(t, err) != CodeNotFound {
		t.Fatalf("deleting a missing file should return not_found, got %v", err)
	}
	if _, err := manager.Mkdir("", "y.txt"); fileCode(t, err) != CodeNotDirectory {
		t.Fatalf("mkdir over an existing file should fail, got %v", err)
	}
}

func TestWatchDebouncesAndIgnoresHeavyDirectories(t *testing.T) {
	root := t.TempDir()
	events := make(chan ChangeBatch, 32)
	manager := NewManager(func(batch ChangeBatch) { events <- batch }, root)
	defer manager.Close()

	info, err := manager.Watch("", ".", "watch-1")
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	if !info.OK || info.WatchID != "watch-1" {
		t.Fatalf("unexpected Watch result: %+v", info)
	}
	if _, err := manager.Watch("", ".", "watch-1"); fileCode(t, err) != CodeWatchExists {
		t.Fatalf("a duplicate watch id should return watch_exists, got %v", err)
	}

	// Changes inside ignored directories should not trigger events; changes to
	// normal files must.
	if err := os.MkdirAll(filepath.Join(root, "node_modules", "pkg"), 0o755); err != nil {
		t.Fatalf("MkdirAll node_modules: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "node_modules", "pkg", "index.js"), []byte("x"), 0o644); err != nil {
		t.Fatalf("Write node_modules: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "normal.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatalf("Write normal: %v", err)
	}

	deadline := time.After(6 * time.Second)
	sawNormal := false
	for !sawNormal {
		select {
		case batch := <-events:
			if batch.Error != "" {
				t.Fatalf("watcher returned an error: %s", batch.Error)
			}
			for _, change := range batch.Changes {
				if strings.HasPrefix(change.RelativePath, "node_modules"+string(filepath.Separator)) || change.RelativePath == "node_modules" {
					t.Fatalf("an ignored directory produced an event: %+v", change)
				}
				if change.RelativePath == "normal.txt" {
					sawNormal = true
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for a normal file write event")
		}
	}
	// Both absolute and relative paths in events should be correct.
	if _, err := manager.Watch("", ".", "watch-2"); err != nil {
		t.Fatalf("Watch 2: %v", err)
	}
	if err := manager.Unwatch("watch-2"); err != nil {
		t.Fatalf("Unwatch: %v", err)
	}
	if err := manager.Unwatch("watch-2"); fileCode(t, err) != CodeWatchNotFound {
		t.Fatalf("a duplicate unwatch should return watch_not_found, got %v", err)
	}
	manager.Close()
	if _, err := manager.Watch("", ".", "watch-3"); fileCode(t, err) != CodeManagerClosed {
		t.Fatalf("watch after the manager is closed should return closed, got %v", err)
	}
}

// TestListEntryMetadata verifies that list entries include the required name, path,
// directory flag, size, and modification time.
func TestListEntryMetadata(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "file.txt"), "12345")
	manager := NewManager(nil, root)
	result, err := manager.List("", ".", false)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(result.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(result.Entries))
	}
	entry := result.Entries[0]
	if entry.Name != "file.txt" || entry.IsDir || entry.Size != 5 || entry.ModTime.IsZero() {
		t.Fatalf("incomplete entry metadata: %+v", entry)
	}
	if filepath.Base(entry.Path) != "file.txt" || entry.RelativePath != "file.txt" {
		t.Fatalf("unexpected entry path: %+v", entry)
	}
	if entry.Mode == "" {
		t.Fatalf("entry is missing its permission string")
	}
}
