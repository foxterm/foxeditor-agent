package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLoadCreatesSecureDefaultConfig verifies that the first run generates an fxe_ token,
// 0600 permissions, the three local feature flags, and no remote settings.
func TestLoadCreatesSecureDefaultConfig(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !strings.HasPrefix(cfg.Token, TokenPrefix) {
		t.Fatalf("invalid token prefix: %q", cfg.Token)
	}
	if len(cfg.Token) != len(TokenPrefix)+TokenBytes*2 {
		t.Fatalf("invalid token length: %d", len(cfg.Token))
	}
	if cfg.Host != DefaultHost || cfg.Port != DefaultPort {
		t.Fatalf("invalid default address: %s:%d", cfg.Host, cfg.Port)
	}
	if !cfg.EnableLSP || !cfg.EnableTerminal {
		t.Fatalf("all default local feature flags should be enabled: %+v", cfg)
	}
	info, err := os.Stat(store.Path())
	if err != nil {
		t.Fatalf("Stat config: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config file permissions should be 0600, got %o", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("Stat dir: %v", err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("config directory permissions should be 0700, got %o", dirInfo.Mode().Perm())
	}
	// The persisted JSON must use the top-level flag names defined by the specification.
	raw, err := os.ReadFile(store.Path())
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var object map[string]any
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatalf("config file is not valid JSON: %v", err)
	}
	for _, key := range []string{"host", "port", "token", "enable_lsp", "enable_terminal"} {
		if _, ok := object[key]; !ok {
			t.Fatalf("config file is missing field %q", key)
		}
	}
	for _, key := range []string{"lan", "mdns", "enable_fs", "enable_task", "enable_installer", "enable_forward", "forward_allow_hosts"} {
		if _, ok := object[key]; ok {
			t.Fatalf("local-only config file must not persist removed field %q", key)
		}
	}
}

// TestPartialConfigMergesDefaults verifies that missing flags default to true and explicit false values are preserved.
func TestPartialConfigMergesDefaults(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	data := []byte(`{
		"port": 6001,
		"token": "fxe_existing",
		"enable_terminal": false,
		"lsp": {"go": {"command": "~/custom/gopls", "args": ["-rpc.trace"], "env": {"GOFLAGS": "-mod=mod"}}}
	}`)
	if err := os.WriteFile(store.Path(), data, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatalf("Chmod dir: %v", err)
	}
	cfg, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Host != DefaultHost {
		t.Fatalf("missing host should be filled with the default, got %q", cfg.Host)
	}
	if cfg.Port != 6001 {
		t.Fatalf("port should be 6001, got %d", cfg.Port)
	}
	if cfg.EnableTerminal {
		t.Fatalf("explicitly disabled flags were overwritten: %+v", cfg)
	}
	if !cfg.EnableLSP {
		t.Fatalf("unspecified flags should default to enabled: %+v", cfg)
	}
	if cfg.Token != "fxe_existing" {
		t.Fatalf("existing token should not be overwritten")
	}
	goCfg := cfg.LSP["go"]
	if goCfg.Command != "~/custom/gopls" {
		t.Fatalf("failed to read LSP config: %+v", goCfg)
	}
	if goCfg.Args == nil || len(goCfg.Args) != 1 || goCfg.Args[0] != "-rpc.trace" {
		t.Fatalf("failed to read LSP args: %#v", goCfg.Args)
	}
	info, err := os.Stat(store.Path())
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("permissions should be forced to 0600 after load, got %o", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("Stat dir: %v", err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("directory permissions should be forced to 0700 after load, got %o", dirInfo.Mode().Perm())
	}
}

// TestLegacyRemoteConfigStillLoads verifies that an old agent.json containing
// removed LAN/MDNS/FS/task/forward/installer fields still loads, exposes only
// the local feature set, and is cleaned up on the next save.
func TestLegacyRemoteConfigStillLoads(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	legacy := []byte(`{
		"host": "127.0.0.1",
		"port": 58920,
		"lan": {"enabled": true, "host": "0.0.0.0", "port": 6002},
		"mdns": {"enabled": true},
		"token": "fxe_existing",
		"enable_fs": true,
		"enable_task": true,
		"enable_installer": true,
		"enable_forward": true,
		"forward_allow_hosts": ["*"],
		"enable_lsp": false,
		"enable_terminal": true,
		"session_resume_seconds": 120,
		"lsp": {"go": {"command": "~/custom/gopls"}}
	}`)
	if err := os.WriteFile(store.Path(), legacy, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	cfg, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Token != "fxe_existing" {
		t.Fatalf("existing token should be preserved")
	}
	if cfg.EnableLSP || !cfg.EnableTerminal {
		t.Fatalf("local feature flags were not preserved: %+v", cfg)
	}
	if cfg.SessionResumeSeconds != 120 {
		t.Fatalf("session resume setting was not preserved: %d", cfg.SessionResumeSeconds)
	}
	if cfg.LSP["go"].Command != "~/custom/gopls" {
		t.Fatalf("LSP configuration was not preserved: %+v", cfg.LSP)
	}
	features := cfg.Features()
	if len(features) != 3 || !features["system"] || features["lsp"] || !features["terminal"] {
		t.Fatalf("unexpected local feature set: %+v", features)
	}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	raw, err := os.ReadFile(store.Path())
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var object map[string]any
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatalf("saved config is not valid JSON: %v", err)
	}
	for _, key := range []string{"lan", "mdns", "enable_fs", "enable_task", "enable_installer", "enable_forward", "forward_allow_hosts"} {
		if _, ok := object[key]; ok {
			t.Fatalf("legacy field %q was not removed on save", key)
		}
	}
}

// TestLoadGeneratesMissingToken verifies that a config missing its token is filled in and written back.
func TestLoadGeneratesMissingToken(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(store.Path(), []byte(`{"enable_task": false}`), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	cfg, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !strings.HasPrefix(cfg.Token, TokenPrefix) || len(cfg.Token) != len(TokenPrefix)+TokenBytes*2 {
		t.Fatalf("invalid auto-generated token format: %q", cfg.Token)
	}
	reloaded, err := store.Load()
	if err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if reloaded.Token != cfg.Token {
		t.Fatalf("the filled-in token should be persisted")
	}
}

// TestRotateToken verifies that token rotation generates a new token and keeps secure permissions.
func TestRotateToken(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	before, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	after, err := store.RotateToken()
	if err != nil {
		t.Fatalf("RotateToken: %v", err)
	}
	if before.Token == after.Token {
		t.Fatalf("token did not change after rotation")
	}
	if !strings.HasPrefix(after.Token, TokenPrefix) {
		t.Fatalf("invalid token prefix after rotation: %q", after.Token)
	}
	info, err := os.Stat(store.Path())
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("permissions after rotation should be 0600, got %o", info.Mode().Perm())
	}
	reloaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if reloaded.Token != after.Token {
		t.Fatalf("the rotated token was not persisted")
	}
}

// TestCorruptConfigIsNotOverwritten verifies that a corrupt config returns an error and does not destroy the original file.
func TestCorruptConfigIsNotOverwritten(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(store.Path()), 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	original := []byte("{not-json")
	if err := os.WriteFile(store.Path(), original, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := store.Load(); err == nil {
		t.Fatalf("corrupt config should return an error")
	}
	current, err := os.ReadFile(store.Path())
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(current) != string(original) {
		t.Fatalf("corrupt config should not be overwritten")
	}
}

// TestValidation verifies that invalid hosts, ports, and tokens are rejected.
func TestValidation(t *testing.T) {
	cfg := &Config{Host: "bad host", Port: 70000, Token: "x"}
	if err := cfg.Validate(); err == nil {
		t.Fatalf("invalid config should fail validation")
	}
	cfg = &Config{Host: "127.0.0.1", Port: 1, Token: "a b"}
	if err := cfg.Validate(); err == nil {
		t.Fatalf("token containing whitespace should fail validation")
	}
	cfg = &Config{Host: "127.0.0.1", Port: 1, Token: "fxe_ok"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid config should not fail: %v", err)
	}
	cfg = &Config{Host: "0.0.0.0", Port: 58920, Token: "fxe_ok"}
	if err := cfg.Validate(); err == nil {
		t.Fatalf("non-loopback host should be rejected")
	}
	for _, host := range []string{"localhost", "::1"} {
		cfg = &Config{Host: host, Port: 58920, Token: "fxe_ok"}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("loopback host %q should be accepted: %v", host, err)
		}
	}
}

// TestDirHonorsEnvironmentOverride verifies that FOXEDITOR_HOME can redirect the config directory.
func TestDirHonorsEnvironmentOverride(t *testing.T) {
	override := t.TempDir()
	t.Setenv(EnvHome, override)
	dir, err := Dir()
	if err != nil {
		t.Fatalf("Dir: %v", err)
	}
	if dir != override {
		t.Fatalf("FOXEDITOR_HOME did not take effect: got %s want %s", dir, override)
	}
}
