package agent

import (
	"fmt"
	"strings"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
)

// InstallerLanguage describes a language supported by the agent installer.
type InstallerLanguage struct {
	// Language is the canonical language identifier.
	Language string
	// Name is the display name.
	Name string
	// Summary is the agent's description of the language server. It is called
	// Summary rather than Description because NSObject already defines a
	// description property.
	Summary string
	// Binary is the default language server executable name.
	Binary string
	// Method is the installation strategy, such as go-install or npm.
	Method string
	// Installed is true when a managed installation is present.
	Installed bool
	// Available is true when the server resolves through any lookup source.
	Available bool
	// Source reports how the server was resolved (config, managed or path).
	Source string
	// Path is the resolved executable path, when available.
	Path string
	// Repo is the GitHub Releases repository used by download-based installers.
	Repo string
	// DefaultArgs are the default arguments used to launch the server.
	DefaultArgs *StringList
	// Requirements lists the system tools required before installation.
	Requirements *StringList
}

// InstallerList is returned by ListInstallerLanguages.
type InstallerList struct {
	languages []InstallerLanguage
}

// Count returns the number of registered languages.
func (l *InstallerList) Count() int {
	if l == nil {
		return 0
	}
	return len(l.languages)
}

// At returns a copy of the language at index, or nil when out of range.
func (l *InstallerList) At(index int) *InstallerLanguage {
	if l == nil || index < 0 || index >= len(l.languages) {
		return nil
	}
	language := l.languages[index]
	return &language
}

// InstallResult is returned by InstallLanguage.
type InstallResult struct {
	// Language is the canonical language identifier.
	Language string
	// Binary is the primary installed executable name.
	Binary string
	// Path is the absolute path of the primary executable.
	Path string
	// Binaries lists every executable exposed by the installation.
	Binaries *StringList
}

// UninstallResult is returned by UninstallLanguage.
type UninstallResult struct {
	// Language is the canonical language identifier.
	Language string
	// Removed reports whether managed files were removed.
	Removed bool
	// RemovedPaths lists the managed paths that were removed.
	RemovedPaths *StringList
}

type installerLanguageWire struct {
	Language     string   `json:"language"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Binary       string   `json:"binary"`
	Method       string   `json:"method"`
	Installed    bool     `json:"installed"`
	Available    bool     `json:"available"`
	Source       string   `json:"source"`
	Path         string   `json:"path"`
	DefaultArgs  []string `json:"defaultArgs"`
	Requirements []string `json:"requirements"`
	Repo         string   `json:"repo"`
}

type installerListWire struct {
	Languages []installerLanguageWire `json:"languages"`
}

type installWire struct {
	Language string   `json:"language"`
	Binary   string   `json:"binary"`
	Path     string   `json:"path"`
	Binaries []string `json:"binaries"`
}

type uninstallWire struct {
	Language     string   `json:"language"`
	Removed      bool     `json:"removed"`
	RemovedPaths []string `json:"removedPaths"`
}

// InstallLanguage installs or updates a language server and waits for completion.
//
// The request can take several minutes because the agent downloads and
// installs packages. Progress events are delivered to the EventHandler with
// Channel installer and Action progress. Pass a non-empty sessionID if you
// want to correlate those progress events with this installation; the agent
// does not include the session id in the final result.
func (s *Session) InstallLanguage(language, sessionID string) (*InstallResult, error) {
	if strings.TrimSpace(language) == "" {
		return nil, fmt.Errorf("language must not be empty")
	}
	response, err := s.doRequest(&RequestOptions{
		Channel:     protocol.ChannelInstaller,
		Action:      "install",
		SessionID:   sessionID,
		Language:    language,
		PayloadJSON: "{}",
	})
	if err != nil {
		return nil, err
	}
	var wire installWire
	if err := decodeResult(response, &wire); err != nil {
		return nil, err
	}
	return &InstallResult{
		Language: wire.Language,
		Binary:   wire.Binary,
		Path:     wire.Path,
		Binaries: newStringList(wire.Binaries),
	}, nil
}

// UninstallLanguage removes only files managed by the agent for a language.
func (s *Session) UninstallLanguage(language string) (*UninstallResult, error) {
	if strings.TrimSpace(language) == "" {
		return nil, fmt.Errorf("language must not be empty")
	}
	response, err := s.doRequest(&RequestOptions{
		Channel:     protocol.ChannelInstaller,
		Action:      "uninstall",
		Language:    language,
		PayloadJSON: "{}",
	})
	if err != nil {
		return nil, err
	}
	var wire uninstallWire
	if err := decodeResult(response, &wire); err != nil {
		return nil, err
	}
	return &UninstallResult{
		Language:     wire.Language,
		Removed:      wire.Removed,
		RemovedPaths: newStringList(wire.RemovedPaths),
	}, nil
}

// ListInstallerLanguages returns the installer registry and current status of
// every supported language.
func (s *Session) ListInstallerLanguages() (*InstallerList, error) {
	response, err := s.doRequest(&RequestOptions{
		Channel:     protocol.ChannelInstaller,
		Action:      "list",
		PayloadJSON: "{}",
	})
	if err != nil {
		return nil, err
	}
	var wire installerListWire
	if err := decodeResult(response, &wire); err != nil {
		return nil, err
	}
	result := &InstallerList{languages: make([]InstallerLanguage, len(wire.Languages))}
	for i, language := range wire.Languages {
		result.languages[i] = InstallerLanguage{
			Language:     language.Language,
			Name:         language.Name,
			Summary:      language.Description,
			Binary:       language.Binary,
			Method:       language.Method,
			Installed:    language.Installed,
			Available:    language.Available,
			Source:       language.Source,
			Path:         language.Path,
			Repo:         language.Repo,
			DefaultArgs:  newStringList(language.DefaultArgs),
			Requirements: newStringList(language.Requirements),
		}
	}
	return result, nil
}
