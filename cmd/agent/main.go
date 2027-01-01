// foxeditor-agent is the remote development daemon for FoxEditor. This file
// implements the CLI entry point: start, token, lsp, doctor, service, and
// version/help.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/foxterm/foxeditor-agent/internal/config"
	"github.com/foxterm/foxeditor-agent/internal/lsp"
	"github.com/foxterm/foxeditor-agent/internal/mdns"
	"github.com/foxterm/foxeditor-agent/internal/server"
	"github.com/foxterm/foxeditor-agent/internal/service"
)

// The following variables are injected at build time via -ldflags.
var (
	version   = "dev"
	commit    = "unknown"
	buildDate = "unknown"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is the testable command dispatch entry point.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}
	switch args[0] {
	case "start":
		return runStart(args[1:], stderr)
	case "token":
		return runToken(args[1:], stdout, stderr)
	case "discover":
		return runDiscover(args[1:], stdout, stderr)
	case "lsp":
		return runLSP(args[1:], stdout, stderr)
	case "doctor":
		return runDoctor(args[1:], stdout, stderr)
	case "service":
		return runService(args[1:], stdout, stderr)
	case "version", "--version", "-version":
		printVersion(stdout)
		return 0
	case "help", "--help", "-h":
		printUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command: %s\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

// printUsage prints command-line help.
func printUsage(w io.Writer) {
	fmt.Fprint(w, `foxeditor-agent - FoxEditor remote development daemon

Usage:
  foxeditor-agent <command> [options]

Commands:
  start [--host HOST] [--port PORT]
        Start the agent in the foreground. --host must be a loopback address;
        the local QUIC listener uses the fixed loopback port. The LAN QUIC
        port defaults to random and is advertised over mDNS; see "lan" and
        "mdns" in agent.json.
        Explicit --host/--port values are persisted to agent.json so that
        "token" prints matching details.
  token [--rotate]
        Print Host, Port, Token and the foxeditor:// import URI.
        --rotate generates and persists a new token; a running agent reloads it.
  discover [--timeout DURATION] [--json] [--port PORT]
        Discover foxeditor-agent instances on the LAN with mDNS/DNS-SD and
        print their QUIC endpoints and TLS certificate fingerprints.
  lsp list
        Show installed/available language servers.
  lsp install <language>
        Install or update a language server; run foxeditor-agent lsp --help
        for the full language and alias list.
  lsp uninstall <language>
        Remove only agent-managed files for a language.
  doctor [--json]
        Inspect OS, architecture, shell, toolchains and language servers.
  service install|uninstall|status
        Manage the launchd (macOS) or systemd (Linux) service.
  version
        Print version and build information.
  help
        Show this help.

Environment:
  FOXEDITOR_HOME   Override the ~/.foxeditor configuration directory.
  GITHUB_TOKEN     Optional token used when querying GitHub Releases API.
`)
}

// printVersion prints build information.
func printVersion(w io.Writer) {
	fmt.Fprintf(w, "foxeditor-agent %s (commit %s, built %s, %s/%s)\n", version, commit, buildDate, runtime.GOOS, runtime.GOARCH)
}

// newFlagSet creates a FlagSet with unified output and error prefixes.
func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

// parseFlagSet handles -h and parse errors, and reports whether execution can
// continue.
func parseFlagSet(fs *flag.FlagSet, args []string) (bool, int) {
	err := fs.Parse(args)
	if err == nil {
		return true, 0
	}
	if errors.Is(err, flag.ErrHelp) {
		return false, 0
	}
	return false, 2
}

// loadStore creates the default config store and loads the config (the first
// run generates a key automatically).
func loadStore() (*config.Store, *config.Config, error) {
	store, err := config.DefaultStore()
	if err != nil {
		return nil, nil, err
	}
	cfg, err := store.Load()
	if err != nil {
		return nil, nil, err
	}
	return store, cfg, nil
}

// signalContext creates a context that responds to SIGINT/SIGTERM.
func signalContext() (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	return ctx, stop
}

// runStart starts the server in the foreground.
func runStart(args []string, stderr io.Writer) int {
	fs := newFlagSet("start", stderr)
	host := fs.String("host", "", "loopback listen host (default from agent.json / 127.0.0.1)")
	port := fs.Int("port", 0, "listen port (default from agent.json / 58920)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: foxeditor-agent start [--host HOST] [--port PORT]")
		fs.PrintDefaults()
	}
	if cont, code := parseFlagSet(fs, args); !cont {
		return code
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "start does not accept positional arguments")
		return 2
	}

	store, cfg, err := loadStore()
	if err != nil {
		fmt.Fprintf(stderr, "failed to load config: %v\n", err)
		return 1
	}
	hostSet, portSet := false, false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "host":
			hostSet = true
		case "port":
			portSet = true
		}
	})
	changed := false
	if hostSet {
		if strings.TrimSpace(*host) == "" {
			fmt.Fprintln(stderr, "--host must not be empty")
			return 2
		}
		cfg.Host = strings.TrimSpace(*host)
		changed = true
	}
	if portSet {
		if *port < 1 || *port > 65535 {
			fmt.Fprintln(stderr, "--port must be between 1 and 65535")
			return 2
		}
		cfg.Port = *port
		changed = true
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(stderr, "invalid config: %v\n", err)
		return 1
	}
	if changed {
		if err := store.Save(cfg); err != nil {
			fmt.Fprintf(stderr, "failed to save config: %v\n", err)
			return 1
		}
	}

	logger := log.New(stderr, "foxeditor-agent: ", log.LstdFlags)
	logger.Printf("Config file: %s (use `foxeditor-agent token` to view connection details)", store.Path())
	srv, err := server.New(cfg, server.Options{
		Version:     version,
		Logger:      logger,
		LSPRoot:     store.LSPRoot(),
		TLSDir:      store.TLSDir(),
		ConfigStore: store,
	})
	if err != nil {
		fmt.Fprintf(stderr, "failed to initialize server: %v\n", err)
		return 1
	}
	ctx, stop := signalContext()
	defer stop()
	if err := srv.Run(ctx); err != nil {
		fmt.Fprintf(stderr, "server failed: %v\n", err)
		return 1
	}
	return 0
}

// runToken prints connection details; --rotate generates and saves a new token.
func runToken(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("token", stderr)
	rotate := fs.Bool("rotate", false, "generate and persist a new token")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: foxeditor-agent token [--rotate]")
		fs.PrintDefaults()
	}
	if cont, code := parseFlagSet(fs, args); !cont {
		return code
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "token does not accept positional arguments")
		return 2
	}
	store, err := config.DefaultStore()
	if err != nil {
		fmt.Fprintf(stderr, "unable to determine config directory: %v\n", err)
		return 1
	}
	var cfg *config.Config
	if *rotate {
		cfg, err = store.RotateToken()
		if err != nil {
			fmt.Fprintf(stderr, "failed to rotate token: %v\n", err)
			return 1
		}
		fmt.Fprintln(stderr, "Token rotated; a running agent reloads it from agent.json automatically.")
	} else {
		cfg, err = store.Load()
		if err != nil {
			fmt.Fprintf(stderr, "failed to load config: %v\n", err)
			return 1
		}
	}
	fmt.Fprintf(stdout, "Host: %s\n", cfg.Host)
	fmt.Fprintf(stdout, "Port: %d\n", cfg.Port)
	fmt.Fprintf(stdout, "Token: %s\n", cfg.Token)
	fmt.Fprintf(stdout, "URI: %s\n", connectionURI(cfg))
	return 0
}

// connectionURI builds the FoxEditor one-click import URI.
func connectionURI(cfg *config.Config) string {
	return fmt.Sprintf("foxeditor://connect?host=%s&port=%d&token=%s",
		url.QueryEscape(cfg.Host), cfg.Port, url.QueryEscape(cfg.Token))
}

// runDiscover discovers foxeditor-agent instances on the LAN using
// mDNS/DNS-SD and prints their QUIC endpoints.
func runDiscover(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("discover", stderr)
	timeout := fs.Duration("timeout", 3*time.Second, "how long to browse for mDNS replies")
	jsonOutput := fs.Bool("json", false, "print results as JSON")
	port := fs.Int("port", 0, "mDNS port (default 5353)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: foxeditor-agent discover [--timeout DURATION] [--json] [--port PORT]")
		fs.PrintDefaults()
	}
	if cont, code := parseFlagSet(fs, args); !cont {
		return code
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "discover does not accept positional arguments")
		return 2
	}
	if *timeout <= 0 {
		fmt.Fprintln(stderr, "--timeout must be greater than zero")
		return 2
	}
	if *port < 0 || *port > 65535 {
		fmt.Fprintln(stderr, "--port must be between 1 and 65535")
		return 2
	}
	ctx, stop := signalContext()
	defer stop()
	discoveryPort := *port
	if discoveryPort == 0 {
		discoveryPort = mdns.DefaultPort
	}
	endpoints, err := mdns.Browse(ctx, *timeout, mdns.Options{Port: discoveryPort})
	if err != nil {
		fmt.Fprintf(stderr, "discovery failed: %v\n", err)
		return 1
	}
	if *jsonOutput {
		if endpoints == nil {
			endpoints = []mdns.Endpoint{}
		}
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(endpoints); err != nil {
			fmt.Fprintf(stderr, "failed to encode discovery results: %v\n", err)
			return 1
		}
		return 0
	}
	if len(endpoints) == 0 {
		fmt.Fprintln(stdout, "No agents found.")
		return 0
	}
	fmt.Fprintf(stdout, "Found %d agent(s):\n", len(endpoints))
	for _, endpoint := range endpoints {
		fmt.Fprintf(stdout, "%s (%s) port %d\n", endpoint.Instance, endpoint.Host, endpoint.Port)
		for _, ip := range endpoint.IPs {
			fmt.Fprintf(stdout, "  address: %s\n", ip)
		}
		fmt.Fprintf(stdout, "  version: %s\n", endpoint.TXTValue("v"))
		fmt.Fprintf(stdout, "  TLS fingerprint: %s\n", endpoint.TXTValue("fp"))
	}
	return 0
}

// runLSP handles lsp list / install / uninstall.
func runLSP(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printLSPUsage(stderr)
		return 2
	}
	store, cfg, err := loadStore()
	if err != nil {
		fmt.Fprintf(stderr, "failed to load config: %v\n", err)
		return 1
	}
	installer := lsp.NewInstaller(store.LSPRoot())
	resolver := lsp.NewResolver(store.LSPRoot(), cfg.LSP)
	switch args[0] {
	case "list":
		if len(args) != 1 {
			printLSPUsage(stderr)
			return 2
		}
		statuses := installer.Statuses(context.Background(), resolver)
		w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "LANGUAGE\tSERVER\tINSTALLED\tAVAILABLE\tSOURCE\tPATH")
		for _, status := range statuses {
			source := status.Source
			if source == "" {
				source = "-"
			}
			path := status.Path
			if path == "" {
				path = "-"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", status.Language, status.Binary, yesNo(status.Installed), yesNo(status.Available), source, path)
		}
		_ = w.Flush()
		return 0
	case "install":
		if len(args) != 2 {
			printLSPUsage(stderr)
			return 2
		}
		ctx, stop := signalContext()
		defer stop()
		result, installErr := installer.Install(ctx, args[1], func(progress lsp.Progress) {
			if progress.Error != "" {
				return
			}
			fmt.Fprintf(stderr, "[%3d%%] %s\n", progress.Percent, progress.Status)
		})
		if installErr != nil {
			fmt.Fprintf(stderr, "install failed: %v\n", installErr)
			return 1
		}
		fmt.Fprintf(stdout, "Installed %s (%s)\n", result.Language, result.Binary)
		fmt.Fprintf(stdout, "Path: %s\n", result.Path)
		fmt.Fprintf(stdout, "Commands: %s\n", strings.Join(result.Binaries, ", "))
		return 0
	case "uninstall":
		if len(args) != 2 {
			printLSPUsage(stderr)
			return 2
		}
		result, uninstallErr := installer.Uninstall(args[1])
		if uninstallErr != nil {
			fmt.Fprintf(stderr, "uninstall failed: %v\n", uninstallErr)
			return 1
		}
		fmt.Fprintf(stdout, "Uninstalled %s\n", result.Language)
		for _, path := range result.RemovedAt {
			fmt.Fprintf(stdout, "Removed: %s\n", path)
		}
		return 0
	case "help", "--help", "-h":
		printLSPUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown lsp subcommand: %s\n", args[0])
		printLSPUsage(stderr)
		return 2
	}
}

// printLSPUsage prints help for the lsp subcommands.
func printLSPUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: foxeditor-agent lsp <subcommand> [language]

Subcommands:
  list                    List language servers and their install status
  install <language>      Install or update a language server
  uninstall <language>    Remove managed files for a language

Languages:
  go, typescript, php, python, rust, cpp, lua, bash, yaml, json, html, css,
  markdown, dockerfile, vue, svelte, graphql, prisma, vim, sql
  Aliases: golang, ts, js, javascript, py, python3, rs, c, c++, cc, cxx,
  sh, shell, shellscript, yml, jsonc, htm, xhtml, scss, less, md, docker,
  containerfile, gql, vimscript
`)
}

// yesNo converts a boolean to yes/no.
func yesNo(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}

// runDoctor outputs an environment health report.
func runDoctor(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("doctor", stderr)
	asJSON := fs.Bool("json", false, "output JSON")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: foxeditor-agent doctor [--json]")
		fs.PrintDefaults()
	}
	if cont, code := parseFlagSet(fs, args); !cont {
		return code
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "doctor does not accept positional arguments")
		return 2
	}
	store, cfg, err := loadStore()
	if err != nil {
		fmt.Fprintf(stderr, "failed to load config: %v\n", err)
		return 1
	}
	installer := lsp.NewInstaller(store.LSPRoot())
	resolver := lsp.NewResolver(store.LSPRoot(), cfg.LSP)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	report := lsp.Doctor(ctx, resolver, installer, version)
	if *asJSON {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(report); err != nil {
			fmt.Fprintf(stderr, "failed to write JSON: %v\n", err)
			return 1
		}
		return 0
	}
	printDoctorReport(stdout, store, report)
	return 0
}

// printDoctorReport prints the health report in human-readable form.
func printDoctorReport(w io.Writer, store *config.Store, report lsp.DoctorReport) {
	fmt.Fprintln(w, "FoxEditor Agent Doctor")
	fmt.Fprintln(w, "=======================")
	fmt.Fprintf(w, "Agent:    %s\n", report.AgentVersion)
	fmt.Fprintf(w, "Protocol: %s\n", report.ProtocolVersion)
	fmt.Fprintf(w, "System:   %s/%s\n", report.OS, report.Arch)
	fmt.Fprintf(w, "Hostname: %s\n", report.Hostname)
	fmt.Fprintf(w, "Config:   %s", store.Path())
	if info, err := os.Stat(store.Path()); err == nil {
		fmt.Fprintf(w, " (%04o)", info.Mode().Perm())
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "Shell:    %s (%s)\n", report.Shell.Shell, report.Shell.ShellName)
	fmt.Fprintf(w, "PATH:     %s\n", report.Shell.LoginPath)
	if report.Shell.Error != "" {
		fmt.Fprintf(w, "Shell error: %s\n", report.Shell.Error)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Toolchains:")
	for _, tool := range report.Tools {
		if !tool.Available {
			fmt.Fprintf(w, "  [MISSING] %-8s %s\n", tool.Name, tool.Error)
			continue
		}
		versionText := tool.Version
		if versionText == "" {
			versionText = "(version unavailable)"
		}
		fmt.Fprintf(w, "  [OK]      %-8s %s\n", tool.Name, versionText)
		fmt.Fprintf(w, "            %s\n", tool.Path)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Language servers:")
	for _, status := range report.LSPs {
		mark := "[MISSING]"
		if status.Available {
			mark = "[OK]     "
		}
		source := status.Source
		if source == "" {
			source = "-"
		}
		path := status.Path
		if path == "" {
			path = "-"
		}
		fmt.Fprintf(w, "  %s %-11s %-24s source=%s\n", mark, status.Language, status.Binary, source)
		fmt.Fprintf(w, "            %s\n", path)
		if !status.Available {
			fmt.Fprintf(w, "            Install: foxeditor-agent lsp install %s\n", status.Language)
		}
	}
}

// runService manages the launchd/systemd system service.
func runService(args []string, stdout, stderr io.Writer) int {
	return runServicePlatform(args, stdout, stderr, runtime.GOOS, os.Geteuid(), runServiceWithSudo)
}

// runServicePlatform is the testable core of runService. On Linux, install and
// uninstall re-execute through sudo with the absolute binary path; status is
// always queried as the caller.
func runServicePlatform(args []string, stdout, stderr io.Writer, goos string, euid int, elevate func([]string, io.Writer, io.Writer) int) int {
	if len(args) != 1 {
		printServiceUsage(stderr)
		return 2
	}
	switch args[0] {
	case "help", "--help", "-h":
		printServiceUsage(stdout)
		return 0
	case "install", "uninstall", "status":
	default:
		fmt.Fprintf(stderr, "unknown service subcommand: %s\n", args[0])
		printServiceUsage(stderr)
		return 2
	}
	if goos == "linux" && euid != 0 && (args[0] == "install" || args[0] == "uninstall") {
		return elevate(args, stdout, stderr)
	}
	manager, err := service.Current()
	if err != nil {
		fmt.Fprintf(stderr, "failed to initialize service manager: %v\n", err)
		return 1
	}
	switch args[0] {
	case "install":
		path, err := manager.Install()
		if err != nil {
			fmt.Fprintf(stderr, "failed to install service: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Service installed: %s\n", path)
		fmt.Fprintln(stdout, "Use `foxeditor-agent token` to view connection details.")
		return 0
	case "uninstall":
		if err := manager.Uninstall(); err != nil {
			fmt.Fprintf(stderr, "failed to uninstall service: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "Service uninstalled.")
		return 0
	case "status":
		status, err := manager.Status()
		if err != nil {
			fmt.Fprintf(stderr, "failed to query service status: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Platform:  %s\n", status.Platform)
		fmt.Fprintf(stdout, "Installed: %t\n", status.Installed)
		fmt.Fprintf(stdout, "Running:   %t\n", status.Running)
		fmt.Fprintf(stdout, "Path:      %s\n", status.Path)
		fmt.Fprintf(stdout, "Detail:    %s\n", status.Detail)
		return 0
	}
	return 2
}

// runServiceWithSudo re-executes a Linux service install/uninstall through
// sudo using the absolute binary path. This avoids two common failures: sudo
// resets PATH, so a user-local foxeditor-agent is not found, and the Linux
// systemd service requires root.
func runServiceWithSudo(args []string, stdout, stderr io.Writer) int {
	executable, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "failed to locate the foxeditor-agent executable: %v\n", err)
		return 1
	}
	sudo, err := exec.LookPath("sudo")
	if err != nil {
		fmt.Fprintf(stderr, "failed to %s service: the Linux system service requires root; run as root: %s service %s\n", args[0], executable, args[0])
		return 1
	}
	command := exec.Command(sudo, "--", executable, "service", args[0])
	command.Stdin = os.Stdin
	command.Stdout = stdout
	command.Stderr = stderr
	if err := command.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode()
		}
		fmt.Fprintf(stderr, "failed to run sudo: %v\n", err)
		return 1
	}
	return 0
}

// printServiceUsage prints help for the service subcommands.
func printServiceUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: foxeditor-agent service <install|uninstall|status>

macOS:  ~/Library/LaunchAgents/app.foxterm.foxeditor.agent.plist (run as the desktop user)
Linux:  /etc/systemd/system/foxeditor-agent.service (sudo is requested automatically; if invoking sudo manually, pass the absolute binary path)
`)
}
