package agent

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

// FSEntry describes one direct child returned by ListFiles.
type FSEntry struct {
	// Name is the file or directory base name.
	Name string
	// Path is the absolute path inside the workspace.
	Path string
	// RelativePath is the path relative to the requested directory.
	RelativePath string
	// IsDir is true for directories.
	IsDir bool
	// IsSymlink is true when the entry itself is a symbolic link.
	IsSymlink bool
	// Size is the file size in bytes.
	Size int
	// ModTime is the modification time in RFC 3339 format.
	ModTime string
	// Mode is the Unix mode string such as "-rw-r--r--".
	Mode string
}

// FSListResult is returned by ListFiles.
type FSListResult struct {
	// WorkspaceRoot is the resolved workspace root used by the agent.
	WorkspaceRoot string
	// Path is the resolved absolute directory path that was listed.
	Path string

	entries []FSEntry
}

// Count returns the number of directory entries.
func (r *FSListResult) Count() int {
	if r == nil {
		return 0
	}
	return len(r.entries)
}

// At returns a copy of the entry at index, or nil when out of range.
func (r *FSListResult) At(index int) *FSEntry {
	if r == nil || index < 0 || index >= len(r.entries) {
		return nil
	}
	entry := r.entries[index]
	return &entry
}

// FSReadResult is returned by ReadFile.
type FSReadResult struct {
	// WorkspaceRoot is the resolved workspace root used by the agent.
	WorkspaceRoot string
	// Path is the resolved absolute file path.
	Path string
	// Encoding is the encoding negotiated with the agent (utf8 or base64).
	Encoding string
	// Content contains the decoded file bytes.
	Content []byte
	// Size is the file size in bytes.
	Size int
	// ModTime is the modification time in RFC 3339 format.
	ModTime string
	// Mode is the Unix mode string.
	Mode string
}

// FSWriteResult is returned by WriteFile and WriteTextFile.
type FSWriteResult struct {
	// WorkspaceRoot is the resolved workspace root used by the agent.
	WorkspaceRoot string
	// Path is the resolved absolute file path that was written.
	Path string
	// Encoding is the encoding used to transmit the content.
	Encoding string
	// Size is the resulting file size in bytes.
	Size int
	// ModTime is the resulting modification time in RFC 3339 format.
	ModTime string
}

// FSWatchResult is returned by Watch.
type FSWatchResult struct {
	// WatchID identifies the watcher in subsequent fs/changed and fs/error events.
	WatchID string
	// WorkspaceRoot is the resolved workspace root used by the agent.
	WorkspaceRoot string
	// Path is the absolute watched directory.
	Path string
}

// ListFiles lists the direct children of a directory inside a workspace.
//
// An empty path is treated as the workspace root ".". The includeIgnored flag
// reveals directories that the agent normally hides, such as .git and
// node_modules. Subdirectories are not expanded automatically; call ListFiles
// again with the child path.
func (s *Session) ListFiles(workspaceRoot, path string, includeIgnored bool) (*FSListResult, error) {
	if strings.TrimSpace(path) == "" {
		path = "."
	}
	var wire protocol.FSListResult
	if err := s.doRequestTyped(&requestOptions{
		Channel:       protocol.ChannelFS,
		Action:        "list",
		WorkspaceRoot: workspaceRoot,
		payload:       &protocol.FSRequest{Path: path, IncludeIgnored: includeIgnored},
	}, &wire); err != nil {
		return nil, err
	}
	result := &FSListResult{
		WorkspaceRoot: wire.WorkspaceRoot,
		Path:          wire.Path,
		entries:       make([]FSEntry, len(wire.Entries)),
	}
	for i, entry := range wire.Entries {
		result.entries[i] = FSEntry{
			Name:         entry.Name,
			Path:         entry.Path,
			RelativePath: entry.RelativePath,
			IsDir:        entry.IsDir,
			IsSymlink:    entry.IsSymlink,
			Size:         int(entry.Size),
			ModTime:      entry.ModTime.UTC().Format(time.RFC3339Nano),
			Mode:         entry.Mode,
		}
	}
	return result, nil
}

// ReadFile reads a file inside a workspace.
//
// An empty encoding defaults to utf8. Use "base64" for binary content or when
// the file is not valid UTF-8; the returned Content is always raw bytes.
func (s *Session) ReadFile(workspaceRoot, path, encoding string) (*FSReadResult, error) {
	encoding = strings.TrimSpace(encoding)
	if encoding == "" {
		encoding = "utf8"
	}
	var wire protocol.FSReadResult
	if err := s.doRequestTyped(&requestOptions{
		Channel:       protocol.ChannelFS,
		Action:        "read",
		WorkspaceRoot: workspaceRoot,
		payload:       &protocol.FSRequest{Path: path, Encoding: encoding},
	}, &wire); err != nil {
		return nil, err
	}
	actualEncoding := strings.TrimSpace(wire.Encoding)
	if actualEncoding == "" {
		actualEncoding = encoding
	}
	return &FSReadResult{
		WorkspaceRoot: wire.WorkspaceRoot,
		Path:          wire.Path,
		Encoding:      actualEncoding,
		Content:       append([]byte(nil), wire.Content...),
		Size:          int(wire.Size),
		ModTime:       wire.ModTime.UTC().Format(time.RFC3339Nano),
		Mode:          wire.Mode,
	}, nil
}

// WriteFile writes binary content to a file inside a workspace.
//
// Content is transported as raw bytes so arbitrary data survives unchanged.
// Missing parent directories are created by the agent. Existing file
// permission bits are preserved; new files use 0644.
func (s *Session) WriteFile(workspaceRoot, path string, content []byte) (*FSWriteResult, error) {
	if content == nil {
		content = []byte{}
	}
	var wire protocol.FSWriteResult
	if err := s.doRequestTyped(&requestOptions{
		Channel:       protocol.ChannelFS,
		Action:        "write",
		WorkspaceRoot: workspaceRoot,
		payload:       &protocol.FSRequest{Path: path, Content: content, Encoding: "base64"},
	}, &wire); err != nil {
		return nil, err
	}
	return &FSWriteResult{
		WorkspaceRoot: wire.WorkspaceRoot,
		Path:          wire.Path,
		Encoding:      wire.Encoding,
		Size:          int(wire.Size),
		ModTime:       wire.ModTime.UTC().Format(time.RFC3339Nano),
	}, nil
}

// WriteTextFile writes text using the agent's utf8 encoding. The content must
// be valid UTF-8; use WriteFile for arbitrary bytes.
func (s *Session) WriteTextFile(workspaceRoot, path, content string) (*FSWriteResult, error) {
	if !utf8.ValidString(content) {
		return nil, fmt.Errorf("content is not valid UTF-8; use WriteFile for binary data")
	}
	var wire protocol.FSWriteResult
	if err := s.doRequestTyped(&requestOptions{
		Channel:       protocol.ChannelFS,
		Action:        "write",
		WorkspaceRoot: workspaceRoot,
		payload:       &protocol.FSRequest{Path: path, Content: []byte(content), Encoding: "utf8"},
	}, &wire); err != nil {
		return nil, err
	}
	return &FSWriteResult{
		WorkspaceRoot: wire.WorkspaceRoot,
		Path:          wire.Path,
		Encoding:      wire.Encoding,
		Size:          int(wire.Size),
		ModTime:       wire.ModTime.UTC().Format(time.RFC3339Nano),
	}, nil
}

// Mkdir creates a directory and any missing parents inside a workspace.
func (s *Session) Mkdir(workspaceRoot, path string) error {
	return s.doRequestTyped(&requestOptions{
		Channel:       protocol.ChannelFS,
		Action:        "mkdir",
		WorkspaceRoot: workspaceRoot,
		payload:       &protocol.FSRequest{Path: path},
	}, nil)
}

// Rename renames or moves a path inside a workspace. Directories are never
// overwritten even when overwrite is true.
func (s *Session) Rename(workspaceRoot, from, to string, overwrite bool) error {
	return s.doRequestTyped(&requestOptions{
		Channel:       protocol.ChannelFS,
		Action:        "rename",
		WorkspaceRoot: workspaceRoot,
		payload:       &protocol.FSRequest{From: from, To: to, Overwrite: overwrite},
	}, nil)
}

// Delete deletes a file, symlink or directory inside a workspace. The
// workspace root itself cannot be deleted; directories require recursive=true.
func (s *Session) Delete(workspaceRoot, path string, recursive bool) error {
	return s.doRequestTyped(&requestOptions{
		Channel:       protocol.ChannelFS,
		Action:        "delete",
		WorkspaceRoot: workspaceRoot,
		payload:       &protocol.FSRequest{Path: path, Recursive: recursive},
	}, nil)
}

// Watch starts a recursive filesystem watch inside a workspace.
//
// An empty path is treated as the workspace root ".". When watchID is empty the
// agent generates one and returns it in the result. Changes and watch errors are
// delivered to the EventHandler with Channel fs and Action changed or error.
func (s *Session) Watch(workspaceRoot, path, watchID string) (*FSWatchResult, error) {
	if strings.TrimSpace(path) == "" {
		path = "."
	}
	var wire protocol.FSWatchResult
	if err := s.doRequestTyped(&requestOptions{
		Channel:       protocol.ChannelFS,
		Action:        "watch",
		WorkspaceRoot: workspaceRoot,
		payload:       &protocol.FSRequest{Path: path, ID: watchID},
	}, &wire); err != nil {
		return nil, err
	}
	return &FSWatchResult{
		WatchID:       wire.WatchID,
		WorkspaceRoot: wire.WorkspaceRoot,
		Path:          wire.Path,
	}, nil
}

// Unwatch stops a filesystem watch.
func (s *Session) Unwatch(watchID string) error {
	if strings.TrimSpace(watchID) == "" {
		return fmt.Errorf("watch id must not be empty")
	}
	return s.doRequestTyped(&requestOptions{
		Channel: protocol.ChannelFS,
		Action:  "unwatch",
		payload: &protocol.FSRequest{ID: watchID},
	}, nil)
}
