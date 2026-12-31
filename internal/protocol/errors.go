package protocol

import "sort"

// Stable error codes returned in ErrorPayload.Error.Code. Every package in the
// agent must use these constants rather than defining its own string values.
const (
	CodeInvalidRequest     = "invalid_request"
	CodeUnsupportedAction  = "unsupported_action"
	CodeUnsupportedChannel = "unsupported_channel"
	CodeFeatureDisabled    = "feature_disabled"
	CodeInternal           = "internal"
	CodeUnauthorized       = "unauthorized"
	CodeRateLimited        = "rate_limited"
	CodeCanceled           = "canceled"

	CodeInvalidPath      = "invalid_path"
	CodeOutsideWorkspace = "outside_workspace"
	CodeNotFound         = "not_found"
	CodeAlreadyExists    = "already_exists"
	CodeInvalidEncoding  = "invalid_encoding"
	CodeFileTooLarge     = "file_too_large"
	CodeIsDirectory      = "is_directory"
	CodeNotDirectory     = "not_directory"
	CodeWatchExists      = "watch_exists"
	CodeWatchNotFound    = "watch_not_found"
	CodeWatchError       = "watch_error"
	CodePermissionDenied = "permission_denied"
	CodeIOError          = "io_error"

	CodeInvalidLanguage   = "invalid_language"
	CodeServerNotFound    = "server_not_found"
	CodeSessionExists     = "session_exists"
	CodeSessionNotFound   = "session_not_found"
	CodeClosed            = "closed"
	CodePoolLimitReached  = "pool_limit_reached"
	CodeStartFailed       = "start_failed"
	CodeWriteFailed       = "write_failed"
	CodeNotInstalled      = "not_installed"
	CodeInstallFailed     = "install_failed"
	CodeMissingToolchain  = "missing_toolchain"
	CodeUnsupportedTarget = "unsupported_target"
	CodeDownloadFailed    = "download_failed"
	CodeUnsafeArchive     = "unsafe_archive"
	CodeCommandNotFound   = "command_not_found"
	CodeResizeFailed      = "resize_failed"
	CodeLSPError          = "lsp_error"
)

// ErrorCodeSpec is one row of the public error-code catalog. Message is the
// default English text used when no more specific detail is available.
type ErrorCodeSpec struct {
	Code     string `json:"code"`
	Category string `json:"category"`
	Message  string `json:"message"`
}

// Error categories used by the catalog.
const (
	ErrorCategoryProtocol   = "protocol"
	ErrorCategoryAuth       = "auth"
	ErrorCategoryFilesystem = "filesystem"
	ErrorCategoryLSP        = "lsp"
	ErrorCategorySession    = "session"
	ErrorCategoryInstaller  = "installer"
	ErrorCategoryTerminal   = "terminal"
	ErrorCategoryTask       = "task"
)

// errorCodeCatalog is the single source of truth for code-to-message mapping.
// The README error-code table mirrors this list.
var errorCodeCatalog = []ErrorCodeSpec{
	{CodeInvalidRequest, ErrorCategoryProtocol, "The request is invalid."},
	{CodeUnsupportedAction, ErrorCategoryProtocol, "The requested action is not supported by this channel."},
	{CodeUnsupportedChannel, ErrorCategoryProtocol, "The requested channel is not supported."},
	{CodeFeatureDisabled, ErrorCategoryProtocol, "This feature is disabled in the agent configuration."},
	{CodeInternal, ErrorCategoryProtocol, "The agent encountered an internal error."},
	{CodeCanceled, ErrorCategoryProtocol, "The request was canceled."},
	{CodeUnauthorized, ErrorCategoryAuth, "Missing or invalid Bearer token."},
	{CodeRateLimited, ErrorCategoryAuth, "Too many failed authentication attempts. Try again later."},
	{CodeInvalidPath, ErrorCategoryFilesystem, "The supplied path is invalid."},
	{CodeOutsideWorkspace, ErrorCategoryFilesystem, "The resolved path is outside the workspace root."},
	{CodeNotFound, ErrorCategoryFilesystem, "The requested resource was not found."},
	{CodeAlreadyExists, ErrorCategoryFilesystem, "The target already exists."},
	{CodeInvalidEncoding, ErrorCategoryFilesystem, "The requested encoding is invalid or the content cannot be decoded."},
	{CodeFileTooLarge, ErrorCategoryFilesystem, "The file exceeds the configured size limit."},
	{CodeIsDirectory, ErrorCategoryFilesystem, "The path is a directory."},
	{CodeNotDirectory, ErrorCategoryFilesystem, "The path is not a directory."},
	{CodeWatchExists, ErrorCategoryFilesystem, "A filesystem watch with this id already exists."},
	{CodeWatchNotFound, ErrorCategoryFilesystem, "No filesystem watch exists with this id."},
	{CodeWatchError, ErrorCategoryFilesystem, "The filesystem watcher reported an error."},
	{CodePermissionDenied, ErrorCategoryFilesystem, "Permission to access the path was denied."},
	{CodeIOError, ErrorCategoryFilesystem, "A filesystem operation failed."},
	{CodeInvalidLanguage, ErrorCategoryLSP, "The requested language is not supported."},
	{CodeServerNotFound, ErrorCategoryLSP, "The language server executable was not found."},
	{CodeSessionExists, ErrorCategorySession, "A session with this id already exists."},
	{CodeSessionNotFound, ErrorCategorySession, "No session exists with this id."},
	{CodeClosed, ErrorCategorySession, "The relevant manager or pool is closed."},
	{CodePoolLimitReached, ErrorCategoryLSP, "The maximum number of LSP processes for this connection has been reached."},
	{CodeStartFailed, ErrorCategorySession, "The process could not be started."},
	{CodeWriteFailed, ErrorCategorySession, "Data could not be written to the process."},
	{CodeNotInstalled, ErrorCategoryInstaller, "The language server is not installed in the managed directory."},
	{CodeInstallFailed, ErrorCategoryInstaller, "The language server installation failed."},
	{CodeMissingToolchain, ErrorCategoryInstaller, "A required build or package tool is not installed."},
	{CodeUnsupportedTarget, ErrorCategoryInstaller, "The current OS/architecture is not supported by this operation."},
	{CodeDownloadFailed, ErrorCategoryInstaller, "The download failed."},
	{CodeUnsafeArchive, ErrorCategoryInstaller, "The archive contains an unsafe path or link."},
	{CodeCommandNotFound, ErrorCategoryTask, "The command was not found or is not executable."},
	{CodeResizeFailed, ErrorCategoryTerminal, "The terminal could not be resized."},
	{CodeLSPError, ErrorCategoryLSP, "The language server reported an error."},
}

// ErrorCodeSpecs returns a stable, sorted copy of the error-code catalog.
func ErrorCodeSpecs() []ErrorCodeSpec {
	result := append([]ErrorCodeSpec(nil), errorCodeCatalog...)
	sort.Slice(result, func(i, j int) bool { return result[i].Code < result[j].Code })
	return result
}

// DefaultErrorMessage returns the catalog's default English message for a code.
// Unknown codes receive a generic English message rather than an empty string.
func DefaultErrorMessage(code string) string {
	for _, spec := range errorCodeCatalog {
		if spec.Code == code {
			return spec.Message
		}
	}
	return "An unknown error occurred."
}

// ErrorInfoFor returns a complete ErrorInfo using the default English message.
func ErrorInfoFor(code string) ErrorInfo {
	return ErrorInfo{Code: code, Message: DefaultErrorMessage(code)}
}
