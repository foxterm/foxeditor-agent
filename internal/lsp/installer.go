// Package lsp provides the language server registry, installer, and process pool.
//
// The installer only writes managed content to ~/.foxeditor/lsp:
//   - bin/     stable launch wrapper scripts (second level in lookup priority)
//   - npm/     isolated npm prefixes for Node-based language servers
//   - servers/ complete distributions or standalone native packages extracted from archives (keeps adjacent resources required at runtime)
//   - tmp/     temporary directory for downloads and extraction
package lsp

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
	"github.com/foxterm/foxeditor-agent/internal/shellenv"
)

// InstallMethod is the installation strategy for a language server.
type InstallMethod string

// Supported built-in installation strategies.
const (
	MethodGoInstall InstallMethod = "go-install"
	MethodNPM       InstallMethod = "npm"
	// MethodNPMPackage downloads an official platform package from the npm registry and extracts
	// its standalone executable. It does not invoke npm or require Node.js at install or run time.
	MethodNPMPackage    InstallMethod = "npm-package"
	MethodGitHubRelease InstallMethod = "github-release"
)

// Stable error codes. The server and CLI use these codes to decide responses and exit hints.
const (
	CodeInvalidLanguage   = protocol.CodeInvalidLanguage
	CodeServerNotFound    = protocol.CodeServerNotFound
	CodeInvalidRequest    = protocol.CodeInvalidRequest
	CodeSessionExists     = protocol.CodeSessionExists
	CodeSessionNotFound   = protocol.CodeSessionNotFound
	CodePoolClosed        = protocol.CodeClosed
	CodePoolLimit         = protocol.CodePoolLimitReached
	CodeStartFailed       = protocol.CodeStartFailed
	CodeWriteFailed       = protocol.CodeWriteFailed
	CodeNotInstalled      = protocol.CodeNotInstalled
	CodeInstallFailed     = protocol.CodeInstallFailed
	CodeMissingToolchain  = protocol.CodeMissingToolchain
	CodeUnsupportedTarget = protocol.CodeUnsupportedTarget
	CodeDownloadFailed    = protocol.CodeDownloadFailed
	CodeUnsafeArchive     = protocol.CodeUnsafeArchive
)

// Error is a language server error carrying a stable error code.
type Error struct {
	Code    string
	Message string
}

// Error implements the error interface.
func (e *Error) Error() string { return e.Message }

func newLSPError(code, format string, args ...any) error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Definition describes the metadata and installation method of a supported language server.
type Definition struct {
	// ID is the canonical language identifier, for example go or typescript.
	ID string `json:"language"`
	// Name is the display name.
	Name string `json:"name"`
	// Description is a short description.
	Description string `json:"description"`
	// Binary is the default LSP executable name.
	Binary string `json:"binary"`
	// DefaultArgs are the default arguments appended at startup.
	DefaultArgs []string `json:"defaultArgs"`
	// Method is the installation strategy.
	Method InstallMethod `json:"method"`
	// Packages is the list of go install targets or pinned npm packages.
	Packages []string `json:"packages,omitempty"`
	// NativePackages maps GOOS/GOARCH to exact npm package specs (name@version) that ship a
	// standalone executable. The tarball is downloaded from the npm registry and extracted.
	NativePackages map[string]string `json:"-"`
	// Entry is the path of the executable inside the extracted package for MethodNPMPackage.
	Entry string `json:"-"`
	// ManagedOnly disables PATH lookup. Use it when the executable name can collide with a
	// globally installed tool that does not provide the required LSP entry point.
	ManagedOnly bool `json:"-"`
	// Repo is the GitHub Releases repository (owner/name).
	Repo string `json:"repo,omitempty"`
	// Binaries are all command names that must be exposed in bin/ after installation.
	Binaries []string `json:"binaries"`
	// Requirements describes the system tools required before installation.
	Requirements []string `json:"requirements"`
	// LegacyBinaries are wrapper names written by earlier releases. Install and uninstall remove
	// them so an upgrade cannot keep resolving an obsolete launch script.
	LegacyBinaries []string `json:"-"`
}

// registry stores built-in language definitions in stable order. The six core servers ship as
// native executables: go-install, an official GitHub Release, or an official npm platform package
// that is downloaded as a tarball and extracted without npm or Node.js. The remaining servers are
// Node-based and installed through npm into isolated prefixes.
var registry = []Definition{
	{
		ID: "go", Name: "Go", Description: "official gopls Go language server",
		Binary: "gopls", Method: MethodGoInstall,
		Packages: []string{"golang.org/x/tools/gopls@latest"},
		Binaries: []string{"gopls"}, Requirements: []string{"Go toolchain"},
	},
	{
		ID: "typescript", Name: "TypeScript / JavaScript", Description: "official TypeScript native language server (tsc --lsp --stdio, pull diagnostics)",
		Binary: "tsc", DefaultArgs: []string{"--lsp", "--stdio"}, Method: MethodNPMPackage,
		NativePackages: map[string]string{
			"darwin/arm64": "@typescript/typescript-darwin-arm64@7.1.2",
			"darwin/amd64": "@typescript/typescript-darwin-x64@7.1.2",
			"linux/amd64":  "@typescript/typescript-linux-x64@7.1.2",
			"linux/arm64":  "@typescript/typescript-linux-arm64@7.1.2",
		},
		Entry: "lib/tsc", Binaries: []string{"tsc"}, ManagedOnly: true,
		LegacyBinaries: []string{"typescript-language-server"},
		Requirements:   []string{"Network access (downloads the official TypeScript platform package)"},
	},
	{
		ID: "php", Name: "PHP", Description: "Intelephense PHP language server",
		Binary: "intelephense", DefaultArgs: []string{"--stdio"}, Method: MethodNPM,
		Packages: []string{"intelephense@1.18.5"}, Binaries: []string{"intelephense"},
		Requirements: []string{"Node.js", "npm"},
	},
	{
		ID: "python", Name: "Python (ty)", Description: "Astral ty Python type checker and language server",
		Binary: "ty", DefaultArgs: []string{"server"}, Method: MethodGitHubRelease,
		Repo: "astral-sh/ty", Binaries: []string{"ty"},
		LegacyBinaries: []string{"pyright", "pyright-langserver"},
		Requirements:   []string{"Network access (downloads from GitHub)"},
	},
	{
		ID: "rust", Name: "Rust", Description: "official rust-analyzer GitHub Releases binary",
		Binary: "rust-analyzer", Method: MethodGitHubRelease,
		Repo: "rust-lang/rust-analyzer", Binaries: []string{"rust-analyzer"},
		Requirements: []string{"Network access (downloads from GitHub)"},
	},
	{
		ID: "cpp", Name: "C / C++", Description: "official clangd distribution",
		Binary: "clangd", Method: MethodGitHubRelease,
		Repo: "clangd/clangd", Binaries: []string{"clangd"},
		Requirements: []string{"Network access; Linux arm64 uses system clangd because official archives are x86_64"},
	},
	{
		ID: "lua", Name: "Lua", Description: "official LuaLS Lua language server full distribution",
		Binary: "lua-language-server", Method: MethodGitHubRelease,
		Repo: "LuaLS/lua-language-server", Binaries: []string{"lua-language-server"},
		Requirements: []string{"Network access (downloads from GitHub)"},
	},
	{
		ID: "bash", Name: "Bash / Shell", Description: "Bash Language Server for shell scripts",
		Binary: "bash-language-server", DefaultArgs: []string{"start"}, Method: MethodNPM,
		Packages: []string{"bash-language-server@5.8.1"}, Binaries: []string{"bash-language-server"},
		Requirements: []string{"Node.js", "npm"},
	},
	{
		ID: "yaml", Name: "YAML", Description: "YAML Language Server",
		Binary: "yaml-language-server", DefaultArgs: []string{"--stdio"}, Method: MethodNPM,
		Packages: []string{"yaml-language-server@2.0.0"}, Binaries: []string{"yaml-language-server"},
		Requirements: []string{"Node.js", "npm"},
	},
	{
		ID: "json", Name: "JSON", Description: "VS Code JSON language server for JSON and JSONC",
		Binary: "vscode-json-language-server", DefaultArgs: []string{"--stdio"}, Method: MethodNPM,
		Packages: []string{"vscode-langservers-extracted@4.10.0"}, Binaries: []string{"vscode-json-language-server"},
		Requirements: []string{"Node.js", "npm"},
	},
	{
		ID: "html", Name: "HTML", Description: "VS Code HTML language server",
		Binary: "vscode-html-language-server", DefaultArgs: []string{"--stdio"}, Method: MethodNPM,
		Packages: []string{"vscode-langservers-extracted@4.10.0"}, Binaries: []string{"vscode-html-language-server"},
		Requirements: []string{"Node.js", "npm"},
	},
	{
		ID: "css", Name: "CSS / SCSS / LESS", Description: "VS Code CSS language server",
		Binary: "vscode-css-language-server", DefaultArgs: []string{"--stdio"}, Method: MethodNPM,
		Packages: []string{"vscode-langservers-extracted@4.10.0"}, Binaries: []string{"vscode-css-language-server"},
		Requirements: []string{"Node.js", "npm"},
	},
	{
		ID: "markdown", Name: "Markdown", Description: "VS Code Markdown language server",
		Binary: "vscode-markdown-language-server", DefaultArgs: []string{"--stdio"}, Method: MethodNPM,
		Packages: []string{"vscode-langservers-extracted@4.10.0"}, Binaries: []string{"vscode-markdown-language-server"},
		Requirements: []string{"Node.js", "npm"},
	},
	{
		ID: "dockerfile", Name: "Dockerfile", Description: "Dockerfile language server",
		Binary: "docker-langserver", DefaultArgs: []string{"--stdio"}, Method: MethodNPM,
		Packages: []string{"dockerfile-language-server-nodejs@0.15.0"}, Binaries: []string{"docker-langserver"},
		Requirements: []string{"Node.js", "npm"},
	},
	{
		ID: "vue", Name: "Vue", Description: "Vue Language Server (Volar)",
		Binary: "vue-language-server", DefaultArgs: []string{"--stdio"}, Method: MethodNPM,
		Packages: []string{"@vue/language-server@3.4.5"}, Binaries: []string{"vue-language-server"},
		Requirements: []string{"Node.js", "npm"},
	},
	{
		ID: "svelte", Name: "Svelte", Description: "Svelte Language Server",
		Binary: "svelteserver", DefaultArgs: []string{"--stdio"}, Method: MethodNPM,
		Packages: []string{"svelte-language-server@0.19.3"}, Binaries: []string{"svelteserver"},
		Requirements: []string{"Node.js", "npm"},
	},
	{
		ID: "graphql", Name: "GraphQL", Description: "GraphQL Language Server",
		Binary: "graphql-lsp", DefaultArgs: []string{"server", "-m", "stream"}, Method: MethodNPM,
		Packages: []string{"graphql-language-service-cli@5.0.0"}, Binaries: []string{"graphql-lsp"},
		Requirements: []string{"Node.js", "npm"},
	},
	{
		ID: "prisma", Name: "Prisma", Description: "Prisma Language Server",
		Binary: "prisma-language-server", DefaultArgs: []string{"--stdio"}, Method: MethodNPM,
		Packages: []string{"@prisma/language-server@31.13.0"}, Binaries: []string{"prisma-language-server"},
		Requirements: []string{"Node.js", "npm"},
	},
	{
		ID: "vim", Name: "Vimscript", Description: "Vim Language Server",
		Binary: "vim-language-server", DefaultArgs: []string{"--stdio"}, Method: MethodNPM,
		Packages: []string{"vim-language-server@2.3.1"}, Binaries: []string{"vim-language-server"},
		Requirements: []string{"Node.js", "npm"},
	},
	{
		ID: "sql", Name: "SQL", Description: "SQL Language Server",
		Binary: "sql-language-server", DefaultArgs: []string{"up", "--method", "stdio"}, Method: MethodNPM,
		// sql-language-server 1.7.1 requires vscode-languageserver-protocol/lib/common/protocol,
		// which the 3.18+ exports map no longer exposes. Pin the last compatible release.
		Packages: []string{"sql-language-server@1.7.1", "vscode-languageserver-protocol@3.17.5"}, Binaries: []string{"sql-language-server"},
		Requirements: []string{"Node.js", "npm"},
	},
}

// languageAliases maps common shorthand forms to canonical language IDs.
var languageAliases = map[string]string{
	"golang":        "go",
	"ts":            "typescript",
	"js":            "typescript",
	"javascript":    "typescript",
	"py":            "python",
	"python3":       "python",
	"rs":            "rust",
	"c":             "cpp",
	"c++":           "cpp",
	"cc":            "cpp",
	"cxx":           "cpp",
	"sh":            "bash",
	"shell":         "bash",
	"shellscript":   "bash",
	"yml":           "yaml",
	"jsonc":         "json",
	"htm":           "html",
	"xhtml":         "html",
	"scss":          "css",
	"less":          "css",
	"md":            "markdown",
	"docker":        "dockerfile",
	"containerfile": "dockerfile",
	"gql":           "graphql",
	"vimscript":     "vim",
}

// languageAliasIndex lists the accepted aliases for each canonical language. Clients use it to
// map their editor language identifiers to an agent language without hardcoding the mapping.
var languageAliasIndex = func() map[string][]string {
	index := make(map[string][]string)
	for alias, canonical := range languageAliases {
		index[canonical] = append(index[canonical], alias)
	}
	for canonical := range index {
		sort.Strings(index[canonical])
	}
	return index
}()

var registryIndex = func() map[string]int {
	index := make(map[string]int, len(registry))
	for i, def := range registry {
		index[def.ID] = i
	}
	return index
}()

// cloneDefinition copies slice fields so callers cannot modify registry internal state.
func cloneDefinition(def Definition) Definition {
	def.DefaultArgs = append([]string(nil), def.DefaultArgs...)
	def.Packages = append([]string(nil), def.Packages...)
	def.Binaries = append([]string(nil), def.Binaries...)
	def.Requirements = append([]string(nil), def.Requirements...)
	def.LegacyBinaries = append([]string(nil), def.LegacyBinaries...)
	if def.NativePackages != nil {
		packages := make(map[string]string, len(def.NativePackages))
		for platform, spec := range def.NativePackages {
			packages[platform] = spec
		}
		def.NativePackages = packages
	}
	return def
}

// NormalizeLanguage normalizes a language identifier or alias to a canonical ID.
func NormalizeLanguage(language string) (string, bool) {
	key := strings.ToLower(strings.TrimSpace(language))
	if alias, ok := languageAliases[key]; ok {
		key = alias
	}
	_, ok := registryIndex[key]
	return key, ok
}

// DefinitionFor returns a copy of the registration for the specified language.
func DefinitionFor(language string) (Definition, bool) {
	canonical, ok := NormalizeLanguage(language)
	if !ok {
		return Definition{}, false
	}
	return cloneDefinition(registry[registryIndex[canonical]]), true
}

// Definitions returns copies of all language definitions in built-in order.
func Definitions() []Definition {
	result := make([]Definition, 0, len(registry))
	for _, def := range registry {
		result = append(result, cloneDefinition(def))
	}
	return result
}

// Progress is an installation progress event. Done true means installation has finished (success or failure).
type Progress struct {
	Language string `json:"language"`
	Percent  int    `json:"percent"`
	Status   string `json:"status"`
	Done     bool   `json:"done,omitempty"`
	Error    string `json:"error,omitempty"`
}

// InstallResult is the response payload after a successful installation.
type InstallResult struct {
	OK       bool     `json:"ok"`
	Language string   `json:"language"`
	Binary   string   `json:"binary"`
	Path     string   `json:"path"`
	Binaries []string `json:"binaries"`
}

// UninstallResult is the response payload after a successful uninstallation.
type UninstallResult struct {
	OK        bool     `json:"ok"`
	Language  string   `json:"language"`
	Removed   bool     `json:"removed"`
	RemovedAt []string `json:"removedPaths"`
}

// LanguageStatus summarizes a language's managed state and final resolution result, for lsp list and doctor.
type LanguageStatus struct {
	Language     string   `json:"language"`
	Aliases      []string `json:"aliases,omitempty"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Binary       string   `json:"binary"`
	Method       string   `json:"method"`
	Installed    bool     `json:"installed"`
	Available    bool     `json:"available"`
	Source       string   `json:"source,omitempty"`
	Path         string   `json:"path,omitempty"`
	DefaultArgs  []string `json:"defaultArgs,omitempty"`
	Requirements []string `json:"requirements,omitempty"`
	Repo         string   `json:"repo,omitempty"`
}

// Installer downloads, extracts, links, and uninstalls managed language servers. It holds no session state
// and can be used concurrently by multiple connections in the same process.
type Installer struct {
	root       string
	binDir     string
	npmDir     string
	serversDir string
	tmpDir     string
	pathCache  shellenv.PathCache
	httpClient *http.Client
}

// NewInstaller creates an installer. When root is empty, ~/.foxeditor/lsp is used.
func NewInstaller(root string) *Installer {
	if strings.TrimSpace(root) == "" {
		root = filepath.Join(shellenv.Home(), ".foxeditor", "lsp")
	}
	abs, err := filepath.Abs(root)
	if err == nil {
		root = abs
	}
	root = filepath.Clean(root)
	return &Installer{
		root:       root,
		binDir:     filepath.Join(root, "bin"),
		npmDir:     filepath.Join(root, "npm"),
		serversDir: filepath.Join(root, "servers"),
		tmpDir:     filepath.Join(root, "tmp"),
		httpClient: &http.Client{Transport: http.DefaultTransport},
	}
}

// Root returns the managed root directory.
func (in *Installer) Root() string { return in.root }

// BinDir returns the executable wrapper script directory.
func (in *Installer) BinDir() string { return in.binDir }

// languageInstallLock is a channel lock serialized per language. Using a channel instead of sync.Mutex
// allows waiting for the lock to respond to connection close/context cancellation.
type languageInstallLock chan struct{}

var installLocks sync.Map // map[string]languageInstallLock

func acquireInstallLock(ctx context.Context, language string) (func(), error) {
	value, _ := installLocks.LoadOrStore(language, make(languageInstallLock, 1))
	lock := value.(languageInstallLock)
	select {
	case lock <- struct{}{}:
		var once sync.Once
		return func() { once.Do(func() { <-lock }) }, nil
	case <-ctx.Done():
		return nil, newLSPError(CodeInstallFailed, "Canceled while waiting for the install lock: %v", ctx.Err())
	}
}

// progressEmitter constructs the progress callback and guarantees monotonically increasing percentages.
func progressEmitter(language string, callback func(Progress)) (emit func(int, string), finish func(string), fail func(error)) {
	last := 0
	send := func(percent int, status string, done bool, errText string) {
		if percent < last {
			percent = last
		}
		if percent > 100 {
			percent = 100
		}
		last = percent
		if callback != nil {
			callback(Progress{Language: language, Percent: percent, Status: status, Done: done, Error: errText})
		}
	}
	return func(percent int, status string) {
			send(percent, status, false, "")
		}, func(status string) {
			send(100, status, true, "")
		}, func(err error) {
			send(last, "Installation failed: "+err.Error(), true, err.Error())
		}
}

// Install installs or updates the specified language server. Concurrent installs of the same language are serialized;
// progress is reported in real time via callback. After installation, launch scripts are in ~/.foxeditor/lsp/bin.
func (in *Installer) Install(ctx context.Context, language string, callback func(Progress)) (InstallResult, error) {
	def, ok := DefinitionFor(language)
	if !ok {
		return InstallResult{}, newLSPError(CodeInvalidLanguage, "Unsupported language: %q", language)
	}
	emit, finish, fail := progressEmitter(def.ID, callback)
	emit(0, "Waiting for a same-language installation task")
	release, err := acquireInstallLock(ctx, def.ID)
	if err != nil {
		fail(err)
		return InstallResult{}, err
	}
	defer release()
	if err := ctx.Err(); err != nil {
		wrapped := newLSPError(CodeInstallFailed, "Installation canceled: %v", err)
		fail(wrapped)
		return InstallResult{}, wrapped
	}
	if err := os.MkdirAll(in.binDir, 0o755); err != nil {
		wrapped := newLSPError(CodeInstallFailed, "Failed to create managed bin directory: %v", err)
		fail(wrapped)
		return InstallResult{}, wrapped
	}
	if err := os.MkdirAll(in.tmpDir, 0o755); err != nil {
		wrapped := newLSPError(CodeInstallFailed, "Failed to create installation temp directory: %v", err)
		fail(wrapped)
		return InstallResult{}, wrapped
	}

	emit(2, "Starting installation of "+def.Name+" ("+def.Binary+")")
	switch def.Method {
	case MethodGoInstall:
		err = in.installGo(ctx, def, emit)
	case MethodNPM:
		err = in.installNPM(ctx, def, emit)
	case MethodNPMPackage:
		err = in.installNPMPackage(ctx, def, emit)
	case MethodGitHubRelease:
		err = in.installRelease(ctx, def, emit)
	default:
		err = newLSPError(CodeInstallFailed, "Unknown installation method: %s", def.Method)
	}
	if err == nil {
		err = in.verifyInstalled(def)
	}
	if err != nil {
		fail(err)
		return InstallResult{}, err
	}
	in.removeLegacyContent(def)
	finish("Installation complete")
	primary, _ := in.managedBinaryPath(def)
	return InstallResult{
		OK:       true,
		Language: def.ID,
		Binary:   def.Binary,
		Path:     primary,
		Binaries: append([]string(nil), def.Binaries...),
	}, nil
}

// verifyInstalled checks that all promised commands exist and are executable.
func (in *Installer) verifyInstalled(def Definition) error {
	for _, name := range def.Binaries {
		path := filepath.Join(in.binDir, name)
		if !shellenv.IsExecutable(path) {
			return newLSPError(CodeInstallFailed, "Executable not found after installation: %s", path)
		}
	}
	if def.Method == MethodGitHubRelease {
		// The main command must be provided by the wrapper script or a direct binary.
		if !shellenv.IsExecutable(filepath.Join(in.binDir, def.Binary)) {
			return newLSPError(CodeInstallFailed, "Main program not found after installation: %s", def.Binary)
		}
	}
	return nil
}

// managedBinaryPath returns the wrapper script path that should exist in bin/ for archive-based languages.
func (in *Installer) managedBinaryPath(def Definition) (string, bool) {
	path := filepath.Join(in.binDir, def.Binary)
	return path, shellenv.IsExecutable(path)
}

// installGo runs go install and points GOBIN at the managed bin directory.
func (in *Installer) installGo(ctx context.Context, def Definition, emit func(int, string)) error {
	goPath, err := in.requireTool(ctx, "go")
	if err != nil {
		return err
	}
	if len(def.Packages) == 0 {
		return newLSPError(CodeInstallFailed, "Language %s has no Go install target", def.ID)
	}
	emit(8, "Found Go: "+goPath)
	env := in.environment(ctx)
	env = shellenv.BuildEnv(env, map[string]string{"GOBIN": in.binDir})
	target := def.Packages[0]
	emit(12, "Running go install "+target)
	_, runErr := runStreamingCommand(ctx, goPath, []string{"install", target}, in.tmpDir, env, func(line string) {
		emit(45, "go: "+line)
	})
	if runErr != nil {
		return newLSPError(CodeInstallFailed, "go install failed: %v", runErr)
	}
	// Some Go versions overwrite an older version that already exists in GOBIN; this only checks existence.
	if !shellenv.IsExecutable(filepath.Join(in.binDir, def.Binary)) {
		return newLSPError(CodeInstallFailed, "%s not found after go install", filepath.Join(in.binDir, def.Binary))
	}
	emit(92, "gopls written to "+filepath.Join(in.binDir, def.Binary))
	return nil
}

// installNPM installs a Node-based language server into an isolated npm prefix. The prefix is
// staged first and becomes visible only after the whole install succeeds.
func (in *Installer) installNPM(ctx context.Context, def Definition, emit func(int, string)) error {
	npmPath, err := in.requireTool(ctx, "npm")
	if err != nil {
		return err
	}
	nodePath, err := in.requireTool(ctx, "node")
	if err != nil {
		return err
	}
	emit(8, "Found npm: "+npmPath+", node: "+nodePath)
	prefix, err := os.MkdirTemp(in.tmpDir, "npm-"+def.ID+"-*")
	if err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create isolated npm directory: %v", err)
	}
	cleanupPrefix := true
	defer func() {
		if cleanupPrefix {
			_ = os.RemoveAll(prefix)
		}
	}()
	args := []string{
		"install",
		"--prefix", prefix,
		"--no-audit",
		"--no-fund",
		"--save-exact",
	}
	args = append(args, def.Packages...)
	emit(15, "npm install --prefix <isolated> "+strings.Join(def.Packages, " "))
	env := in.environment(ctx)
	_, runErr := runStreamingCommand(ctx, npmPath, args, in.tmpDir, env, func(line string) {
		emit(50, "npm: "+line)
	})
	if runErr != nil {
		return newLSPError(CodeInstallFailed, "npm install failed: %v", runErr)
	}
	binDir := filepath.Join(prefix, "node_modules", ".bin")
	for _, name := range def.Binaries {
		if !shellenv.IsExecutable(filepath.Join(binDir, name)) {
			return newLSPError(CodeInstallFailed, "Missing executable after npm install: %s", name)
		}
	}
	finalDir := filepath.Join(in.npmDir, def.ID)
	if err := os.MkdirAll(in.npmDir, 0o755); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create managed npm directory: %v", err)
	}
	emit(78, "Moving isolated installation to "+finalDir)
	if err := replaceDir(prefix, finalDir); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to replace npm installation directory: %v", err)
	}
	cleanupPrefix = false
	emit(88, "Creating managed bin launch scripts")
	for _, name := range def.Binaries {
		target := filepath.Join(finalDir, "node_modules", ".bin", name)
		if err := writeCommandWrapper(in.binDir, name, target); err != nil {
			return newLSPError(CodeInstallFailed, "Failed to create %s launch script: %v", name, err)
		}
	}
	emit(95, "npm installation complete: "+strings.Join(def.Packages, ", "))
	return nil
}

// installNPMPackage downloads the official platform package from the npm registry and extracts
// its standalone executable. npm and Node.js are not involved: the registry only hosts the
// tarball. The tarball is verified against npm's integrity value before anything is extracted.
func (in *Installer) installNPMPackage(ctx context.Context, def Definition, emit func(int, string)) error {
	platform := runtime.GOOS + "/" + runtime.GOARCH
	spec, ok := def.NativePackages[platform]
	if !ok {
		return newLSPError(CodeUnsupportedTarget, "%s is not available for %s", def.Name, platform)
	}
	name, version, err := splitPackageSpec(spec)
	if err != nil {
		return newLSPError(CodeInstallFailed, "Invalid package specification for %s: %v", def.ID, err)
	}
	if strings.TrimSpace(def.Entry) == "" {
		return newLSPError(CodeInstallFailed, "%s has no executable entry path", def.ID)
	}
	emit(5, "Resolving "+name+"@"+version)
	metadataCtx, cancelMetadata := context.WithTimeout(ctx, 30*time.Second)
	defer cancelMetadata()
	metadata, err := fetchNPMPackageMetadata(metadataCtx, in.httpClient, name, version)
	if err != nil {
		return newLSPError(CodeDownloadFailed, "Failed to resolve %s@%s: %v", name, version, err)
	}
	tarballURL, parseErr := url.Parse(metadata.Dist.Tarball)
	if parseErr != nil || tarballURL.Scheme != "https" {
		return newLSPError(CodeDownloadFailed, "Registry returned an insecure tarball URL for %s@%s", name, version)
	}
	emit(8, "Latest package: "+name+"@"+version)
	downloadDir, err := os.MkdirTemp(in.tmpDir, "npm-package-download-*")
	if err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create download directory: %v", err)
	}
	defer os.RemoveAll(downloadDir)
	downloaded, err := in.downloadFirst(ctx, []string{metadata.Dist.Tarball}, downloadDir, 10, 70, emit)
	if err != nil {
		return err
	}
	emit(72, "Verifying package integrity")
	if err := verifyFileIntegrity(downloaded, metadata.Dist.Integrity, metadata.Dist.Shasum); err != nil {
		return newLSPError(CodeDownloadFailed, "Integrity check failed for %s@%s: %v", name, version, err)
	}
	emit(76, "Extracting "+name)
	staged, err := os.MkdirTemp(in.tmpDir, def.ID+"-stage-*")
	if err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create extraction directory: %v", err)
	}
	defer os.RemoveAll(staged)
	if err := extractTarGz(downloaded, staged); err != nil {
		return newLSPError(CodeUnsafeArchive, "Failed to extract %s: %v", name, err)
	}
	packageRoot := filepath.Join(staged, "package")
	if info, statErr := os.Stat(packageRoot); statErr != nil || !info.IsDir() {
		return newLSPError(CodeInstallFailed, "%s package has no package/ directory: %v", name, statErr)
	}
	entry := filepath.Join(packageRoot, filepath.FromSlash(def.Entry))
	entryInfo, statErr := os.Stat(entry)
	if statErr != nil || entryInfo.IsDir() {
		return newLSPError(CodeInstallFailed, "%s package is missing executable %s: %v", name, def.Entry, statErr)
	}
	if chmodErr := os.Chmod(entry, 0o755); chmodErr != nil {
		return newLSPError(CodeInstallFailed, "Failed to set executable permissions on %s: %v", def.Entry, chmodErr)
	}
	finalDir := filepath.Join(in.serversDir, def.ID)
	if err := os.MkdirAll(in.serversDir, 0o755); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create servers directory: %v", err)
	}
	emit(85, "Moving native package to "+finalDir)
	if err := replaceDir(packageRoot, finalDir); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to replace native package directory: %v", err)
	}
	target := filepath.Join(finalDir, filepath.FromSlash(def.Entry))
	if err := os.Chmod(target, 0o755); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to set executable permissions on %s: %v", target, err)
	}
	emit(92, "Creating managed bin launch scripts")
	for _, wrapperName := range def.Binaries {
		if err := writeCommandWrapper(in.binDir, wrapperName, target); err != nil {
			return newLSPError(CodeInstallFailed, "Failed to create %s launch script: %v", wrapperName, err)
		}
	}
	emit(96, name+"@"+version+" installed")
	return nil
}

// npmPackageMetadata is the subset of the npm registry document required to install a package.
type npmPackageMetadata struct {
	Dist struct {
		Tarball   string `json:"tarball"`
		Integrity string `json:"integrity"`
		Shasum    string `json:"shasum"`
	} `json:"dist"`
}

// splitPackageSpec separates an exact name@version package specification. The last '@' is the
// separator so scoped packages such as @typescript/typescript-darwin-arm64@7.1.2 work.
func splitPackageSpec(spec string) (name, version string, err error) {
	trimmed := strings.TrimSpace(spec)
	at := strings.LastIndex(trimmed, "@")
	if at <= 0 || at == len(trimmed)-1 {
		return "", "", fmt.Errorf("expected name@version, got %q", spec)
	}
	return trimmed[:at], trimmed[at+1:], nil
}

// npmPackageMetadataURL returns the npm registry document URL for an exact package version.
func npmPackageMetadataURL(name, version string) string {
	return "https://registry.npmjs.org/" + url.PathEscape(name) + "/" + url.PathEscape(version)
}

// fetchNPMPackageMetadata resolves the tarball location and integrity value for a package.
func fetchNPMPackageMetadata(ctx context.Context, client *http.Client, name, version string) (npmPackageMetadata, error) {
	var metadata npmPackageMetadata
	requestURL := npmPackageMetadataURL(name, version)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return metadata, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "foxeditor-agent")
	resp, err := client.Do(req)
	if err != nil {
		return metadata, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return metadata, &httpStatusError{Status: resp.StatusCode, URL: requestURL}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return metadata, err
	}
	if err := json.Unmarshal(body, &metadata); err != nil {
		return metadata, err
	}
	if strings.TrimSpace(metadata.Dist.Tarball) == "" {
		return metadata, errors.New("registry response has no tarball URL")
	}
	return metadata, nil
}

// verifyFileIntegrity verifies a downloaded package against npm's integrity value. The sha512
// entry is preferred and the legacy sha1 shasum is only used when integrity is absent.
func verifyFileIntegrity(path, integrity, shasum string) error {
	for _, value := range strings.Fields(integrity) {
		algorithm, encoded, ok := strings.Cut(value, "-")
		if !ok {
			continue
		}
		var digest hash.Hash
		switch algorithm {
		case "sha512":
			digest = sha512.New()
		case "sha256":
			digest = sha256.New()
		case "sha1":
			digest = sha1.New()
		default:
			continue
		}
		expected, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return fmt.Errorf("invalid %s integrity value: %w", algorithm, err)
		}
		actual, err := hashFile(path, digest)
		if err != nil {
			return err
		}
		if !bytes.Equal(actual, expected) {
			return fmt.Errorf("%s integrity mismatch", algorithm)
		}
		return nil
	}
	if shasum = strings.TrimSpace(shasum); shasum != "" {
		actual, err := hashFile(path, sha1.New())
		if err != nil {
			return err
		}
		if !strings.EqualFold(fmt.Sprintf("%x", actual), shasum) {
			return errors.New("sha1 shasum mismatch")
		}
		return nil
	}
	return errors.New("package has no supported integrity value")
}

// hashFile hashes a file with the supplied digest.
func hashFile(path string, digest hash.Hash) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if _, err := io.Copy(digest, file); err != nil {
		return nil, err
	}
	return digest.Sum(nil), nil
}

// removeLegacyContent deletes launch scripts and npm prefixes written by earlier releases. The
// agent owns the managed directories, so a failure here must not invalidate a successful install.
func (in *Installer) removeLegacyContent(def Definition) {
	for _, name := range def.LegacyBinaries {
		_ = os.Remove(filepath.Join(in.binDir, name))
	}
	if def.Method != MethodNPM {
		// A non-npm definition has no current npm prefix; any directory with this
		// language id is left over from an earlier npm-based install.
		_ = os.RemoveAll(filepath.Join(in.npmDir, def.ID))
	}
}

// installRelease selects the official release package or platform fallback per language.
func (in *Installer) installRelease(ctx context.Context, def Definition, emit func(int, string)) error {
	switch def.ID {
	case "rust":
		return in.installRust(ctx, def, emit)
	case "lua":
		return in.installLua(ctx, def, emit)
	case "cpp":
		return in.installClangd(ctx, def, emit)
	case "python":
		return in.installTy(ctx, def, emit)
	default:
		return newLSPError(CodeUnsupportedTarget, "Language %s has no available GitHub Release installation rule", def.ID)
	}
}

// rustTargetTriple returns the target triple used by the rust-analyzer release for GOOS/GOARCH.
func rustTargetTriple(goos, goarch string) (string, error) {
	switch goos + "/" + goarch {
	case "darwin/arm64":
		return "aarch64-apple-darwin", nil
	case "darwin/amd64":
		return "x86_64-apple-darwin", nil
	case "linux/amd64":
		return "x86_64-unknown-linux-gnu", nil
	case "linux/arm64":
		return "aarch64-unknown-linux-gnu", nil
	default:
		return "", newLSPError(CodeUnsupportedTarget, "rust-analyzer does not support %s/%s", goos, goarch)
	}
}

// rustAssetNames returns candidate file names for the rust-analyzer release.
func rustAssetNames(triple string) []string {
	return []string{
		"rust-analyzer-" + triple + ".gz",
		"rust-analyzer-" + triple + ".zip",
	}
}

// installRust fetches the release directly from latest/download. .gz is a single-file archive,
// while .zip is a distribution containing README/LICENSE; both formats keep the main program.
func (in *Installer) installRust(ctx context.Context, def Definition, emit func(int, string)) error {
	triple, err := rustTargetTriple(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return err
	}
	emit(5, "Target platform: "+runtime.GOOS+"/"+runtime.GOARCH+" ("+triple+")")
	candidates := rustAssetNames(triple)
	urls := make([]string, 0, len(candidates))
	for _, name := range candidates {
		urls = append(urls, "https://github.com/rust-lang/rust-analyzer/releases/latest/download/"+url.PathEscape(name))
	}
	downloadDir, err := os.MkdirTemp(in.tmpDir, "rust-analyzer-download-*")
	if err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create download directory: %v", err)
	}
	defer os.RemoveAll(downloadDir)
	downloaded, err := in.downloadFirst(ctx, urls, downloadDir, 10, 82, emit)
	if err != nil {
		return err
	}
	if strings.HasSuffix(downloaded, ".zip") {
		staged, err := os.MkdirTemp(in.tmpDir, "rust-analyzer-stage-*")
		if err != nil {
			return newLSPError(CodeInstallFailed, "Failed to create extraction directory: %v", err)
		}
		cleanupStage := true
		defer func() {
			if cleanupStage {
				_ = os.RemoveAll(staged)
			}
		}()
		if err := extractZip(downloaded, staged); err != nil {
			return newLSPError(CodeUnsafeArchive, "Failed to extract rust-analyzer: %v", err)
		}
		rel, err := findFile(staged, def.Binary)
		if err != nil {
			return newLSPError(CodeInstallFailed, "Release package is missing %s: %v", def.Binary, err)
		}
		finalDir := filepath.Join(in.serversDir, def.ID)
		if err := os.MkdirAll(in.serversDir, 0o755); err != nil {
			return newLSPError(CodeInstallFailed, "Failed to create servers directory: %v", err)
		}
		if err := replaceDir(staged, finalDir); err != nil {
			return newLSPError(CodeInstallFailed, "Failed to replace rust-analyzer directory: %v", err)
		}
		cleanupStage = false
		target := filepath.Join(finalDir, rel)
		if err := os.Chmod(target, 0o755); err != nil {
			return newLSPError(CodeInstallFailed, "Failed to set rust-analyzer executable permissions: %v", err)
		}
		emit(92, "Creating managed bin launch scripts")
		if err := writeCommandWrapper(in.binDir, def.Binary, target); err != nil {
			return newLSPError(CodeInstallFailed, "Failed to create rust-analyzer launch script: %v", err)
		}
		return nil
	}
	// .gz contains only a single binary; extract directly into bin using a temporary file for atomic replacement.
	emit(88, "Extracting rust-analyzer")
	tmpTarget, err := os.CreateTemp(in.binDir, ".rust-analyzer-*")
	if err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create temporary executable: %v", err)
	}
	tmpName := tmpTarget.Name()
	_ = tmpTarget.Close()
	if err := extractGzipToFile(downloaded, tmpName, 0o755); err != nil {
		_ = os.Remove(tmpName)
		return newLSPError(CodeInstallFailed, "Failed to extract rust-analyzer: %v", err)
	}
	finalPath := filepath.Join(in.binDir, def.Binary)
	if err := os.Rename(tmpName, finalPath); err != nil {
		_ = os.Remove(tmpName)
		return newLSPError(CodeInstallFailed, "Failed to install rust-analyzer: %v", err)
	}
	if err := os.Chmod(finalPath, 0o755); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to set rust-analyzer executable permissions: %v", err)
	}
	emit(95, "rust-analyzer written to "+finalPath)
	return nil
}

// tyTargetTriple returns the Astral ty release triple for GOOS/GOARCH.
func tyTargetTriple(goos, goarch string) (string, error) {
	switch goos + "/" + goarch {
	case "darwin/arm64":
		return "aarch64-apple-darwin", nil
	case "darwin/amd64":
		return "x86_64-apple-darwin", nil
	case "linux/amd64":
		return "x86_64-unknown-linux-gnu", nil
	case "linux/arm64":
		return "aarch64-unknown-linux-gnu", nil
	default:
		return "", newLSPError(CodeUnsupportedTarget, "ty does not support %s/%s", goos, goarch)
	}
}

// tyAssetNames returns candidate asset names for the ty release.
func tyAssetNames(triple string) []string {
	return []string{
		"ty-" + triple + ".tar.gz",
		"ty-" + triple + ".zip",
	}
}

// installTy downloads the official Astral ty binary. The full distribution is preserved because
// the binary sits next to its release metadata.
func (in *Installer) installTy(ctx context.Context, def Definition, emit func(int, string)) error {
	triple, err := tyTargetTriple(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return err
	}
	emit(5, "Target platform: "+runtime.GOOS+"/"+runtime.GOARCH+" ("+triple+")")
	tag, assets, err := latestGitHubRelease(ctx, def.Repo)
	if err != nil {
		return newLSPError(CodeDownloadFailed, "Failed to resolve latest ty version: %v", err)
	}
	emit(8, "Latest ty version: "+tag)
	names := tyAssetNames(triple)
	urls := releaseURLs(def.Repo, tag, assets, names)
	if len(urls) == 0 {
		return newLSPError(CodeUnsupportedTarget, "ty release %s has no asset matching %s", tag, triple)
	}
	downloadDir, err := os.MkdirTemp(in.tmpDir, "ty-download-*")
	if err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create download directory: %v", err)
	}
	defer os.RemoveAll(downloadDir)
	downloaded, err := in.downloadFirst(ctx, urls, downloadDir, 10, 80, emit)
	if err != nil {
		return err
	}
	emit(82, "Extracting ty distribution")
	staged, err := os.MkdirTemp(in.tmpDir, "ty-stage-*")
	if err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create extraction directory: %v", err)
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(staged)
		}
	}()
	if strings.HasSuffix(downloaded, ".zip") {
		err = extractZip(downloaded, staged)
	} else {
		err = extractTarGz(downloaded, staged)
	}
	if err != nil {
		return newLSPError(CodeUnsafeArchive, "Failed to extract ty: %v", err)
	}
	rel, err := findFile(staged, def.Binary)
	if err != nil {
		return newLSPError(CodeInstallFailed, "ty release package is missing %s: %v", def.Binary, err)
	}
	finalDir := filepath.Join(in.serversDir, def.ID)
	if err := os.MkdirAll(in.serversDir, 0o755); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create servers directory: %v", err)
	}
	if err := replaceDir(staged, finalDir); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to replace ty directory: %v", err)
	}
	cleanupStage = false
	target := filepath.Join(finalDir, rel)
	if err := os.Chmod(target, 0o755); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to set ty executable permissions: %v", err)
	}
	emit(92, "Creating managed bin launch scripts")
	if err := writeCommandWrapper(in.binDir, def.Binary, target); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create ty launch script: %v", err)
	}
	emit(96, "ty "+tag+" installed")
	return nil
}

// luaPlatform returns the platform tag used by the LuaLS release.
func luaPlatform(goos, goarch string) (string, error) {
	switch goos + "/" + goarch {
	case "darwin/arm64":
		return "darwin-arm64", nil
	case "darwin/amd64":
		return "darwin-x64", nil
	case "linux/amd64":
		return "linux-x64", nil
	case "linux/arm64":
		return "linux-arm64", nil
	default:
		return "", newLSPError(CodeUnsupportedTarget, "lua-language-server does not support %s/%s", goos, goarch)
	}
}

// luaAssetNames builds candidate LuaLS asset names from the latest tag and platform.
func luaAssetNames(tag, platform string) []string {
	trimmed := strings.TrimPrefix(tag, "v")
	names := []string{fmt.Sprintf("lua-language-server-%s-%s.tar.gz", trimmed, platform)}
	if trimmed != tag {
		names = append(names, fmt.Sprintf("lua-language-server-%s-%s.tar.gz", tag, platform))
	}
	return names
}

// installLua downloads and extracts the full LuaLS distribution. This server depends on adjacent
// files such as main.lua and locale, so the whole directory must be preserved and the wrapper script must invoke bin/lua-language-server inside the package.
func (in *Installer) installLua(ctx context.Context, def Definition, emit func(int, string)) error {
	platform, err := luaPlatform(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return err
	}
	emit(5, "Resolving latest LuaLS version ("+platform+")")
	tag, assets, err := latestGitHubRelease(ctx, def.Repo)
	if err != nil {
		return newLSPError(CodeDownloadFailed, "Failed to resolve latest LuaLS version: %v", err)
	}
	emit(8, "Latest LuaLS version: "+tag)
	names := luaAssetNames(tag, platform)
	urls := releaseURLs(def.Repo, tag, assets, names)
	if len(urls) == 0 {
		return newLSPError(CodeUnsupportedTarget, "LuaLS release %s has no asset matching %s", tag, platform)
	}
	downloadDir, err := os.MkdirTemp(in.tmpDir, "lua-download-*")
	if err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create download directory: %v", err)
	}
	defer os.RemoveAll(downloadDir)
	downloaded, err := in.downloadFirst(ctx, urls, downloadDir, 10, 80, emit)
	if err != nil {
		return err
	}
	emit(82, "Extracting LuaLS distribution")
	staged, err := os.MkdirTemp(in.tmpDir, "lua-stage-*")
	if err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create extraction directory: %v", err)
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(staged)
		}
	}()
	if err := extractTarGz(downloaded, staged); err != nil {
		return newLSPError(CodeUnsafeArchive, "Failed to extract LuaLS: %v", err)
	}
	rel, err := findFile(staged, def.Binary)
	if err != nil {
		return newLSPError(CodeInstallFailed, "LuaLS release package is missing %s: %v", def.Binary, err)
	}
	finalDir := filepath.Join(in.serversDir, def.ID)
	if err := os.MkdirAll(in.serversDir, 0o755); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create servers directory: %v", err)
	}
	if err := replaceDir(staged, finalDir); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to replace LuaLS directory: %v", err)
	}
	cleanupStage = false
	target := filepath.Join(finalDir, rel)
	if err := os.Chmod(target, 0o755); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to set LuaLS executable permissions: %v", err)
	}
	emit(92, "Creating managed bin launch scripts")
	if err := writeCommandWrapper(in.binDir, def.Binary, target); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create lua-language-server launch script: %v", err)
	}
	emit(96, "LuaLS "+tag+" installed")
	return nil
}

// clangdAssetNames returns candidate names for the official clangd release. The macOS archive is
// a universal binary; the Linux archive is currently x86_64 only, so Linux arm64 uses a system
// package instead.
func clangdAssetNames(tag, goos string) []string {
	prefix := "clangd-linux-"
	if goos == "darwin" {
		prefix = "clangd-mac-"
	}
	trimmed := strings.TrimPrefix(tag, "v")
	names := []string{prefix + trimmed + ".zip"}
	if trimmed != tag {
		names = append(names, prefix+tag+".zip")
	}
	return names
}

// installClangd downloads the official distribution on macOS (universal) and Linux x86_64. Linux
// arm64 has no official archive and uses an existing system clangd or the system package manager.
func (in *Installer) installClangd(ctx context.Context, def Definition, emit func(int, string)) error {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return newLSPError(CodeUnsupportedTarget, "clangd does not support %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	if runtime.GOOS == "linux" && runtime.GOARCH == "arm64" {
		return in.installClangdLinuxARM64(ctx, def, emit)
	}
	emit(5, "Resolving latest clangd version")
	tag, assets, err := latestGitHubRelease(ctx, def.Repo)
	if err != nil {
		return newLSPError(CodeDownloadFailed, "Failed to resolve latest clangd version: %v", err)
	}
	emit(8, "Latest clangd version: "+tag)
	names := clangdAssetNames(tag, runtime.GOOS)
	urls := releaseURLs(def.Repo, tag, assets, names)
	if len(urls) == 0 {
		return newLSPError(CodeUnsupportedTarget, "clangd release %s has no asset matching %s/%s", tag, runtime.GOOS, runtime.GOARCH)
	}
	downloadDir, err := os.MkdirTemp(in.tmpDir, "clangd-download-*")
	if err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create download directory: %v", err)
	}
	defer os.RemoveAll(downloadDir)
	downloaded, err := in.downloadFirst(ctx, urls, downloadDir, 10, 80, emit)
	if err != nil {
		return err
	}
	emit(82, "Extracting clangd distribution")
	staged, err := os.MkdirTemp(in.tmpDir, "clangd-stage-*")
	if err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create extraction directory: %v", err)
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(staged)
		}
	}()
	if err := extractZip(downloaded, staged); err != nil {
		return newLSPError(CodeUnsafeArchive, "Failed to extract clangd: %v", err)
	}
	rel, err := findFile(staged, def.Binary)
	if err != nil {
		return newLSPError(CodeInstallFailed, "clangd release package is missing %s: %v", def.Binary, err)
	}
	finalDir := filepath.Join(in.serversDir, def.ID)
	if err := os.MkdirAll(in.serversDir, 0o755); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create servers directory: %v", err)
	}
	if err := replaceDir(staged, finalDir); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to replace clangd directory: %v", err)
	}
	cleanupStage = false
	target := filepath.Join(finalDir, rel)
	if err := os.Chmod(target, 0o755); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to set clangd executable permissions: %v", err)
	}
	emit(92, "Creating managed bin launch scripts")
	if err := writeCommandWrapper(in.binDir, def.Binary, target); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create clangd launch script: %v", err)
	}
	emit(96, "clangd installed (full resource directory kept at "+finalDir+")")
	return nil
}

// installClangdLinuxARM64 prefers an existing system clangd and then installs the distribution
// package via apt-get/dnf/yum/pacman when available.
func (in *Installer) installClangdLinuxARM64(ctx context.Context, def Definition, emit func(int, string)) error {
	// First check whether the system already has it, then try common package managers.
	if target, err := in.requireTool(ctx, "clangd"); err == nil {
		return in.wrapExternalClangd(def, target, emit)
	}
	emit(20, "No official clangd release for arm64; trying system package manager")
	manager, installArgs, lookupErr := linuxPackageManager(ctx, in)
	if lookupErr != nil {
		return newLSPError(CodeMissingToolchain,
			"arm64 is missing clangd: use apt-get install clangd (Debian/Ubuntu), dnf install clang-tools-extra (Fedora), or pacman -S clang (Arch)")
	}
	commandPath := mustToolPath(ctx, in, manager)
	fullArgs := append([]string(nil), installArgs...)
	if os.Geteuid() != 0 {
		sudoPath, sudoErr := in.requireTool(ctx, "sudo")
		if sudoErr != nil {
			return newLSPError(CodeMissingToolchain, "Installing clangd requires root or a working sudo")
		}
		commandPath = sudoPath
		fullArgs = append([]string{"-n"}, append([]string{manager}, fullArgs...)...)
	}
	emit(35, "Running "+manager+" "+strings.Join(installArgs, " ")+" (may require sudo)")
	env := in.environment(ctx)
	_, runErr := runStreamingCommand(ctx, commandPath, fullArgs, in.tmpDir, env, func(line string) {
		emit(55, manager+": "+line)
	})
	if runErr != nil {
		return newLSPError(CodeInstallFailed, "Failed to install clangd via %s: %v", manager, runErr)
	}
	// Package managers may install clangd to /usr/bin. Check common locations first, then fall back to the login PATH.
	for _, candidate := range []string{"/usr/bin/clangd", "/usr/local/bin/clangd"} {
		if shellenv.IsExecutable(candidate) {
			return in.wrapExternalClangd(def, candidate, emit)
		}
	}
	if target, err := in.requireTool(ctx, "clangd"); err == nil {
		return in.wrapExternalClangd(def, target, emit)
	}
	return newLSPError(CodeInstallFailed, "%s installation complete but clangd executable not found", manager)
}

// mustToolPath tries to locate a tool and returns an empty string on failure. Callers usually already verified
// the tool exists via requireTool; this function only simplifies re-querying in error branches.
func mustToolPath(ctx context.Context, in *Installer, name string) string {
	path, _ := in.requireTool(ctx, name)
	return path
}

// linuxPackageManager returns the install command based on the available package manager in the login PATH.
func linuxPackageManager(ctx context.Context, in *Installer) (string, []string, error) {
	pathEnv := in.pathEnv(ctx)
	if _, err := shellenv.FindInPath("apt-get", pathEnv); err == nil {
		return "apt-get", []string{"install", "-y", "clangd"}, nil
	}
	if _, err := shellenv.FindInPath("dnf", pathEnv); err == nil {
		return "dnf", []string{"install", "-y", "clang-tools-extra"}, nil
	}
	if _, err := shellenv.FindInPath("yum", pathEnv); err == nil {
		return "yum", []string{"install", "-y", "clang-tools-extra"}, nil
	}
	if _, err := shellenv.FindInPath("pacman", pathEnv); err == nil {
		return "pacman", []string{"-S", "--noconfirm", "clang"}, nil
	}
	return "", nil, errors.New("No supported Linux package manager found")
}

// wrapExternalClangd creates a managed bin launch script for an existing system clangd.
func (in *Installer) wrapExternalClangd(def Definition, target string, emit func(int, string)) error {
	emit(88, "Using system clangd: "+target)
	if err := writeCommandWrapper(in.binDir, def.Binary, target); err != nil {
		return newLSPError(CodeInstallFailed, "Failed to create clangd launch script: %v", err)
	}
	emit(96, "clangd wrapper script created")
	return nil
}

// latestReleaseInfo is a trimmed structure of the GitHub Releases API.
type latestReleaseInfo struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

// releaseAsset is a download candidate.
type releaseAsset struct {
	Name string
	URL  string
}

// latestGitHubRelease fetches the latest tag and asset list. Prefers the GitHub API;
// when the API is unavailable (for example, rate limited), falls back to the releases/latest redirect to resolve the tag.
func latestGitHubRelease(ctx context.Context, repo string) (string, []releaseAsset, error) {
	apiClient := &http.Client{Timeout: 25 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/"+repo+"/releases/latest", nil)
	if err == nil {
		req.Header.Set("User-Agent", "foxeditor-agent")
		req.Header.Set("Accept", "application/vnd.github+json")
		if token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, requestErr := apiClient.Do(req)
		if requestErr == nil {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			_ = resp.Body.Close()
			if readErr == nil && resp.StatusCode == http.StatusOK {
				var info latestReleaseInfo
				if json.Unmarshal(body, &info) == nil && info.TagName != "" {
					assets := make([]releaseAsset, 0, len(info.Assets))
					for _, asset := range info.Assets {
						assets = append(assets, releaseAsset{Name: asset.Name, URL: asset.BrowserDownloadURL})
					}
					return info.TagName, assets, nil
				}
			}
		}
	}
	tag, err := latestTagViaRedirect(ctx, repo)
	if err != nil {
		return "", nil, err
	}
	return tag, nil, nil
}

// latestTagViaRedirect resolves the latest tag via GitHub's releases/latest redirect.
func latestTagViaRedirect(ctx context.Context, repo string) (string, error) {
	client := &http.Client{
		Timeout: 25 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://github.com/"+repo+"/releases/latest", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "foxeditor-agent")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	_ = resp.Body.Close()
	location := resp.Header.Get("Location")
	if location == "" {
		return "", fmt.Errorf("GitHub returned no latest-release redirect (HTTP %d)", resp.StatusCode)
	}
	parsed, err := url.Parse(location)
	if err != nil {
		return "", err
	}
	const marker = "/releases/tag/"
	index := strings.Index(parsed.Path, marker)
	if index < 0 {
		return "", fmt.Errorf("Failed to parse version from redirect: %s", location)
	}
	tag, err := url.PathUnescape(parsed.Path[index+len(marker):])
	if err != nil || tag == "" {
		return "", fmt.Errorf("Failed to parse version tag: %s", location)
	}
	return strings.TrimSuffix(tag, "/"), nil
}

// releaseURLs builds download URLs from the API asset list or from the tag. When API assets exist,
// only exactly matching candidates are used; otherwise constructed URLs are tried in candidate order.
func releaseURLs(repo, tag string, assets []releaseAsset, names []string) []string {
	if len(assets) > 0 {
		result := make([]string, 0, len(assets))
		for _, name := range names {
			for _, asset := range assets {
				if asset.Name == name {
					result = append(result, asset.URL)
					break
				}
			}
		}
		return result
	}
	result := make([]string, 0, len(names))
	for _, name := range names {
		result = append(result, "https://github.com/"+repo+"/releases/download/"+url.PathEscape(tag)+"/"+url.PathEscape(name))
	}
	return result
}

// httpStatusError carries the HTTP status code so we can move between candidate assets (for example, continue to .zip
// when .gz returns 404).
type httpStatusError struct {
	Status int
	URL    string
}

// Error implements the error interface.
func (e *httpStatusError) Error() string {
	return fmt.Sprintf("Download failed (HTTP %d): %s", e.Status, e.URL)
}

// downloadFirst tries candidate URLs in order, downloads the first successful file into downloadDir,
// returns the local path. Intermediate progress is mapped across [startPercent, endPercent].
func (in *Installer) downloadFirst(ctx context.Context, urls []string, downloadDir string, startPercent, endPercent int, emit func(int, string)) (string, error) {
	var lastErr error
	for _, rawURL := range urls {
		parsed, parseErr := url.Parse(rawURL)
		if parseErr != nil {
			lastErr = parseErr
			continue
		}
		name := filepath.Base(parsed.Path)
		if name == "" || name == "." || name == "/" {
			name = "download.bin"
		}
		emit(startPercent, "Downloading "+name)
		dest := filepath.Join(downloadDir, name)
		err := in.downloadFile(ctx, rawURL, dest, startPercent, endPercent, emit)
		if err == nil {
			return dest, nil
		}
		lastErr = err
		var statusErr *httpStatusError
		if errors.As(err, &statusErr) && (statusErr.Status == http.StatusNotFound || statusErr.Status == http.StatusForbidden) {
			emit(startPercent, "Candidate asset unavailable, trying next: "+name)
			continue
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", newLSPError(CodeDownloadFailed, "Download canceled: %v", err)
		}
		// Network-layer errors return immediately to avoid wasting time trying fallback assets.
		return "", newLSPError(CodeDownloadFailed, "Failed to download %s: %v", name, err)
	}
	if lastErr == nil {
		lastErr = errors.New("No download URL available")
	}
	return "", newLSPError(CodeDownloadFailed, "All candidate assets failed to download: %v", lastErr)
}

// downloadFile streams the file and reports real byte progress. When Content-Length is unknown,
// only start and end statuses are reported; no fake percentages.
func (in *Installer) downloadFile(ctx context.Context, rawURL, dest string, startPercent, endPercent int, emit func(int, string)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "foxeditor-agent")
	resp, err := in.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// Read a small amount of the body for log/error diagnostics without including sensitive information from the URL.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return &httpStatusError{Status: resp.StatusCode, URL: rawURL}
	}
	// 1 GiB limit protects against abnormal assets filling the disk.
	const maxDownload = int64(1 << 30)
	total := resp.ContentLength
	if total > maxDownload {
		return fmt.Errorf("file size %d bytes exceeds the download limit", total)
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	success := false
	defer func() {
		_ = out.Close()
		if !success {
			_ = os.Remove(dest)
		}
	}()
	buf := make([]byte, 64<<10)
	var written int64
	lastPercent := -1
	for {
		readN, readErr := resp.Body.Read(buf)
		if readN > 0 {
			written += int64(readN)
			if written > maxDownload {
				return fmt.Errorf("downloaded content exceeds the 1 GiB limit")
			}
			if _, writeErr := out.Write(buf[:readN]); writeErr != nil {
				return writeErr
			}
			if total > 0 {
				percent := startPercent + int(float64(endPercent-startPercent)*float64(written)/float64(total))
				if percent > endPercent {
					percent = endPercent
				}
				if percent != lastPercent {
					lastPercent = percent
					emit(percent, fmt.Sprintf("Download progress %d%%", percent))
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return readErr
		}
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	success = true
	if total <= 0 {
		emit(endPercent, "Download complete (size unknown)")
	} else {
		emit(endPercent, fmt.Sprintf("Download complete (%d bytes)", written))
	}
	return nil
}

// replaceDir atomically replaces the final directory with the staged directory. The old directory is first moved to a backup location,
// and the backup is deleted after the new directory is in place. This way a failed replacement does not destroy the old version.
func replaceDir(staged, final string) error {
	parent := filepath.Dir(final)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	backup := ""
	if _, err := os.Lstat(final); err == nil {
		backup = fmt.Sprintf("%s.backup-%d-%d", final, os.Getpid(), time.Now().UnixNano())
		if err := os.Rename(final, backup); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(staged, final); err != nil {
		if backup != "" {
			_ = os.Rename(backup, final)
		}
		return err
	}
	if backup != "" {
		_ = os.RemoveAll(backup)
	}
	return nil
}

// shellQuote safely quotes an arbitrary string with POSIX single quotes.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

// writeCommandWrapper atomically writes a launch script in binDir that execs target.
// Using exec rather than a symlink ensures programs like lua-language-server that locate resources
// relative to their own path always run from the real distribution path.
func writeCommandWrapper(binDir, name, target string) error {
	if strings.ContainsAny(name, `/\`) || name == "" || name == "." || name == ".." {
		return fmt.Errorf("invalid command name: %q", name)
	}
	if !shellenv.IsExecutable(target) {
		return fmt.Errorf("target is not executable: %s", target)
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}
	content := "#!/bin/sh\n" +
		"# Generated by foxeditor-agent. Do not edit.\n" +
		"exec " + shellQuote(target) + " \"$@\"\n"
	tmp, err := os.CreateTemp(binDir, "."+name+"-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	final := filepath.Join(binDir, name)
	if err := os.Rename(tmpName, final); err != nil {
		return err
	}
	cleanup = false
	return os.Chmod(final, 0o755)
}

// extractGzipToFile extracts a single .gz file that has no tar layer.
func extractGzipToFile(archive, dest string, mode os.FileMode) error {
	source, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer source.Close()
	gz, err := gzip.NewReader(source)
	if err != nil {
		return err
	}
	defer gz.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		_ = out.Close()
		if !ok {
			_ = os.Remove(dest)
		}
	}()
	if _, err := io.Copy(out, io.LimitReader(gz, 1<<30)); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	ok = true
	return os.Chmod(dest, mode)
}

// extractZip safely extracts a zip, preventing Zip Slip and out-of-bounds symlinks.
func extractZip(archive, dest string) error {
	reader, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer reader.Close()
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	extractor := archiveExtractor{dest: dest, maxBytes: 2 << 30, maxFiles: 100000}
	for _, file := range reader.File {
		if err := extractor.addFile(); err != nil {
			return err
		}
		target, err := safeArchivePath(dest, file.Name)
		if err != nil {
			return err
		}
		mode := file.Mode()
		switch {
		case mode.IsDir():
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case mode&os.ModeSymlink != 0:
			if err := extractor.extractZipSymlink(file, target); err != nil {
				return err
			}
		case mode.IsRegular():
			if err := extractor.extractZipFile(file, target, mode); err != nil {
				return err
			}
		default:
			// Device files, FIFOs, and similar entries should not appear in language server distributions; skip them.
		}
	}
	return nil
}

// archiveExtractor tracks extraction limits to prevent zip bombs.
type archiveExtractor struct {
	dest     string
	maxBytes int64
	maxFiles int
	written  int64
	files    int
}

func (e *archiveExtractor) addFile() error {
	e.files++
	if e.files > e.maxFiles {
		return fmt.Errorf("archive file count exceeds limit %d", e.maxFiles)
	}
	return nil
}

func (e *archiveExtractor) account(n int64) error {
	e.written += n
	if e.written > e.maxBytes {
		return fmt.Errorf("extracted content exceeds limit %d bytes", e.maxBytes)
	}
	return nil
}

func (e *archiveExtractor) extractZipFile(file *zip.File, target string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	reader, err := file.Open()
	if err != nil {
		return err
	}
	defer reader.Close()
	perm := mode.Perm()
	if perm == 0 {
		perm = 0o644
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		_ = out.Close()
		if !ok {
			_ = os.Remove(target)
		}
	}()
	written, err := copyWithLimit(out, reader, e)
	if err != nil {
		return err
	}
	if written != int64(file.UncompressedSize64) && file.UncompressedSize64 != 0 {
		// Some packers write inaccurate size fields; use them only for diagnostics and do not abort extraction.
		_ = written
	}
	if err := out.Close(); err != nil {
		return err
	}
	ok = true
	if err := os.Chmod(target, perm); err != nil {
		return err
	}
	return nil
}

func (e *archiveExtractor) extractZipSymlink(file *zip.File, target string) error {
	reader, err := file.Open()
	if err != nil {
		return err
	}
	linkBytes, readErr := io.ReadAll(io.LimitReader(reader, 4097))
	_ = reader.Close()
	if readErr != nil {
		return readErr
	}
	linkTarget := string(linkBytes)
	if err := validateSymlinkTarget(e.dest, target, linkTarget); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	_ = os.Remove(target)
	return os.Symlink(linkTarget, target)
}

// extractTarGz safely extracts a tar.gz.
func extractTarGz(archive, dest string) error {
	source, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer source.Close()
	gz, err := gzip.NewReader(source)
	if err != nil {
		return err
	}
	defer gz.Close()
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	extractor := archiveExtractor{dest: dest, maxBytes: 2 << 30, maxFiles: 100000}
	tarReader := tar.NewReader(gz)
	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := extractor.addFile(); err != nil {
			return err
		}
		switch header.Typeflag {
		case tar.TypeXGlobalHeader, tar.TypeXHeader:
			continue
		}
		target, err := safeArchivePath(dest, header.Name)
		if err != nil {
			return err
		}
		mode := header.FileInfo().Mode()
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			perm := mode.Perm()
			if perm == 0 {
				perm = 0o644
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
			if err != nil {
				return err
			}
			ok := false
			func() {
				defer func() {
					_ = out.Close()
					if !ok {
						_ = os.Remove(target)
					}
				}()
				if _, err = copyWithLimit(out, tarReader, &extractor); err == nil {
					ok = true
				}
			}()
			if err != nil {
				return err
			}
			if err := os.Chmod(target, perm); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := validateSymlinkTarget(dest, target, header.Linkname); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Symlink(header.Linkname, target); err != nil {
				return err
			}
		case tar.TypeLink:
			linkTarget, err := safeArchivePath(dest, header.Linkname)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Link(linkTarget, target); err != nil {
				return err
			}
		default:
			// Ignore non-regular entries such as FIFOs and device files.
		}
	}
}

// copyWithLimit accumulates the extracted size during copying and enforces the limit.
func copyWithLimit(dst io.Writer, src io.Reader, extractor *archiveExtractor) (int64, error) {
	buf := make([]byte, 64<<10)
	var total int64
	for {
		n, readErr := src.Read(buf)
		if n > 0 {
			if err := extractor.account(int64(n)); err != nil {
				return total, err
			}
			if _, writeErr := dst.Write(buf[:n]); writeErr != nil {
				return total, writeErr
			}
			total += int64(n)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return total, nil
			}
			return total, readErr
		}
	}
}

// safeArchivePath maps archive paths below dest, rejecting absolute paths and any ".." escape.
func safeArchivePath(dest, name string) (string, error) {
	normalized := strings.ReplaceAll(name, "\\", "/")
	normalized = strings.TrimPrefix(normalized, "./")
	if normalized == "" || normalized == "." {
		return dest, nil
	}
	if strings.HasPrefix(normalized, "/") {
		return "", fmt.Errorf("archive contains an absolute path: %q", name)
	}
	for _, part := range strings.Split(normalized, "/") {
		if part == ".." {
			return "", fmt.Errorf("archive path attempts to escape: %q", name)
		}
	}
	target := filepath.Join(dest, filepath.FromSlash(normalized))
	target = filepath.Clean(target)
	if !isPathInside(dest, target) {
		return "", fmt.Errorf("archive path escapes destination: %q", name)
	}
	return target, nil
}

// validateSymlinkTarget requires symlinks to use relative targets that remain within the extraction directory after lexical resolution.
func validateSymlinkTarget(dest, linkPath, linkTarget string) error {
	if linkTarget == "" || filepath.IsAbs(linkTarget) {
		return fmt.Errorf("archive contains an unsafe symlink target: %q", linkTarget)
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(linkPath), linkTarget))
	if !isPathInside(dest, resolved) {
		return fmt.Errorf("symlink points outside the extraction directory: %q", linkTarget)
	}
	return nil
}

// isPathInside reports whether a path is inside the root directory. It has the same semantics as the helper
// in the fs package, but this package does not depend on fs to avoid pulling in fsnotify.
func isPathInside(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

// findFile finds a regular file named name in the extraction directory and returns its path relative to dest.
// If multiple matches exist, choose the shortest path (usually the main program).
func findFile(dest, name string) (string, error) {
	var matches []string
	err := filepath.WalkDir(dest, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if entry.Name() == name {
			rel, relErr := filepath.Rel(dest, path)
			if relErr == nil {
				matches = append(matches, rel)
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if len(matches) == 0 {
		return "", fmt.Errorf("missing %s", name)
	}
	sort.Slice(matches, func(i, j int) bool {
		if len(matches[i]) != len(matches[j]) {
			return len(matches[i]) < len(matches[j])
		}
		return matches[i] < matches[j]
	})
	return matches[0], nil
}

// pathEnv returns PATH merged with the login PATH and managed bin.
func (in *Installer) pathEnv(ctx context.Context) string {
	loginPath, err := in.pathCache.Get(ctx)
	if err != nil {
		loginPath = ""
	}
	return shellenv.EnhancedPath(loginPath, in.binDir)
}

// environment returns the complete environment for installer subcommands. The login shell PATH is merged
// so non-system paths such as nvm and Homebrew can be found.
func (in *Installer) environment(ctx context.Context) []string {
	pathValue := in.pathEnv(ctx)
	return shellenv.BuildEnv(os.Environ(), map[string]string{"PATH": pathValue})
}

// requireTool finds a tool using the login shell PATH and returns an error with an install hint when not found.
func (in *Installer) requireTool(ctx context.Context, name string) (string, error) {
	pathValue := in.pathEnv(ctx)
	path, err := shellenv.FindInPath(name, pathValue)
	if err != nil {
		hint := ""
		switch name {
		case "go":
			hint = "install Go 1.26 or newer first"
		case "npm", "node":
			hint = "install Node.js (includes npm) first"
		case "sudo":
			hint = "run as root or install sudo"
		default:
			hint = "make sure the command is in the login shell PATH"
		}
		return "", newLSPError(CodeMissingToolchain, "missing installation dependency %s: %s", name, hint)
	}
	return path, nil
}

// runStreamingCommand runs an installer subcommand and reports output line by line. On cancellation the whole process group is
// terminated immediately, avoiding leftover toolchain child processes.
func runStreamingCommand(ctx context.Context, path string, args []string, dir string, env []string, onLine func(string)) (string, error) {
	command := exec.CommandContext(ctx, path, args...)
	command.Dir = dir
	if len(env) > 0 {
		command.Env = env
	}
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.WaitDelay = 2 * time.Second
	command.Cancel = func() error {
		if command.Process == nil {
			return os.ErrProcessDone
		}
		return syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
	}
	writer := newLineWriter(onLine, 64<<10)
	command.Stdout = writer
	command.Stderr = writer
	err := command.Run()
	writer.Flush()
	output := writer.Tail()
	if err != nil {
		if output != "" {
			return output, fmt.Errorf("%w (tail output: %s)", err, output)
		}
		return output, err
	}
	return output, nil
}

// ansiPattern removes ANSI control sequences from installer tool output.
var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// sanitizeLine cleans progress logs: strips ANSI, collapses whitespace, and truncates overly long content.
func sanitizeLine(line string) string {
	line = ansiPattern.ReplaceAllString(line, "")
	line = strings.TrimSpace(strings.ReplaceAll(line, "\r", ""))
	if len(line) > 2000 {
		line = line[:2000] + "..."
	}
	return line
}

// lineWriter splits child output into lines while retaining the tail for error diagnostics.
type lineWriter struct {
	mu      sync.Mutex
	pending []byte
	tail    []byte
	maxTail int
	onLine  func(string)
}

func newLineWriter(onLine func(string), maxTail int) *lineWriter {
	return &lineWriter{maxTail: maxTail, onLine: onLine}
}

// Write implements io.Writer; it calls back with complete lines while holding the lock. Callbacks should return quickly.
func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.tail = append(w.tail, p...)
	if len(w.tail) > w.maxTail {
		w.tail = append([]byte(nil), w.tail[len(w.tail)-w.maxTail:]...)
	}
	w.pending = append(w.pending, p...)
	for {
		index := bytes.IndexByte(w.pending, '\n')
		if index < 0 {
			break
		}
		line := strings.TrimRight(string(w.pending[:index]), "\r")
		w.pending = w.pending[index+1:]
		if cleaned := sanitizeLine(line); cleaned != "" && w.onLine != nil {
			w.onLine(cleaned)
		}
	}
	// For lines longer than 16 KiB, report in chunks to avoid progress bars or very long compiler commands holding memory for a long time.
	for len(w.pending) > 16<<10 {
		chunk := string(w.pending[:16<<10])
		w.pending = w.pending[16<<10:]
		if cleaned := sanitizeLine(chunk); cleaned != "" && w.onLine != nil {
			w.onLine(cleaned)
		}
	}
	return len(p), nil
}

// Flush emits the final chunk that has no trailing newline.
func (w *lineWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.pending) > 0 {
		if cleaned := sanitizeLine(string(w.pending)); cleaned != "" && w.onLine != nil {
			w.onLine(cleaned)
		}
		w.pending = nil
	}
}

// Tail returns the captured tail output.
func (w *lineWriter) Tail() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.TrimSpace(string(w.tail))
}

// Status returns the install/availability state for a single language. resolver can be nil (only check managed directories).
func (in *Installer) Status(ctx context.Context, resolver *Resolver, language string) (LanguageStatus, error) {
	def, ok := DefinitionFor(language)
	if !ok {
		return LanguageStatus{}, newLSPError(CodeInvalidLanguage, "Unsupported language: %q", language)
	}
	status := LanguageStatus{
		Language:     def.ID,
		Aliases:      append([]string(nil), languageAliasIndex[def.ID]...),
		Name:         def.Name,
		Description:  def.Description,
		Binary:       def.Binary,
		Method:       string(def.Method),
		DefaultArgs:  append([]string(nil), def.DefaultArgs...),
		Requirements: append([]string(nil), def.Requirements...),
		Repo:         def.Repo,
	}
	if path, installed := in.managedBinaryPath(def); installed {
		status.Installed = true
		status.Path = path
	}
	if resolver != nil {
		resolved, err := resolver.Resolve(ctx, def.ID)
		if err == nil {
			status.Available = true
			status.Source = resolved.Source
			status.Path = resolved.Command
		}
	}
	return status, nil
}

// Statuses returns the install/availability state for all built-in languages, in registry order.
func (in *Installer) Statuses(ctx context.Context, resolver *Resolver) []LanguageStatus {
	result := make([]LanguageStatus, 0, len(registry))
	for _, def := range registry {
		status, err := in.Status(ctx, resolver, def.ID)
		if err != nil {
			continue
		}
		result = append(result, status)
	}
	return result
}

// Uninstall only deletes content in managed directories and does not affect global installs on PATH or user configuration.
// The return value lists the paths actually removed; if there is no managed content it returns not_installed.
func (in *Installer) Uninstall(language string) (UninstallResult, error) {
	def, ok := DefinitionFor(language)
	if !ok {
		return UninstallResult{}, newLSPError(CodeInvalidLanguage, "Unsupported language: %q", language)
	}
	var removedAt []string
	binaries := append(append([]string(nil), def.Binaries...), def.LegacyBinaries...)
	for _, name := range binaries {
		path := filepath.Join(in.binDir, name)
		if _, err := os.Lstat(path); err == nil {
			if err := os.Remove(path); err != nil {
				return UninstallResult{}, newLSPError(CodeInstallFailed, "Failed to remove %s: %v", path, err)
			}
			removedAt = append(removedAt, path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return UninstallResult{}, newLSPError(CodeInstallFailed, "Failed to check %s: %v", path, err)
		}
	}
	for _, path := range []string{filepath.Join(in.npmDir, def.ID), filepath.Join(in.serversDir, def.ID)} {
		if _, err := os.Lstat(path); err == nil {
			if err := os.RemoveAll(path); err != nil {
				return UninstallResult{}, newLSPError(CodeInstallFailed, "Failed to remove %s: %v", path, err)
			}
			removedAt = append(removedAt, path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return UninstallResult{}, newLSPError(CodeInstallFailed, "Failed to check %s: %v", path, err)
		}
	}
	if len(removedAt) == 0 {
		return UninstallResult{}, newLSPError(CodeNotInstalled, "Language %s has no managed installation", def.ID)
	}
	sort.Strings(removedAt)
	return UninstallResult{OK: true, Language: def.ID, Removed: true, RemovedAt: removedAt}, nil
}
