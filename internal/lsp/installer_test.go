package lsp

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foxterm/foxeditor-agent/internal/config"
)

// TestRegistryCoversRequiredLanguages verifies that the built-in registry covers every language required by the requirements.
func TestRegistryCoversRequiredLanguages(t *testing.T) {
	expected := map[string]string{
		"go": "gopls", "typescript": "tsc", "php": "intelephense",
		"python": "ty", "rust": "rust-analyzer", "cpp": "clangd", "lua": "lua-language-server",
		"bash": "bash-language-server", "yaml": "yaml-language-server",
		"json": "vscode-json-language-server", "html": "vscode-html-language-server",
		"css": "vscode-css-language-server", "markdown": "vscode-markdown-language-server",
		"dockerfile": "docker-langserver", "vue": "vue-language-server",
		"svelte": "svelteserver", "graphql": "graphql-lsp",
		"prisma": "prisma-language-server", "vim": "vim-language-server",
		"sql": "sql-language-server",
	}
	definitions := Definitions()
	if len(definitions) != len(expected) {
		t.Fatalf("wrong number of registry languages: got %d want %d", len(definitions), len(expected))
	}
	for _, def := range definitions {
		if expected[def.ID] != def.Binary {
			t.Fatalf("binary for language %s should be %s, got %s", def.ID, expected[def.ID], def.Binary)
		}
		if _, ok := DefinitionFor(def.ID); !ok {
			t.Fatalf("cannot look up language %s", def.ID)
		}
	}
	for alias, canonical := range map[string]string{
		"ts": "typescript", "golang": "go", "c++": "cpp", "py": "python", "rs": "rust",
		"js": "typescript", "javascript": "typescript", "c": "cpp", "cc": "cpp", "cxx": "cpp",
		"sh": "bash", "shell": "bash", "shellscript": "bash", "yml": "yaml", "jsonc": "json",
		"htm": "html", "xhtml": "html", "scss": "css", "less": "css", "md": "markdown",
		"docker": "dockerfile", "containerfile": "dockerfile", "gql": "graphql", "vimscript": "vim",
	} {
		got, ok := NormalizeLanguage(alias)
		if !ok || got != canonical {
			t.Fatalf("alias %s should normalize to %s, got %q (%v)", alias, canonical, got, ok)
		}
	}
	for _, unknown := range []string{"cobol", "fortran", "java"} {
		if _, ok := NormalizeLanguage(unknown); ok {
			t.Fatalf("unknown language %q should not be accepted", unknown)
		}
	}
	python, _ := DefinitionFor("python")
	if python.Method != MethodGitHubRelease || python.Repo != "astral-sh/ty" {
		t.Fatalf("python must install the Astral ty binary: %+v", python)
	}
	if len(python.DefaultArgs) != 1 || python.DefaultArgs[0] != "server" {
		t.Fatalf("ty must start with the server subcommand: %+v", python.DefaultArgs)
	}
	typescript, _ := DefinitionFor("typescript")
	if typescript.Method != MethodNPMPackage || typescript.Entry != "lib/tsc" || !typescript.ManagedOnly {
		t.Fatalf("typescript must use the managed native package: %+v", typescript)
	}
	if strings.Join(typescript.DefaultArgs, " ") != "--lsp --stdio" {
		t.Fatalf("unexpected typescript default args: %+v", typescript.DefaultArgs)
	}
	for platform, want := range map[string]string{
		"darwin/arm64": "@typescript/typescript-darwin-arm64@7.1.2",
		"darwin/amd64": "@typescript/typescript-darwin-x64@7.1.2",
		"linux/amd64":  "@typescript/typescript-linux-x64@7.1.2",
		"linux/arm64":  "@typescript/typescript-linux-arm64@7.1.2",
	} {
		if got := typescript.NativePackages[platform]; got != want {
			t.Fatalf("typescript package for %s = %q, want %q", platform, got, want)
		}
	}
	nativeCore := map[string]bool{
		"go": true, "typescript": true, "python": true,
		"rust": true, "cpp": true, "lua": true,
	}
	for _, def := range definitions {
		requiresNode := false
		for _, requirement := range def.Requirements {
			lower := strings.ToLower(requirement)
			if strings.Contains(lower, "node.js") || strings.Contains(lower, "npm") {
				requiresNode = true
			}
		}
		if nativeCore[def.ID] {
			if def.Method == MethodNPM || requiresNode {
				t.Fatalf("%s is a native core server and must not require Node.js or npm: %+v", def.ID, def)
			}
			continue
		}
		if def.Method != MethodNPM {
			t.Fatalf("%s should use the npm installation method: %s", def.ID, def.Method)
		}
		if !requiresNode {
			t.Fatalf("%s should declare its Node.js/npm requirement: %+v", def.ID, def.Requirements)
		}
		for _, pkg := range def.Packages {
			at := strings.LastIndex(pkg, "@")
			if at <= 0 || at == len(pkg)-1 || strings.HasSuffix(pkg, "@latest") {
				t.Fatalf("%s must pin an exact npm package version: %q", def.ID, pkg)
			}
		}
	}
}

// TestResolverPriority verifies that user configuration takes precedence over managed bin, and managed bin over the login PATH.
func TestResolverPriority(t *testing.T) {
	root := filepath.Join(t.TempDir(), "lsp")
	if err := os.MkdirAll(filepath.Join(root, "bin"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	managed := filepath.Join(root, "bin", "gopls")
	if err := os.WriteFile(managed, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write managed gopls: %v", err)
	}

	user := map[string]config.LSPConfig{
		"go": {Command: os.Args[0], Args: []string{"-rpc.trace"}, Env: map[string]string{"GOFLAGS": "-mod=mod"}},
	}
	resolver := NewResolver(root, user)
	resolved, err := resolver.Resolve(context.Background(), "golang")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if resolved.Source != SourceConfig || resolved.Command != os.Args[0] {
		t.Fatalf("user configuration should take precedence: %+v", resolved)
	}
	if len(resolved.Args) != 1 || resolved.Args[0] != "-rpc.trace" {
		t.Fatalf("user args were not applied: %+v", resolved.Args)
	}
	if !containsEnv(resolved.Env, "GOFLAGS=-mod=mod") {
		t.Fatalf("user env was not merged: %v", resolved.Env)
	}

	// A configured command that does not exist should fall back to managed bin.
	fallback := NewResolver(root, map[string]config.LSPConfig{"go": {Command: filepath.Join(t.TempDir(), "missing-gopls")}})
	resolved, err = fallback.Resolve(context.Background(), "go")
	if err != nil {
		t.Fatalf("fallback Resolve: %v", err)
	}
	if resolved.Source != SourceManaged || resolved.Command != managed {
		t.Fatalf("should fall back to managed bin: %+v", resolved)
	}

	// When the user explicitly provides an empty args array it should stay empty rather than using default args.
	pythonCommand := os.Args[0]
	defaults := NewResolver(root, map[string]config.LSPConfig{
		"python": {Command: pythonCommand, Args: []string{}},
	})
	pythonResolved, err := defaults.Resolve(context.Background(), "python")
	if err != nil || pythonResolved.Source != SourceConfig {
		t.Fatalf("python config Resolve: %+v err=%v", pythonResolved, err)
	}
	if pythonResolved.Args == nil || len(pythonResolved.Args) != 0 {
		t.Fatalf("explicit empty args were not preserved: %#v", pythonResolved.Args)
	}
	pythonDefault := NewResolver(root, map[string]config.LSPConfig{"python": {Command: pythonCommand}})
	pythonResolved, err = pythonDefault.Resolve(context.Background(), "python")
	if err != nil {
		t.Fatalf("python default Resolve: %v", err)
	}
	if len(pythonResolved.Args) != 1 || pythonResolved.Args[0] != "server" {
		t.Fatalf("default server argument should be used when args are not provided: %#v", pythonResolved.Args)
	}
}

func containsEnv(env []string, want string) bool {
	for _, item := range env {
		if item == want {
			return true
		}
	}
	return false
}

// TestResolverFallsBackToLoginPath verifies third-level PATH lookup through a simulated login shell.
func TestResolverFallsBackToLoginPath(t *testing.T) {
	fakeBin := t.TempDir()
	fakeGopls := filepath.Join(fakeBin, "gopls")
	if err := os.WriteFile(fakeGopls, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake gopls: %v", err)
	}
	fakeShell := filepath.Join(t.TempDir(), "fake-shell")
	script := "#!/bin/sh\nprintf '__FOXEDITOR_PATH_BEGIN__%s__FOXEDITOR_PATH_END__' \"$FAKE_LOGIN_PATH\"\n"
	if err := os.WriteFile(fakeShell, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake shell: %v", err)
	}
	t.Setenv("SHELL", fakeShell)
	t.Setenv("FAKE_LOGIN_PATH", fakeBin)

	resolver := NewResolver(filepath.Join(t.TempDir(), "lsp"), nil)
	resolved, err := resolver.Resolve(context.Background(), "go")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if resolved.Source != SourcePath || resolved.Command != fakeGopls {
		t.Fatalf("should find gopls through the login PATH: %+v", resolved)
	}
}

// TestPlatformSelection verifies asset naming for different GOOS/GOARCH values and errors for unsupported platforms.
func TestPlatformSelection(t *testing.T) {
	rustCases := map[string]string{
		"darwin/arm64": "aarch64-apple-darwin",
		"darwin/amd64": "x86_64-apple-darwin",
		"linux/amd64":  "x86_64-unknown-linux-gnu",
		"linux/arm64":  "aarch64-unknown-linux-gnu",
	}
	for platform, want := range rustCases {
		parts := strings.SplitN(platform, "/", 2)
		got, err := rustTargetTriple(parts[0], parts[1])
		if err != nil || got != want {
			t.Fatalf("rustTargetTriple(%s) = %q, %v; want %q", platform, got, err, want)
		}
	}
	if _, err := rustTargetTriple("windows", "amd64"); err == nil {
		t.Fatalf("unsupported platform should return an error")
	}
	luaCases := map[string]string{
		"darwin/arm64": "darwin-arm64",
		"darwin/amd64": "darwin-x64",
		"linux/amd64":  "linux-x64",
		"linux/arm64":  "linux-arm64",
	}
	for platform, want := range luaCases {
		parts := strings.SplitN(platform, "/", 2)
		got, err := luaPlatform(parts[0], parts[1])
		if err != nil || got != want {
			t.Fatalf("luaPlatform(%s) = %q, %v; want %q", platform, got, err, want)
		}
	}
	names := luaAssetNames("3.19.4", "linux-x64")
	if names[0] != "lua-language-server-3.19.4-linux-x64.tar.gz" {
		t.Fatalf("wrong LuaLS asset name: %v", names)
	}
	names = luaAssetNames("v3.20.0", "darwin-arm64")
	if names[0] != "lua-language-server-3.20.0-darwin-arm64.tar.gz" || names[1] != "lua-language-server-v3.20.0-darwin-arm64.tar.gz" {
		t.Fatalf("wrong LuaLS asset candidates with a v prefix: %v", names)
	}
	clangNames := clangdAssetNames("23.1.0", "darwin")
	if clangNames[0] != "clangd-mac-23.1.0.zip" {
		t.Fatalf("wrong clangd macOS asset name: %v", clangNames)
	}
	clangNames = clangdAssetNames("23.1.0", "linux")
	if clangNames[0] != "clangd-linux-23.1.0.zip" {
		t.Fatalf("wrong clangd Linux asset name: %v", clangNames)
	}
	rustNames := rustAssetNames("aarch64-apple-darwin")
	if rustNames[0] != "rust-analyzer-aarch64-apple-darwin.gz" {
		t.Fatalf("wrong rust-analyzer asset candidates: %v", rustNames)
	}
	tyCases := map[string]string{
		"darwin/arm64": "aarch64-apple-darwin",
		"darwin/amd64": "x86_64-apple-darwin",
		"linux/amd64":  "x86_64-unknown-linux-gnu",
		"linux/arm64":  "aarch64-unknown-linux-gnu",
	}
	for platform, want := range tyCases {
		parts := strings.SplitN(platform, "/", 2)
		got, err := tyTargetTriple(parts[0], parts[1])
		if err != nil || got != want {
			t.Fatalf("tyTargetTriple(%s) = %q, %v; want %q", platform, got, err, want)
		}
	}
	if _, err := tyTargetTriple("windows", "amd64"); err == nil {
		t.Fatalf("unsupported ty platform should return an error")
	}
	tyNames := tyAssetNames("aarch64-apple-darwin")
	if tyNames[0] != "ty-aarch64-apple-darwin.tar.gz" {
		t.Fatalf("wrong ty asset candidates: %v", tyNames)
	}
}

// TestPackageSpecs verifies the exact package specification parser used by native npm packages.
func TestPackageSpecs(t *testing.T) {
	for spec, want := range map[string][2]string{
		"typescript@7.1.2":                               {"typescript", "7.1.2"},
		"@typescript/typescript-darwin-arm64@7.1.2":      {"@typescript/typescript-darwin-arm64", "7.1.2"},
		"@typescript/typescript-darwin-arm64@7.1.2-rc.1": {"@typescript/typescript-darwin-arm64", "7.1.2-rc.1"},
	} {
		name, version, err := splitPackageSpec(spec)
		if err != nil || name != want[0] || version != want[1] {
			t.Fatalf("splitPackageSpec(%q) = %q, %q, %v; want %q, %q", spec, name, version, err, want[0], want[1])
		}
	}
	for _, spec := range []string{"", "typescript", "@7.1.2", "typescript@"} {
		if _, _, err := splitPackageSpec(spec); err == nil {
			t.Fatalf("splitPackageSpec(%q) should fail", spec)
		}
	}
	if got, want := npmPackageMetadataURL("@typescript/typescript-darwin-arm64", "7.1.2"),
		"https://registry.npmjs.org/@typescript%2Ftypescript-darwin-arm64/7.1.2"; got != want {
		t.Fatalf("npmPackageMetadataURL = %q, want %q", got, want)
	}
}

// TestVerifyFileIntegrity verifies that downloaded packages are rejected when their digest differs.
func TestVerifyFileIntegrity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "package.tgz")
	content := []byte("deterministic package bytes")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	sha512Sum := sha512.Sum512(content)
	integrity := "sha512-" + base64.StdEncoding.EncodeToString(sha512Sum[:])
	if err := verifyFileIntegrity(path, integrity, ""); err != nil {
		t.Fatalf("valid sha512 integrity rejected: %v", err)
	}
	sha1Sum := sha1.Sum(content)
	if err := verifyFileIntegrity(path, "", fmt.Sprintf("%x", sha1Sum)); err != nil {
		t.Fatalf("valid sha1 shasum rejected: %v", err)
	}
	if err := verifyFileIntegrity(path, "sha512-"+base64.StdEncoding.EncodeToString([]byte("wrong")), ""); err == nil {
		t.Fatalf("mismatched integrity should be rejected")
	}
	if err := verifyFileIntegrity(path, "", ""); err == nil {
		t.Fatalf("package without integrity information should be rejected")
	}
}

// TestManagedOnlyIgnoresPath verifies that the native TypeScript server is never resolved from an
// unrelated global tsc binary on PATH, while an explicit user configuration still wins.
func TestManagedOnlyIgnoresPath(t *testing.T) {
	resolver := NewResolver(filepath.Join(t.TempDir(), "lsp"), nil)
	if _, err := resolver.Resolve(context.Background(), "typescript"); err == nil {
		t.Fatalf("typescript should require a managed installation")
	} else {
		var lspErr *Error
		if !errors.As(err, &lspErr) || lspErr.Code != CodeServerNotFound {
			t.Fatalf("typescript should report server_not_found, got %v", err)
		}
	}

	fakeTSC := filepath.Join(t.TempDir(), "tsc")
	if err := os.WriteFile(fakeTSC, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake tsc: %v", err)
	}
	configured := NewResolver(filepath.Join(t.TempDir(), "lsp"), map[string]config.LSPConfig{
		"typescript": {Command: fakeTSC},
	})
	resolved, err := configured.Resolve(context.Background(), "typescript")
	if err != nil || resolved.Source != SourceConfig || resolved.Command != fakeTSC {
		t.Fatalf("explicit typescript configuration should still resolve: %+v err=%v", resolved, err)
	}
}

// TestReleaseURLs verifies that API assets are preferred and that download URLs are constructed from the tag when missing.
func TestReleaseURLs(t *testing.T) {
	assets := []releaseAsset{
		{Name: "other.zip", URL: "https://example.invalid/other.zip"},
		{Name: "clangd-mac-23.1.0.zip", URL: "https://example.invalid/clangd.zip"},
	}
	urls := releaseURLs("clangd/clangd", "23.1.0", assets, []string{"clangd-mac-23.1.0.zip"})
	if len(urls) != 1 || urls[0] != "https://example.invalid/clangd.zip" {
		t.Fatalf("should select the exact asset provided by the API: %v", urls)
	}
	if got := releaseURLs("clangd/clangd", "23.1.0", assets, []string{"missing.zip"}); len(got) != 0 {
		t.Fatalf("should not invent a URL when API assets do not match: %v", got)
	}
	urls = releaseURLs("LuaLS/lua-language-server", "3.19.4", nil, []string{"lua-language-server-3.19.4-linux-x64.tar.gz"})
	if len(urls) != 1 || urls[0] != "https://github.com/LuaLS/lua-language-server/releases/download/3.19.4/lua-language-server-3.19.4-linux-x64.tar.gz" {
		t.Fatalf("wrong constructed download URL: %v", urls)
	}
}

// zipEntry describes the content and mode of a test zip entry.
type zipEntry struct {
	name    string
	content string
	mode    os.FileMode
	symlink bool
}

func writeTestZip(t *testing.T, path string, entries []zipEntry) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	writer := zip.NewWriter(file)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name}
		mode := entry.mode
		if entry.symlink {
			mode = os.ModeSymlink | 0o777
		}
		header.SetMode(mode)
		part, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatalf("zip create header: %v", err)
		}
		if _, err := part.Write([]byte(entry.content)); err != nil {
			t.Fatalf("zip write: %v", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("file close: %v", err)
	}
}

func writeTestTarGz(t *testing.T, path string, entries []zipEntry) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("create tar: %v", err)
	}
	gz := gzip.NewWriter(file)
	writer := tar.NewWriter(gz)
	for _, entry := range entries {
		header := &tar.Header{Name: entry.name, Mode: int64(entry.mode.Perm()), Size: int64(len(entry.content))}
		switch {
		case entry.symlink:
			header.Typeflag = tar.TypeSymlink
			header.Linkname = entry.content
			header.Size = 0
		case entry.mode.IsDir():
			header.Typeflag = tar.TypeDir
			header.Size = 0
		default:
			header.Typeflag = tar.TypeReg
		}
		if err := writer.WriteHeader(header); err != nil {
			t.Fatalf("tar header: %v", err)
		}
		if header.Typeflag == tar.TypeReg {
			if _, err := writer.Write([]byte(entry.content)); err != nil {
				t.Fatalf("tar write: %v", err)
			}
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("file close: %v", err)
	}
}

// TestExtractZipAndFindFile verifies that normal zip extraction preserves directories and executable bits.
func TestExtractZipAndFindFile(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "dist.zip")
	writeTestZip(t, archive, []zipEntry{
		{name: "pkg/", mode: os.ModeDir | 0o755},
		{name: "pkg/bin/", mode: os.ModeDir | 0o755},
		{name: "pkg/bin/tool", content: "#!/bin/sh\necho tool\n", mode: 0o755},
		{name: "pkg/share/data.txt", content: "data", mode: 0o644},
	})
	dest := filepath.Join(dir, "out")
	if err := extractZip(archive, dest); err != nil {
		t.Fatalf("extractZip: %v", err)
	}
	rel, err := findFile(dest, "tool")
	if err != nil {
		t.Fatalf("findFile: %v", err)
	}
	if rel != filepath.Join("pkg", "bin", "tool") {
		t.Fatalf("wrong relative path returned by findFile: %s", rel)
	}
	info, err := os.Stat(filepath.Join(dest, rel))
	if err != nil {
		t.Fatalf("Stat tool: %v", err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("executable bit lost: %o", info.Mode().Perm())
	}
	if _, err := findFile(dest, "missing"); err == nil {
		t.Fatalf("missing file should return an error")
	}
}

// TestArchiveRejectsTraversalAndUnsafeLinks verifies zip/tar path traversal and out-of-bounds symlink protection.
func TestArchiveRejectsTraversalAndUnsafeLinks(t *testing.T) {
	dir := t.TempDir()
	evil := filepath.Join(dir, "evil.txt")
	zipPath := filepath.Join(dir, "evil.zip")
	writeTestZip(t, zipPath, []zipEntry{{name: "../evil.txt", content: "evil", mode: 0o644}})
	if err := extractZip(zipPath, filepath.Join(dir, "out-zip")); err == nil {
		t.Fatalf("zip path traversal should be rejected")
	}
	if _, err := os.Stat(evil); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("zip path traversal should not write the target file")
	}

	linkZip := filepath.Join(dir, "link.zip")
	writeTestZip(t, linkZip, []zipEntry{{name: "link", content: "../../outside", symlink: true}})
	if err := extractZip(linkZip, filepath.Join(dir, "out-link-zip")); err == nil {
		t.Fatalf("zip out-of-bounds symlink should be rejected")
	}

	tarPath := filepath.Join(dir, "evil.tar.gz")
	writeTestTarGz(t, tarPath, []zipEntry{{name: "../evil-tar.txt", content: "evil", mode: 0o644}})
	if err := extractTarGz(tarPath, filepath.Join(dir, "out-tar")); err == nil {
		t.Fatalf("tar path traversal should be rejected")
	}
	if _, err := os.Stat(filepath.Join(dir, "evil-tar.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tar path traversal should not write the target file")
	}

	linkTar := filepath.Join(dir, "link.tar.gz")
	writeTestTarGz(t, linkTar, []zipEntry{{name: "escape", content: "/etc/passwd", symlink: true}})
	if err := extractTarGz(linkTar, filepath.Join(dir, "out-link-tar")); err == nil {
		t.Fatalf("tar absolute symlink should be rejected")
	}
}

// TestExtractTarGzFullDistribution verifies extraction of a complete directory that keeps adjacent resources, such as LuaLS.
func TestExtractTarGzFullDistribution(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "lua.tar.gz")
	writeTestTarGz(t, archive, []zipEntry{
		{name: "bin/", mode: os.ModeDir | 0o755},
		{name: "bin/lua-language-server", content: "#!/bin/sh\nexit 0\n", mode: 0o755},
		{name: "bin/main.lua", content: "print('lua')", mode: 0o644},
	})
	dest := filepath.Join(dir, "servers", "lua")
	if err := extractTarGz(archive, dest); err != nil {
		t.Fatalf("extractTarGz: %v", err)
	}
	rel, err := findFile(dest, "lua-language-server")
	if err != nil || rel != filepath.Join("bin", "lua-language-server") {
		t.Fatalf("findFile: rel=%q err=%v", rel, err)
	}
	if _, err := os.Stat(filepath.Join(dest, "bin", "main.lua")); err != nil {
		t.Fatalf("adjacent resource main.lua is missing: %v", err)
	}
}

// TestSafeArchivePath verifies path normalization and escape detection.
func TestSafeArchivePath(t *testing.T) {
	base := t.TempDir()
	for _, name := range []string{"a/b.txt", "./a/b.txt", `a\b.txt`, "."} {
		if _, err := safeArchivePath(base, name); err != nil {
			t.Fatalf("valid archive path %q was rejected: %v", name, err)
		}
	}
	for _, name := range []string{"../a", "a/../../b", "/etc/passwd", "a/../../../../b"} {
		if _, err := safeArchivePath(base, name); err == nil {
			t.Fatalf("dangerous archive path %q should be rejected", name)
		}
	}
}

// TestWriteCommandWrapper verifies that the launch script forwards arguments and handles paths with spaces and quotes correctly.
func TestWriteCommandWrapper(t *testing.T) {
	base := t.TempDir()
	targetDir := filepath.Join(base, "dir with ' quote")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	target := filepath.Join(targetDir, "demo tool")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\"\n"
	if err := os.WriteFile(target, []byte(script), 0o755); err != nil {
		t.Fatalf("write target: %v", err)
	}
	binDir := filepath.Join(base, "bin")
	if err := writeCommandWrapper(binDir, "demo", target); err != nil {
		t.Fatalf("writeCommandWrapper: %v", err)
	}
	wrapper := filepath.Join(binDir, "demo")
	output, err := exec.Command(wrapper, "a b", "c").CombinedOutput()
	if err != nil {
		t.Fatalf("failed to run wrapper script: %v (%s)", err, output)
	}
	if string(output) != "a b\nc\n" {
		t.Fatalf("wrapper script forwarded arguments incorrectly: %q", output)
	}
	if err := writeCommandWrapper(binDir, "bad/name", target); err == nil {
		t.Fatalf("invalid command name should be rejected")
	}
}

// TestReplaceDirPreservesNewContent verifies that old content does not remain after replacing a directory.
func TestReplaceDirPreservesNewContent(t *testing.T) {
	base := t.TempDir()
	staged := filepath.Join(base, "stage")
	final := filepath.Join(base, "final")
	if err := os.MkdirAll(staged, 0o755); err != nil {
		t.Fatalf("MkdirAll staged: %v", err)
	}
	if err := os.MkdirAll(final, 0o755); err != nil {
		t.Fatalf("MkdirAll final: %v", err)
	}
	if err := os.WriteFile(filepath.Join(staged, "new.txt"), []byte("new"), 0o644); err != nil {
		t.Fatalf("write staged: %v", err)
	}
	if err := os.WriteFile(filepath.Join(final, "old.txt"), []byte("old"), 0o644); err != nil {
		t.Fatalf("write final: %v", err)
	}
	if err := replaceDir(staged, final); err != nil {
		t.Fatalf("replaceDir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(final, "new.txt")); err != nil {
		t.Fatalf("new directory content is missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(final, "old.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old directory content should not remain")
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".backup-") {
			t.Fatalf("backup directory was not cleaned up: %s", entry.Name())
		}
	}
}

// TestUninstallRemovesOnlyManagedFiles verifies that uninstall only deletes managed content.
func TestUninstallRemovesOnlyManagedFiles(t *testing.T) {
	root := t.TempDir()
	installer := NewInstaller(root)
	for _, path := range []string{
		filepath.Join(root, "bin", "gopls"),
		filepath.Join(root, "servers", "go", "some-file"),
		filepath.Join(root, "bin", "unrelated-tool"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o755); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
	}
	result, err := installer.Uninstall("go")
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if !result.OK || !result.Removed || len(result.RemovedAt) != 2 {
		t.Fatalf("unexpected uninstall result: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(root, "bin", "gopls")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("gopls wrapper script should be deleted")
	}
	if _, err := os.Stat(filepath.Join(root, "bin", "unrelated-tool")); err != nil {
		t.Fatalf("unmanaged file should not be deleted: %v", err)
	}
	if _, err := installer.Uninstall("go"); err == nil {
		t.Fatalf("repeated uninstall should return not_installed")
	} else {
		var lspErr *Error
		if !errors.As(err, &lspErr) || lspErr.Code != CodeNotInstalled {
			t.Fatalf("should return not_installed, got %v", err)
		}
	}
}

// TestLanguageStatus summarizes installation status and resolves available paths.
func TestLanguageStatus(t *testing.T) {
	root := filepath.Join(t.TempDir(), "lsp")
	installer := NewInstaller(root)
	resolver := NewResolver(root, nil)
	statuses := installer.Statuses(context.Background(), resolver)
	if len(statuses) != len(registry) {
		t.Fatalf("wrong number of statuses: %d", len(statuses))
	}
	path := filepath.Join(root, "bin", "gopls")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write gopls: %v", err)
	}
	status, err := installer.Status(context.Background(), resolver, "go")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !status.Installed || !status.Available || status.Source != SourceManaged || status.Path != path {
		t.Fatalf("unexpected go status: %+v", status)
	}
	if got := strings.Join(status.Aliases, ","); got != "golang" {
		t.Fatalf("unexpected go aliases: %q", got)
	}
	for language, want := range map[string]string{
		"typescript": "javascript,js,ts",
		"python":     "py,python3",
		"rust":       "rs",
		"cpp":        "c,c++,cc,cxx",
		"bash":       "sh,shell,shellscript",
		"yaml":       "yml",
		"json":       "jsonc",
		"html":       "htm,xhtml",
		"css":        "less,scss",
		"markdown":   "md",
		"dockerfile": "containerfile,docker",
		"graphql":    "gql",
		"vim":        "vimscript",
	} {
		definition, _ := DefinitionFor(language)
		item, err := installer.Status(context.Background(), resolver, definition.ID)
		if err != nil {
			t.Fatalf("Status(%s): %v", language, err)
		}
		if got := strings.Join(item.Aliases, ","); got != want {
			t.Fatalf("unexpected %s aliases: got %q want %q", language, got, want)
		}
	}
}
