// Package fs implements the remote filesystem channel. All operations are confined
// to the workspaceRoot specified by the request (falling back to the default home
// directory when none is given), and the boundary is checked again after resolving
// symlinks so that a "symlink inside the workspace" cannot be used to reach files
// outside the workspace.
package fs

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/fsnotify/fsnotify"

	"github.com/foxterm/foxeditor-agent/internal/config"
	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

// MaxFileSize is the maximum file size (64 MiB) that a single read/write may handle.
const MaxFileSize int64 = 64 << 20

// WatchDebounce is the debounce window for file change events.
const WatchDebounce = 150 * time.Millisecond

// Stable error codes exposed to callers.
const (
	CodeInvalidPath     = protocol.CodeInvalidPath
	CodeOutsideRoot     = protocol.CodeOutsideWorkspace
	CodeNotFound        = protocol.CodeNotFound
	CodeAlreadyExists   = protocol.CodeAlreadyExists
	CodeInvalidEncoding = protocol.CodeInvalidEncoding
	CodeFileTooLarge    = protocol.CodeFileTooLarge
	CodeIsDirectory     = protocol.CodeIsDirectory
	CodeNotDirectory    = protocol.CodeNotDirectory
	CodeWatchExists     = protocol.CodeWatchExists
	CodeWatchNotFound   = protocol.CodeWatchNotFound
	CodeManagerClosed   = protocol.CodeClosed
	CodePermission      = protocol.CodePermissionDenied
	CodeIO              = protocol.CodeIOError
)

// Error is a filesystem error carrying a machine-readable error code.
type Error struct {
	Code    string
	Message string
}

// Error implements the error interface.
func (e *Error) Error() string { return e.Message }

func newError(code, format string, args ...any) error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// ioError normalizes standard library errors into stable error codes.
func ioError(err error) error {
	if err == nil {
		return nil
	}
	var fsErr *Error
	if errors.As(err, &fsErr) {
		return err
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		return newError(CodeNotFound, "path does not exist: %v", err)
	case errors.Is(err, syscall.ENOTDIR):
		return newError(CodeNotDirectory, "a parent in the path is not a directory: %v", err)
	case errors.Is(err, os.ErrPermission):
		return newError(CodePermission, "permission denied accessing path: %v", err)
	case errors.Is(err, os.ErrExist):
		return newError(CodeAlreadyExists, "path already exists: %v", err)
	default:
		return newError(CodeIO, "filesystem operation failed: %v", err)
	}
}

// Entry describes a direct child of a directory. Symlinks are not expanded;
// isSymlink is true for them.
type Entry struct {
	Name         string    `json:"name"`
	Path         string    `json:"path"`
	RelativePath string    `json:"relativePath"`
	IsDir        bool      `json:"isDir"`
	IsSymlink    bool      `json:"isSymlink"`
	Size         int64     `json:"size"`
	ModTime      time.Time `json:"modTime"`
	Mode         string    `json:"mode"`
}

// ListResult is the response payload of fs list.
type ListResult struct {
	OK            bool    `json:"ok"`
	WorkspaceRoot string  `json:"workspaceRoot"`
	Path          string  `json:"path"`
	Entries       []Entry `json:"entries"`
}

// ReadResult is the response payload of fs read.
type ReadResult struct {
	OK            bool      `json:"ok"`
	WorkspaceRoot string    `json:"workspaceRoot"`
	Path          string    `json:"path"`
	Encoding      string    `json:"encoding"`
	Content       string    `json:"content"`
	Size          int64     `json:"size"`
	ModTime       time.Time `json:"modTime"`
	Mode          string    `json:"mode"`
}

// WriteResult is the response payload of fs write.
type WriteResult struct {
	OK            bool      `json:"ok"`
	WorkspaceRoot string    `json:"workspaceRoot"`
	Path          string    `json:"path"`
	Encoding      string    `json:"encoding"`
	Size          int64     `json:"size"`
	ModTime       time.Time `json:"modTime"`
}

// PathResult is used by operations such as mkdir and delete that only return a path.
type PathResult struct {
	OK            bool   `json:"ok"`
	WorkspaceRoot string `json:"workspaceRoot"`
	Path          string `json:"path"`
}

// RenameResult is the response payload of fs rename.
type RenameResult struct {
	OK            bool   `json:"ok"`
	WorkspaceRoot string `json:"workspaceRoot"`
	From          string `json:"from"`
	To            string `json:"to"`
}

// WatchInfo is the information returned after establishing a file watch.
type WatchInfo struct {
	OK            bool   `json:"ok"`
	WatchID       string `json:"watchId"`
	WorkspaceRoot string `json:"workspaceRoot"`
	Path          string `json:"path"`
}

// Change is a single-file change merged within a debounce window.
type Change struct {
	Path         string `json:"path"`
	RelativePath string `json:"relativePath"`
	// Op is one or more of create, write, remove, rename, chmod joined with "|".
	Op string `json:"op"`
}

// ChangeBatch is a batch of watch events pushed to the server.
type ChangeBatch struct {
	WatchID       string
	WorkspaceRoot string
	Path          string
	Changes       []Change
	Time          time.Time
	Error         string
}

// ignoredDirs is the list of heavy directories that are ignored by default in
// directory listings and not descended into when watching recursively.
var ignoredDirs = map[string]struct{}{
	".git":          {},
	"node_modules":  {},
	"vendor":        {},
	"dist":          {},
	"build":         {},
	"target":        {},
	".next":         {},
	".nuxt":         {},
	".venv":         {},
	"venv":          {},
	"__pycache__":   {},
	".idea":         {},
	".cache":        {},
	".turbo":        {},
	"coverage":      {},
	".gradle":       {},
	".mypy_cache":   {},
	".pytest_cache": {},
	"Pods":          {},
	".dart_tool":    {},
}

// IsIgnoredDir reports whether the directory name is in the default ignore list.
func IsIgnoredDir(name string) bool {
	_, ok := ignoredDirs[name]
	return ok
}

// Manager manages file operations and file watches for one connection. Manager may
// be used concurrently by multiple request goroutines and stores no workspace
// state itself (the workspace is determined by each request's workspaceRoot).
type Manager struct {
	emit        func(ChangeBatch)
	defaultRoot string

	mu      sync.Mutex
	watches map[string]*watcher
	closed  bool
}

// NewManager creates a filesystem manager. When defaultRoot is empty, the current
// user's home directory is used.
func NewManager(emit func(ChangeBatch), defaultRoot string) *Manager {
	if strings.TrimSpace(defaultRoot) == "" {
		defaultRoot = defaultHome()
	}
	return &Manager{
		emit:        emit,
		defaultRoot: defaultRoot,
		watches:     make(map[string]*watcher),
	}
}

func defaultHome() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home
	}
	if home := os.Getenv("HOME"); home != "" {
		return home
	}
	return "/"
}

// rootPaths returns the lexical absolute path of the workspace and its real path
// (after resolving symlinks).
func (m *Manager) rootPaths(rootInput string) (string, string, error) {
	if strings.TrimSpace(rootInput) == "" {
		rootInput = m.defaultRoot
	}
	expanded, err := config.ExpandHome(rootInput)
	if err != nil {
		return "", "", newError(CodeInvalidPath, "cannot resolve workspace path: %v", err)
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return "", "", newError(CodeInvalidPath, "cannot resolve workspace path: %v", err)
	}
	abs = filepath.Clean(abs)
	if !filepath.IsAbs(abs) {
		return "", "", newError(CodeInvalidPath, "workspace path must be absolute")
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", "", ioError(err)
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", "", ioError(err)
	}
	if !info.IsDir() {
		return "", "", newError(CodeNotDirectory, "workspace is not a directory: %s", abs)
	}
	return abs, filepath.Clean(real), nil
}

// securePath resolves a user path and ensures the result lies within the workspace.
//
// When followFinal is true, the final symlink is followed (read, write, list,
// create); when false, only the parent directory is resolved, for operations such
// as delete and rename that must act on the symlink itself rather than its target.
// When the target does not exist, the deepest existing ancestor is resolved and the
// remaining components are appended, so a symlink escape can still be detected
// when writing a new file.
func (m *Manager) securePath(rootInput, target string, followFinal bool) (rootAbs, rootReal, resolved string, err error) {
	rootAbs, rootReal, err = m.rootPaths(rootInput)
	if err != nil {
		return "", "", "", err
	}
	target = strings.TrimSpace(target)
	if target == "" {
		target = "."
	}
	if strings.ContainsRune(target, 0) {
		return "", "", "", newError(CodeInvalidPath, "path contains an illegal NUL character")
	}
	expanded, err := config.ExpandHome(target)
	if err != nil {
		return "", "", "", newError(CodeInvalidPath, "cannot resolve path: %v", err)
	}
	candidate := expanded
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(rootAbs, candidate)
	}
	candidate = filepath.Clean(candidate)

	var evaluated string
	if followFinal {
		evaluated, err = evalWithMissing(candidate)
		if err != nil {
			return "", "", "", ioError(err)
		}
	} else {
		// Only the parent directory is resolved; the final component is kept as-is
		// (even if it is a symlink or does not exist yet).
		parent := filepath.Dir(candidate)
		base := filepath.Base(candidate)
		if parent == candidate {
			return "", "", "", newError(CodeInvalidPath, "cannot operate on the workspace root itself")
		}
		parentReal, evalErr := evalWithMissing(parent)
		if evalErr != nil {
			return "", "", "", ioError(evalErr)
		}
		evaluated = filepath.Join(parentReal, base)
	}
	if !isWithin(rootReal, evaluated) {
		return "", "", "", newError(CodeOutsideRoot, "path is outside the workspace")
	}
	if evaluated == rootReal && !followFinal {
		return "", "", "", newError(CodeInvalidPath, "cannot operate on the workspace root itself")
	}
	return rootAbs, rootReal, evaluated, nil
}

// evalWithMissing resolves the deepest existing ancestor in the path, then appends
// the parts that do not exist yet.
func evalWithMissing(candidate string) (string, error) {
	candidate = filepath.Clean(candidate)
	var suffix []string
	current := candidate
	for {
		_, err := os.Lstat(current)
		if err == nil {
			resolved, evalErr := filepath.EvalSymlinks(current)
			if evalErr != nil {
				return "", evalErr
			}
			resolved = filepath.Clean(resolved)
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return filepath.Clean(resolved), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		suffix = append(suffix, filepath.Base(current))
		current = parent
	}
}

// isWithin reports whether target is inside base (including base itself).
func isWithin(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return !filepath.IsAbs(rel)
}

// relativeToRoot returns path relative to the workspace root (using the platform's
// native separator).
func relativeToRoot(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.Base(path)
	}
	return rel
}

// normalizeEncoding normalizes the encoding name, returning "utf8" or "base64".
func normalizeEncoding(encoding string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "utf8", "utf-8", "text":
		return "utf8", nil
	case "base64", "b64":
		return "base64", nil
	default:
		return "", newError(CodeInvalidEncoding, "unsupported encoding %q; use utf8 or base64", encoding)
	}
}

// List returns the direct children of a directory, filtering common heavy
// directories by default; callers can explicitly expand them with includeIgnored.
// The frontend can call List again on subdirectories on demand for lazy loading.
func (m *Manager) List(rootInput, pathInput string, includeIgnored bool) (ListResult, error) {
	_, rootReal, target, err := m.securePath(rootInput, pathInput, true)
	if err != nil {
		return ListResult{}, err
	}
	info, err := os.Stat(target)
	if err != nil {
		return ListResult{}, ioError(err)
	}
	if !info.IsDir() {
		return ListResult{}, newError(CodeNotDirectory, "not a directory: %s", target)
	}
	dirEntries, err := os.ReadDir(target)
	if err != nil {
		return ListResult{}, ioError(err)
	}
	result := ListResult{
		OK:            true,
		WorkspaceRoot: rootReal,
		Path:          target,
		Entries:       make([]Entry, 0, len(dirEntries)),
	}
	for _, dirEntry := range dirEntries {
		name := dirEntry.Name()
		// Symlinks are not expanded here even if they point to directories, to avoid
		// cycles and boundary escapes.
		if dirEntry.IsDir() && !includeIgnored && IsIgnoredDir(name) {
			continue
		}
		entryInfo, infoErr := dirEntry.Info()
		if infoErr != nil {
			// The file may have been deleted between ReadDir and Info, so skip it.
			if errors.Is(infoErr, os.ErrNotExist) {
				continue
			}
			return ListResult{}, ioError(infoErr)
		}
		fullPath := filepath.Join(target, name)
		result.Entries = append(result.Entries, Entry{
			Name:         name,
			Path:         fullPath,
			RelativePath: relativeToRoot(rootReal, fullPath),
			IsDir:        entryInfo.IsDir(),
			IsSymlink:    entryInfo.Mode()&os.ModeSymlink != 0,
			Size:         entryInfo.Size(),
			ModTime:      entryInfo.ModTime().UTC(),
			Mode:         entryInfo.Mode().String(),
		})
	}
	sort.Slice(result.Entries, func(i, j int) bool {
		if result.Entries[i].IsDir != result.Entries[j].IsDir {
			return result.Entries[i].IsDir
		}
		return strings.ToLower(result.Entries[i].Name) < strings.ToLower(result.Entries[j].Name)
	})
	return result, nil
}

// Read reads a regular file as UTF-8 or Base64, up to 64 MiB.
func (m *Manager) Read(rootInput, pathInput, encoding string) (ReadResult, error) {
	encoding, err := normalizeEncoding(encoding)
	if err != nil {
		return ReadResult{}, err
	}
	_, rootReal, target, err := m.securePath(rootInput, pathInput, true)
	if err != nil {
		return ReadResult{}, err
	}
	file, err := os.Open(target)
	if err != nil {
		return ReadResult{}, ioError(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return ReadResult{}, ioError(err)
	}
	if info.IsDir() {
		return ReadResult{}, newError(CodeIsDirectory, "cannot read a directory: %s", target)
	}
	if !info.Mode().IsRegular() {
		return ReadResult{}, newError(CodeInvalidPath, "only regular files can be read: %s", target)
	}
	if info.Size() > MaxFileSize {
		return ReadResult{}, newError(CodeFileTooLarge, "file size %d bytes exceeds the limit of %d bytes", info.Size(), MaxFileSize)
	}
	// Read one extra byte to guard against the file growing after Stat and exceeding
	// the limit.
	data, err := io.ReadAll(io.LimitReader(file, MaxFileSize+1))
	if err != nil {
		return ReadResult{}, ioError(err)
	}
	if int64(len(data)) > MaxFileSize {
		return ReadResult{}, newError(CodeFileTooLarge, "file size exceeds the limit of %d bytes", MaxFileSize)
	}
	var content string
	switch encoding {
	case "utf8":
		if !utf8.Valid(data) {
			return ReadResult{}, newError(CodeInvalidEncoding, "file is not valid UTF-8; read it as base64 instead")
		}
		content = string(data)
	case "base64":
		content = base64.StdEncoding.EncodeToString(data)
	}
	return ReadResult{
		OK:            true,
		WorkspaceRoot: rootReal,
		Path:          target,
		Encoding:      encoding,
		Content:       content,
		Size:          int64(len(data)),
		ModTime:       info.ModTime().UTC(),
		Mode:          info.Mode().String(),
	}, nil
}

// decodeContent decodes the content to write according to the encoding.
func decodeContent(content, encoding string) ([]byte, error) {
	encoding, err := normalizeEncoding(encoding)
	if err != nil {
		return nil, err
	}
	var data []byte
	switch encoding {
	case "utf8":
		if !utf8.ValidString(content) {
			return nil, newError(CodeInvalidEncoding, "write content is not valid UTF-8")
		}
		data = []byte(content)
	case "base64":
		data, err = base64.StdEncoding.DecodeString(strings.TrimSpace(content))
		if err != nil {
			return nil, newError(CodeInvalidEncoding, "base64 decode failed: %v", err)
		}
	}
	if int64(len(data)) > MaxFileSize {
		return nil, newError(CodeFileTooLarge, "write content size %d bytes exceeds the limit of %d bytes", len(data), MaxFileSize)
	}
	return data, nil
}

// Write writes a file as UTF-8 or Base64. Parent directories are created
// automatically; an existing file keeps its permission bits and a new file uses
// 0644. Content is atomically replaced through a temporary file in the same
// directory + rename.
func (m *Manager) Write(rootInput, pathInput, content, encoding string) (WriteResult, error) {
	encoding, err := normalizeEncoding(encoding)
	if err != nil {
		return WriteResult{}, err
	}
	data, err := decodeContent(content, encoding)
	if err != nil {
		return WriteResult{}, err
	}
	_, rootReal, target, err := m.securePath(rootInput, pathInput, true)
	if err != nil {
		return WriteResult{}, err
	}
	// Directories themselves cannot be written.
	if target == rootReal {
		return WriteResult{}, newError(CodeIsDirectory, "cannot write to the workspace root")
	}
	mode := os.FileMode(0o644)
	if existing, statErr := os.Stat(target); statErr == nil {
		if existing.IsDir() {
			return WriteResult{}, newError(CodeIsDirectory, "target path is a directory: %s", target)
		}
		if !existing.Mode().IsRegular() {
			return WriteResult{}, newError(CodeInvalidPath, "only regular files can be written: %s", target)
		}
		mode = existing.Mode().Perm()
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return WriteResult{}, ioError(statErr)
	}
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return WriteResult{}, ioError(err)
	}

	tmp, err := os.CreateTemp(parent, ".foxeditor-write-*.tmp")
	if err != nil {
		return WriteResult{}, ioError(err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return WriteResult{}, ioError(err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return WriteResult{}, ioError(err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return WriteResult{}, ioError(err)
	}
	if err := tmp.Close(); err != nil {
		return WriteResult{}, ioError(err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		return WriteResult{}, ioError(err)
	}
	cleanup = false
	info, err := os.Stat(target)
	if err != nil {
		return WriteResult{}, ioError(err)
	}
	return WriteResult{
		OK:            true,
		WorkspaceRoot: rootReal,
		Path:          target,
		Encoding:      encoding,
		Size:          int64(len(data)),
		ModTime:       info.ModTime().UTC(),
	}, nil
}

// Mkdir creates a directory recursively; an existing directory counts as success.
func (m *Manager) Mkdir(rootInput, pathInput string) (PathResult, error) {
	_, rootReal, target, err := m.securePath(rootInput, pathInput, true)
	if err != nil {
		return PathResult{}, err
	}
	if info, statErr := os.Stat(target); statErr == nil {
		if !info.IsDir() {
			return PathResult{}, newError(CodeNotDirectory, "target path already exists and is not a directory: %s", target)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return PathResult{}, ioError(statErr)
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return PathResult{}, ioError(err)
	}
	info, err := os.Stat(target)
	if err != nil {
		return PathResult{}, ioError(err)
	}
	if !info.IsDir() {
		return PathResult{}, newError(CodeNotDirectory, "target path is not a directory: %s", target)
	}
	return PathResult{OK: true, WorkspaceRoot: rootReal, Path: target}, nil
}

// Rename renames a file or directory within the workspace. When overwrite is
// false, an existing target is rejected; even when overwrite is true, directories
// are not overwritten, to avoid accidentally deleting an entire directory tree.
func (m *Manager) Rename(rootInput, fromInput, toInput string, overwrite bool) (RenameResult, error) {
	_, rootReal, from, err := m.securePath(rootInput, fromInput, false)
	if err != nil {
		return RenameResult{}, err
	}
	_, _, to, err := m.securePath(rootInput, toInput, false)
	if err != nil {
		return RenameResult{}, err
	}
	if from == rootReal || to == rootReal {
		return RenameResult{}, newError(CodeInvalidPath, "cannot rename the workspace root")
	}
	if _, err := os.Lstat(from); err != nil {
		return RenameResult{}, ioError(err)
	}
	if info, statErr := os.Lstat(to); statErr == nil {
		if !overwrite {
			return RenameResult{}, newError(CodeAlreadyExists, "target path already exists: %s", to)
		}
		if info.IsDir() {
			return RenameResult{}, newError(CodeAlreadyExists, "refusing to overwrite a directory: %s", to)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return RenameResult{}, ioError(statErr)
	}
	if err := os.Rename(from, to); err != nil {
		return RenameResult{}, ioError(err)
	}
	return RenameResult{OK: true, WorkspaceRoot: rootReal, From: from, To: to}, nil
}

// Delete deletes a file, symlink, or directory. Directories require an explicit
// recursive=true. Deleting a symlink only removes the link itself and never
// touches its target.
func (m *Manager) Delete(rootInput, pathInput string, recursive bool) (PathResult, error) {
	_, rootReal, target, err := m.securePath(rootInput, pathInput, false)
	if err != nil {
		return PathResult{}, err
	}
	if target == rootReal {
		return PathResult{}, newError(CodeInvalidPath, "cannot delete the workspace root")
	}
	info, err := os.Lstat(target)
	if err != nil {
		return PathResult{}, ioError(err)
	}
	if info.IsDir() && !recursive {
		return PathResult{}, newError(CodeIsDirectory, "deleting a directory requires recursive=true: %s", target)
	}
	if info.IsDir() && recursive {
		if err := os.RemoveAll(target); err != nil {
			return PathResult{}, ioError(err)
		}
	} else if err := os.Remove(target); err != nil {
		return PathResult{}, ioError(err)
	}
	return PathResult{OK: true, WorkspaceRoot: rootReal, Path: target}, nil
}

// Watch recursively watches a workspace directory and pushes a ChangeBatch via
// emit after debouncing. Heavy directories and events inside them are ignored by
// default; if the watch root itself is explicitly pointed at a directory with an
// ignored name, that root is still watched and only ignored subdirectories inside
// it are skipped.
func (m *Manager) Watch(rootInput, pathInput, id string) (WatchInfo, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return WatchInfo{}, newError(CodeInvalidPath, "watch id must not be empty")
	}
	if strings.ContainsAny(id, "\r\n\t ") || len(id) > 256 {
		return WatchInfo{}, newError(CodeInvalidPath, "invalid watch id format")
	}
	_, rootReal, base, err := m.securePath(rootInput, pathInput, true)
	if err != nil {
		return WatchInfo{}, err
	}
	info, err := os.Stat(base)
	if err != nil {
		return WatchInfo{}, ioError(err)
	}
	if !info.IsDir() {
		return WatchInfo{}, newError(CodeNotDirectory, "only directories can be watched: %s", base)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return WatchInfo{}, newError(CodeManagerClosed, "file watch manager is closed")
	}
	if _, exists := m.watches[id]; exists {
		return WatchInfo{}, newError(CodeWatchExists, "watch id already exists: %s", id)
	}
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return WatchInfo{}, newError(CodeIO, "failed to create file watcher: %v", err)
	}
	w := &watcher{
		id:            id,
		manager:       m,
		fw:            fw,
		workspaceRoot: rootReal,
		base:          base,
		dirs:          make(map[string]struct{}),
		done:          make(chan struct{}),
	}
	if err := w.addTree(base, true); err != nil {
		_ = fw.Close()
		return WatchInfo{}, newError(CodeIO, "failed to add file watch: %v", err)
	}
	m.watches[id] = w
	go w.loop()
	return WatchInfo{OK: true, WatchID: id, WorkspaceRoot: rootReal, Path: base}, nil
}

// Unwatch stops and removes the specified watch. An unknown id returns watch_not_found.
func (m *Manager) Unwatch(id string) error {
	m.mu.Lock()
	w, ok := m.watches[id]
	if ok {
		delete(m.watches, id)
	}
	closed := m.closed
	m.mu.Unlock()
	if !ok {
		if closed {
			return newError(CodeManagerClosed, "file watch manager is closed")
		}
		return newError(CodeWatchNotFound, "watch does not exist: %s", id)
	}
	w.close()
	return nil
}

// Close stops all watchers. A closed manager cannot continue to Watch.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	watchers := make([]*watcher, 0, len(m.watches))
	for _, w := range m.watches {
		watchers = append(watchers, w)
	}
	m.watches = make(map[string]*watcher)
	m.mu.Unlock()
	for _, w := range watchers {
		w.close()
	}
}

// watcher represents an independent recursive directory watch.
type watcher struct {
	id            string
	manager       *Manager
	workspaceRoot string
	base          string
	fw            *fsnotify.Watcher
	done          chan struct{}
	closeOnce     sync.Once
	closed        atomic.Bool
	// dirs records the directories currently added to fsnotify. Only accessed in
	// the loop goroutine.
	dirs map[string]struct{}
}

// close idempotently closes fsnotify and wakes the event loop.
func (w *watcher) close() {
	w.closeOnce.Do(func() {
		w.closed.Store(true)
		close(w.done)
		_ = w.fw.Close()
	})
}

// addTree recursively adds directory watches. When explicitRoot is true, the root
// is watched even if its name matches the ignore list; its subdirectories are still
// pruned by the ignore list.
func (w *watcher) addTree(base string, explicitRoot bool) error {
	return filepath.WalkDir(base, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			if path == base {
				return walkErr
			}
			// A subdirectory may have been deleted or be unreadable during traversal,
			// so skip it without affecting other directories.
			if entry != nil && entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.IsDir() {
			return nil
		}
		if path != base && IsIgnoredDir(entry.Name()) {
			return filepath.SkipDir
		}
		if path == base && !explicitRoot && IsIgnoredDir(entry.Name()) {
			return filepath.SkipDir
		}
		// Directories pointed to by symlinks are not recursed into by WalkDir and
		// should not be added as watch roots.
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if _, exists := w.dirs[path]; exists {
			return nil
		}
		if err := w.fw.Add(path); err != nil {
			if path == base {
				return err
			}
			// When adding a subdirectory fails, continue watching the remaining
			// directories.
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		w.dirs[path] = struct{}{}
		return nil
	})
}

// removeTree removes watch records for path and all of its subdirectories.
func (w *watcher) removeTree(path string) {
	for dir := range w.dirs {
		if dir == path || strings.HasPrefix(dir, path+string(filepath.Separator)) {
			_ = w.fw.Remove(dir)
			delete(w.dirs, dir)
		}
	}
}

// ignoredPath reports whether an event path lies in an ignored directory below the
// watch root. The watch root itself is not considered ignored even if its name
// matches the ignore list.
func (w *watcher) ignoredPath(path string) bool {
	rel, err := filepath.Rel(w.base, path)
	if err != nil || rel == "." {
		return false
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if IsIgnoredDir(part) {
			return true
		}
	}
	return false
}

// loop is the watcher's only event-consuming goroutine; it also handles debounced
// merging and directory watch maintenance.
func (w *watcher) loop() {
	var timer *time.Timer
	var timerC <-chan time.Time
	pending := make(map[string]fsnotify.Op)

	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
			timerC = nil
		}
	}
	emitError := func(err error) {
		if err == nil || w.closed.Load() || w.manager.emit == nil {
			return
		}
		w.manager.emit(ChangeBatch{
			WatchID:       w.id,
			WorkspaceRoot: w.workspaceRoot,
			Path:          w.base,
			Time:          time.Now().UTC(),
			Error:         err.Error(),
		})
	}
	flush := func() {
		if len(pending) == 0 {
			stopTimer()
			return
		}
		changes := make([]Change, 0, len(pending))
		for path, op := range pending {
			changes = append(changes, Change{
				Path:         path,
				RelativePath: relativeToRoot(w.workspaceRoot, path),
				Op:           operationName(op),
			})
		}
		sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
		pending = make(map[string]fsnotify.Op)
		stopTimer()
		if w.closed.Load() || w.manager.emit == nil {
			return
		}
		w.manager.emit(ChangeBatch{
			WatchID:       w.id,
			WorkspaceRoot: w.workspaceRoot,
			Path:          w.base,
			Changes:       changes,
			Time:          time.Now().UTC(),
		})
	}

	for {
		select {
		case <-w.done:
			stopTimer()
			return
		case event, ok := <-w.fw.Events:
			if !ok {
				stopTimer()
				return
			}
			path := filepath.Clean(event.Name)
			if w.ignoredPath(path) {
				continue
			}
			// Newly created directories need to be added to the watch recursively;
			// when a directory is deleted or moved away, clean up watches under the
			// old path.
			if event.Op&fsnotify.Create != 0 {
				if info, statErr := os.Lstat(path); statErr == nil && info.IsDir() {
					_ = w.addTree(path, true)
				}
			}
			if event.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
				w.removeTree(path)
			}
			// A non-directory Create needs no extra watch, but all events must enter
			// the debounce queue.
			if event.Op != 0 {
				pending[path] |= event.Op
				if timer == nil {
					timer = time.NewTimer(WatchDebounce)
				} else {
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					timer.Reset(WatchDebounce)
				}
				timerC = timer.C
			}
		case err, ok := <-w.fw.Errors:
			if !ok {
				stopTimer()
				return
			}
			emitError(err)
		case <-timerC:
			flush()
		}
	}
}

// operationName converts fsnotify bit flags into stable operation names.
func operationName(op fsnotify.Op) string {
	names := make([]string, 0, 5)
	if op&fsnotify.Create != 0 {
		names = append(names, "create")
	}
	if op&fsnotify.Write != 0 {
		names = append(names, "write")
	}
	if op&fsnotify.Remove != 0 {
		names = append(names, "remove")
	}
	if op&fsnotify.Rename != 0 {
		names = append(names, "rename")
	}
	if op&fsnotify.Chmod != 0 {
		names = append(names, "chmod")
	}
	if len(names) == 0 {
		return "unknown"
	}
	return strings.Join(names, "|")
}
