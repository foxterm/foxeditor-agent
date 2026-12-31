// Package config manages persistence, token generation, and feature flags for ~/.foxeditor/agent.json.
//
// The config file is always written with 0600 permissions, and the config directory
// is tightened to 0700. The FOXEDITOR_HOME environment variable can redirect the
// entire config directory elsewhere (used for tests and multi-instance deployments).
package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

const (
	// AppDirName is the default config directory name.
	AppDirName = ".foxeditor"
	// ConfigFileName is the config file name.
	ConfigFileName = "agent.json"
	// EnvHome overrides the config directory for tests or multi-instance deployments.
	EnvHome = "FOXEDITOR_HOME"
	// TokenPrefix is the fixed prefix of all auto-generated tokens.
	TokenPrefix = "fxe_"
	// TokenBytes is the number of random bytes in a token; hex encoding yields 64 characters.
	TokenBytes = 32
	// DefaultHost only listens on the loopback address by default, avoiding accidental exposure to the local network.
	DefaultHost = "127.0.0.1"
	// DefaultPort is the port the FoxEditor client connects to by default.
	DefaultPort = 58920
	// DefaultLANHost is the default bind address for the TLS LAN listener.
	DefaultLANHost = "0.0.0.0"
	// DefaultLANPort is the default port for the LAN QUIC listener. Zero asks
	// the kernel for a random port; the actual port is published via mDNS.
	DefaultLANPort = 0
)

// LSPConfig describes a user override for the language server launch configuration of a language.
// Command can be an absolute path or an executable name on the login Shell PATH;
// when Args is omitted the built-in defaults are used, and an explicit empty array means no extra arguments.
type LSPConfig struct {
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// LANConfig describes the QUIC LAN listener settings.
type LANConfig struct {
	Enabled bool   `json:"enabled"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
}

// MDNSConfig controls mDNS/DNS-SD advertisement of the LAN QUIC endpoint.
type MDNSConfig struct {
	Enabled bool `json:"enabled"`
}

// Config is the full on-disk configuration. Feature flags are at the top level and the JSON field names match the specification.
type Config struct {
	Host            string     `json:"host"`
	Port            int        `json:"port"`
	LAN             LANConfig  `json:"lan"`
	MDNS            MDNSConfig `json:"mdns"`
	Token           string     `json:"token"`
	EnableFS        bool       `json:"enable_fs"`
	EnableLSP       bool       `json:"enable_lsp"`
	EnableTerminal  bool       `json:"enable_terminal"`
	EnableTask      bool       `json:"enable_task"`
	EnableInstaller bool       `json:"enable_installer"`
	EnableForward   bool       `json:"enable_forward"`
	// SessionResumeSeconds is how long a detached logical session (terminal,
	// LSP, task or watch) is kept alive for reattachment. Zero uses the default.
	SessionResumeSeconds int `json:"session_resume_seconds"`
	// ForwardAllowHosts lists additional hosts reachable through the forward
	// channel. Loopback targets are always allowed; "*" allows any host.
	ForwardAllowHosts []string             `json:"forward_allow_hosts,omitempty"`
	LSP               map[string]LSPConfig `json:"lsp,omitempty"`
}

// defaultConfig returns the defaults other than the token. The caller decides whether
// to generate a token, so deserializing a config file without a token does not waste
// a cryptographic random read.
func defaultConfig() Config {
	return Config{
		Host: DefaultHost,
		Port: DefaultPort,
		LAN: LANConfig{
			Enabled: true,
			Host:    DefaultLANHost,
			Port:    DefaultLANPort,
		},
		MDNS:                 MDNSConfig{Enabled: true},
		EnableFS:             true,
		EnableLSP:            true,
		EnableTerminal:       true,
		EnableTask:           true,
		EnableInstaller:      true,
		EnableForward:        true,
		SessionResumeSeconds: 300,
	}
}

// UnmarshalJSON fills in defaults first and then overrides fields present in the JSON,
// ensuring feature flags missing from older or partial config files still default to true.
func (c *Config) UnmarshalJSON(data []byte) error {
	type plain Config // Use an alias to avoid recursing into UnmarshalJSON.
	base := defaultConfig()
	if err := json.Unmarshal(data, (*plain)(&base)); err != nil {
		return err
	}
	*c = Config(base)
	return nil
}

// Default returns the default configuration with a newly generated token.
func Default() (*Config, error) {
	cfg := defaultConfig()
	token, err := GenerateToken()
	if err != nil {
		return nil, err
	}
	cfg.Token = token
	return &cfg, nil
}

// GenerateToken generates fxe_ plus the hex encoding of 32 cryptographically random bytes.
func GenerateToken() (string, error) {
	buf := make([]byte, TokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("failed to generate access token: %w", err)
	}
	return TokenPrefix + hex.EncodeToString(buf), nil
}

// Normalize fills in defaults for an empty host and port. An explicitly written invalid
// port is not silently corrected, but left for Validate to reject.
func (c *Config) Normalize() {
	c.Host = strings.TrimSpace(c.Host)
	if c.Host == "" {
		c.Host = DefaultHost
	}
	if c.Port == 0 {
		c.Port = DefaultPort
	}
	c.LAN.Host = strings.TrimSpace(c.LAN.Host)
	if c.LAN.Host == "" {
		c.LAN.Host = DefaultLANHost
	}
	// LAN.Port == 0 intentionally means "random port"; do not replace it.
}

// Validate checks whether the configuration is safe to run. Token only needs to be
// non-empty and contain no whitespace; auto-generated tokens always carry the fxe_ prefix.
func (c *Config) Validate() error {
	if c.Host == "" {
		return errors.New("host must not be empty")
	}
	if strings.ContainsAny(c.Host, " \t\r\n/") || strings.Contains(c.Host, "://") {
		return fmt.Errorf("invalid host: %q", c.Host)
	}
	if !isLoopbackHost(c.Host) {
		return fmt.Errorf("host must be a loopback address: %q (use lan for TLS LAN access)", c.Host)
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535, got %d", c.Port)
	}
	if c.SessionResumeSeconds < 0 {
		return errors.New("session_resume_seconds must not be negative")
	}
	if c.LAN.Enabled {
		if c.LAN.Host == "" {
			return errors.New("lan.host must not be empty")
		}
		if strings.ContainsAny(c.LAN.Host, " \t\r\n/") || strings.Contains(c.LAN.Host, "://") {
			return fmt.Errorf("invalid lan host: %q", c.LAN.Host)
		}
		if c.LAN.Port < 0 || c.LAN.Port > 65535 {
			return fmt.Errorf("lan.port must be between 0 and 65535, got %d", c.LAN.Port)
		}
		if c.LAN.Port != 0 && c.LAN.Port == c.Port {
			return fmt.Errorf("lan.port must differ from port (%d)", c.Port)
		}
	}
	if c.Token == "" {
		return errors.New("token must not be empty")
	}
	if strings.ContainsAny(c.Token, " \t\r\n") {
		return errors.New("token must not contain whitespace")
	}
	return nil
}

// isLoopbackHost reports whether host is a loopback hostname or IP address.
func isLoopbackHost(host string) bool {
	host = strings.TrimSpace(host)
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Enabled returns the feature flag state for a channel name. The system channel is always available.
func (c *Config) Enabled(channel string) bool {
	switch channel {
	case protocol.ChannelSystem:
		return true
	case protocol.ChannelFS:
		return c.EnableFS
	case protocol.ChannelLSP:
		return c.EnableLSP
	case protocol.ChannelTerminal:
		return c.EnableTerminal
	case protocol.ChannelTask:
		return c.EnableTask
	case protocol.ChannelInstaller:
		return c.EnableInstaller
	case protocol.ChannelForward:
		return c.EnableForward
	default:
		return false
	}
}

// Features returns the feature-flag map for protocol output.
func (c *Config) Features() map[string]bool {
	return map[string]bool{
		protocol.ChannelSystem:    true,
		protocol.ChannelFS:        c.EnableFS,
		protocol.ChannelLSP:       c.EnableLSP,
		protocol.ChannelTerminal:  c.EnableTerminal,
		protocol.ChannelTask:      c.EnableTask,
		protocol.ChannelInstaller: c.EnableInstaller,
		protocol.ChannelForward:   c.EnableForward,
	}
}

// ForwardHostAllowed reports whether the forward channel may dial host.
// Loopback targets are always allowed; additional hosts come from
// forward_allow_hosts. An entry of "*" allows any host.
func (c *Config) ForwardHostAllowed(host string) bool {
	normalized := strings.ToLower(strings.TrimSpace(host))
	if normalized == "" {
		return false
	}
	if normalized == "localhost" || normalized == "127.0.0.1" || normalized == "::1" {
		return true
	}
	for _, allowed := range c.ForwardAllowHosts {
		allowed = strings.ToLower(strings.TrimSpace(allowed))
		if allowed == "*" || allowed == normalized {
			return true
		}
	}
	return false
}

// Dir returns the config directory. FOXEDITOR_HOME takes precedence; otherwise $HOME/.foxeditor is used.
func Dir() (string, error) {
	if override := strings.TrimSpace(os.Getenv(EnvHome)); override != "" {
		expanded, err := ExpandHome(override)
		if err != nil {
			return "", err
		}
		abs, err := filepath.Abs(expanded)
		if err != nil {
			return "", fmt.Errorf("failed to resolve config directory: %w", err)
		}
		return filepath.Clean(abs), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to determine user home directory: %w", err)
	}
	return filepath.Join(home, AppDirName), nil
}

// ExpandHome expands a leading ~ or ~/ in a path. The ~user form for other users is not expanded.
func ExpandHome(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("failed to determine user home directory: %w", err)
		}
		if path == "~" {
			return home, nil
		}
		return filepath.Join(home, path[2:]), nil
	}
	return path, nil
}

// Store wraps reading, writing, and token rotation for a specific config file path.
type Store struct {
	dir  string
	path string
}

// NewStore creates a config file store in the given directory. An empty directory is equivalent to Dir().
func NewStore(dir string) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		defaultDir, err := Dir()
		if err != nil {
			return nil, err
		}
		dir = defaultDir
	}
	expanded, err := ExpandHome(dir)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve config directory: %w", err)
	}
	abs = filepath.Clean(abs)
	return &Store{dir: abs, path: filepath.Join(abs, ConfigFileName)}, nil
}

// DefaultStore returns the Store for the default config directory.
func DefaultStore() (*Store, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	return NewStore(dir)
}

// Dir returns the absolute config directory path.
func (s *Store) Dir() string { return s.dir }

// Path returns the absolute config file path.
func (s *Store) Path() string { return s.path }

// LSPRoot returns the root directory for managed language servers (<config dir>/lsp).
func (s *Store) LSPRoot() string { return filepath.Join(s.dir, "lsp") }

// TLSDir returns the directory holding the LAN TLS certificate and key.
func (s *Store) TLSDir() string { return filepath.Join(s.dir, "tls") }

// Load reads the config; if the file does not exist it creates a new config with a random token.
// After a successful read, the file permissions are forced to 0600; a missing token is auto-generated
// and written back.
func (s *Store) Load() (*Config, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("failed to read config %s: %w", s.path, err)
		}
		cfg, genErr := Default()
		if genErr != nil {
			return nil, genErr
		}
		if saveErr := s.Save(cfg); saveErr != nil {
			return nil, saveErr
		}
		return cfg, nil
	}

	cfg := &Config{}
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("failed to parse config %s: %w", s.path, err)
	}
	changed := false
	if cfg.Token == "" {
		token, genErr := GenerateToken()
		if genErr != nil {
			return nil, genErr
		}
		cfg.Token = token
		changed = true
	}
	beforeHost, beforePort := cfg.Host, cfg.Port
	cfg.Normalize()
	if beforeHost != cfg.Host || beforePort != cfg.Port {
		changed = true
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config %s: %w", s.path, err)
	}
	// Even if the user changed permissions manually, tighten them back to 0600 on every load.
	if err := os.Chmod(s.path, 0o600); err != nil {
		return nil, fmt.Errorf("failed to set config permissions to 0600: %w", err)
	}
	// Directory permissions are also tightened on every load, so the config file cannot be replaced in a permissive directory.
	if err := os.Chmod(s.dir, 0o700); err != nil {
		return nil, fmt.Errorf("failed to set config directory permissions to 0700: %w", err)
	}
	if changed {
		if err := s.Save(cfg); err != nil {
			return nil, err
		}
	}
	return cfg, nil
}

// Save writes the config atomically, ensuring both the temporary and final file permissions are 0600.
func (s *Store) Save(cfg *Config) error {
	if cfg == nil {
		return errors.New("cannot save an empty config")
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to serialize config: %w", err)
	}
	data = append(data, '\n')

	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("failed to create config directory %s: %w", s.dir, err)
	}
	if err := os.Chmod(s.dir, 0o700); err != nil {
		return fmt.Errorf("failed to set config directory permissions to 0700: %w", err)
	}

	tmp, err := os.CreateTemp(s.dir, ".agent-*.json.tmp")
	if err != nil {
		return fmt.Errorf("failed to create temporary config file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	// CreateTemp uses 0600 by default on Unix; chmod explicitly once more to avoid umask effects.
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to set temporary config permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to write temporary config: %w", err)
	}
	// fsync ensures the config does not become an empty file on power loss.
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to sync temporary config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to close temporary config: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return fmt.Errorf("failed to replace config file: %w", err)
	}
	cleanup = false
	if err := os.Chmod(s.path, 0o600); err != nil {
		return fmt.Errorf("failed to set config permissions to 0600: %w", err)
	}
	// Best-effort sync of the parent directory entry; some filesystems do not support directory fsync, and failure does not affect config correctness.
	if dirFile, openErr := os.Open(s.dir); openErr == nil {
		_ = dirFile.Sync()
		_ = dirFile.Close()
	}
	return nil
}

// RotateToken generates a new token and persists it immediately. A running
// daemon reloads it from the config file and closes old connections.
func (s *Store) RotateToken() (*Config, error) {
	cfg, err := s.Load()
	if err != nil {
		return nil, err
	}
	token, err := GenerateToken()
	if err != nil {
		return nil, err
	}
	cfg.Token = token
	if err := s.Save(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}
