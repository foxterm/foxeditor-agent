# FoxEditor Agent

**English** | [简体中文](README.zh-CN.md)

Repository: [github.com/foxterm/foxeditor-agent](https://github.com/foxterm/foxeditor-agent)

[![CI](https://github.com/foxterm/foxeditor-agent/actions/workflows/ci.yml/badge.svg)](https://github.com/foxterm/foxeditor-agent/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/foxterm/foxeditor-agent)](https://github.com/foxterm/foxeditor-agent/releases)

FoxEditor Agent is the single-binary remote development daemon for the native FoxEditor code editor. It multiplexes seven capabilities over one token-authenticated QUIC connection:

1. `system` — handshake, host information, feature flags and environment diagnostics.
2. `fs` — scoped remote filesystem operations and recursive change watching.
3. `lsp` — multi-workspace, multi-language LSP 3.17 stdio process pool with exact `Content-Length` framing.
4. `installer` — one-command installation of popular language servers into `~/.foxeditor/lsp/`.
5. `terminal` — full interactive PTY sessions with dynamic `TIOCSWINSZ` resizing.
6. `task` — streaming build/test/Git command runner with process-group cancellation.
7. `forward` — TCP port forwarding over QUIC streams to targets reachable by the agent; loopback targets are allowed by default and additional hosts can be allowlisted.

The agent targets **macOS (`darwin`) and Linux on `amd64` and `arm64`**, ships as a pure-Go static binary (`CGO_ENABLED=0`), and uses direct dependencies `quic-go`, `msgp`, `fsnotify` and `creack/pty`, plus `x/net`/`x/sys` for mDNS and socket options.

## Contents

- [Requirements](#requirements)
- [Quick start](#quick-start)
- [Security model](#security-model)
- [LAN discovery](#lan-discovery)
- [CLI reference](#cli-reference)
- [Configuration](#configuration)
- [Environment](#environment)
- [QUIC protocol](#quic-protocol)
  - [Connection and envelope](#connection-and-envelope)
  - [system](#system-channel)
  - [fs](#fs-channel)
  - [lsp](#lsp-channel)
  - [installer](#installer-channel)
  - [terminal](#terminal-channel)
  - [task](#task-channel)
  - [forward](#forward-channel)
- [Go Mobile client SDK](#go-mobile-client-sdk)
- [Error code reference](#error-code-reference)
- [Language server registry](#language-server-registry)
- [System service](#system-service)
- [Stopping and uninstalling](#stopping-and-uninstalling)
- [Install script](#install-script)
- [Building and testing](#building-and-testing)
- [Project layout](#project-layout)
- [Troubleshooting](#troubleshooting)
- [License](#license)

## Requirements

- Go **1.26 or newer** to build from source or use `--from-source`; release and prebuilt-binary installs do not require Go.
- The Go Mobile client SDK additionally requires macOS with a full Xcode installation and Go **1.26 or newer**; the daemon and root module use Go 1.26 as well.
- macOS or Linux; `amd64` or `arm64`.
- Runtime requirements depend on the feature in use:
  - `go` toolchain for installing `gopls`.
  - Node.js and npm for TypeScript, PHP, Python and the other npm-based servers.
  - Network access for GitHub Releases (Rust, Lua, clangd) and package downloads.
  - `fsnotify` is embedded in the binary; no system inotify daemon is required.

The daemon itself has no runtime dependency on Go or Node. Those toolchains are only needed by the installer or by the language servers you run.

## Quick start

### One-line install and upgrade

```bash
curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash
```

Install and start the system service in the same command:

```bash
curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash -s -- --service
```

On an interactive terminal the installer first asks for the script language (English or 简体中文), then for the install method: prebuilt binary, source build, or latest release. The prompts read from `/dev/tty`, so they also work when the script is piped into `bash`. For unattended use pass `--lang en|zh` or set `FOXEDITOR_LANG`, and choose a method with `--binary`/`--from-source`/`--release` or their environment variables; without a terminal and without a method option or environment setting, the installer uses `dist/foxeditor-agent-<platform>` when it runs from a checkout that has one, and otherwise the latest release.

For a release install, the installer detects macOS/Linux and amd64/arm64, downloads the latest GitHub Release for the current platform, verifies its SHA-256 checksum and installs to `~/.foxeditor/bin/foxeditor-agent`. Re-running the same command upgrades an existing installation: it compares the installed version with the release's `VERSION` asset, skips the download when already current, and restarts a running service after replacing the binary. Existing `agent.json`, installed language servers and other user data are preserved. A prebuilt binary can be installed with `--binary <path|url>`; source builds use `--from-source` (a local checkout, or an automatic clone when the script is piped).

No Go toolchain is required for a release or prebuilt-binary install. A fresh install prints the connection details; later runs keep the existing configuration, which can be displayed with `foxeditor-agent token`.

### Homebrew

Homebrew installation uses the prebuilt release archives through the custom tap `foxterm/homebrew-tap`. After the tap has been populated by a release, install the formula directly:

```bash
brew install foxterm/tap/foxeditor-agent
```

That form taps the repository automatically and trusts only this formula. Homebrew 6 and newer requires explicit trust for third-party taps. To use the short form `brew install foxeditor-agent`, tap and trust the formula first:

```bash
brew tap foxterm/tap
brew trust --formula foxterm/tap/foxeditor-agent
brew install foxeditor-agent
```

The `foxterm/homebrew-tap` repository syncs `Formula/foxeditor-agent.rb` from the latest release with its own GitHub Actions workflow; see [Homebrew tap](#homebrew-tap). A bare `brew install foxeditor-agent` with no tap or trust is only possible if the formula is accepted into `homebrew-core`, which this project does not currently provide.

The formula installs the binary into Homebrew's `bin` directory and does not create or start a service. Run `foxeditor-agent token` and then `foxeditor-agent start` (or `foxeditor-agent service install`) after installation.

### Build and run from source

```bash
git clone https://github.com/foxterm/foxeditor-agent.git
cd foxeditor-agent
make build
./bin/foxeditor-agent token
./bin/foxeditor-agent start
```

`token` creates `~/.foxeditor/agent.json` on first use and prints:

```text
Host: 127.0.0.1
Port: 58920
Token: fxe_<64 hex characters>
URI: foxeditor://connect?host=127.0.0.1&port=58920&token=fxe_<64 hex characters>
```

Paste the URI into FoxEditor or configure the host, port and token manually. Open the `foxeditor://` URI only in FoxEditor: it contains the access token.

`start` runs the agent in the foreground. The fixed local endpoint is `127.0.0.1:58920` (QUIC/TLS); the LAN listener uses a random QUIC port by default (`lan.port: 0`) and publishes the actual port through mDNS. The local `host` must remain a loopback address. Set a fixed `lan.port` in `agent.json` when a stable firewall/NAT port is needed.

```bash
# Discover LAN agents and print verified wss endpoints with TLS fingerprints
./bin/foxeditor-agent discover

# Inspect the environment
./bin/foxeditor-agent doctor

# Manage language servers
./bin/foxeditor-agent lsp list
./bin/foxeditor-agent lsp install typescript
./bin/foxeditor-agent lsp install go
```

To install a local build into `~/.foxeditor/bin` through the installer, run `./scripts/install.sh --from-source [--service]` (requires Go 1.26+). A prebuilt binary can be installed with `./scripts/install.sh --binary <path|url>`.

## Security model

- **Mutual token handshake.** After the QUIC/TLS 1.3 handshake, the client runs `AuthHello → AuthChallenge → AuthFinish` on the control stream. Both sides prove knowledge of the access token. The token itself never appears on the wire; only HMAC proofs derived from it are sent, bound to the QUIC connection's TLS exporter.
- **Random secret.** An auto-generated token is `fxe_` followed by the lowercase hex encoding of 32 cryptographically random bytes (256 bits).
- **File permissions.** Loading and saving tighten `agent.json` to `0600` and the config directory to `0700`.
- **Brute-force protection.** Five consecutive authentication failures from one source IP lock it out for 60 seconds. Failures are counted by QUIC peer address; forwarding headers are not trusted.
- **TLS 1.3 everywhere.** Local, LAN and remote connections all use QUIC/TLS 1.3; there is no plaintext loopback exception. The server certificate is a self-signed ECDSA certificate under `~/.foxeditor/tls/`. Clients may pin the SHA-256 fingerprint from mDNS TXT, but the token mutual proof is the trust anchor.
- **mDNS discovery is public.** mDNS publishes the instance, version, capabilities, certificate fingerprint and actual QUIC port, never the token. Any host on the LAN can see the service; connecting still requires the token handshake.
- **The token is powerful.** Possession allows arbitrary commands as the agent user through `terminal` and `task`. `fs` is confined to the requested `workspaceRoot`, but terminal and task processes are not sandboxed. Treat the token like an SSH private key.
- **Rotation.** `foxeditor-agent token --rotate` writes a new token. A running agent watches `agent.json`, switches to the new token and closes connections authenticated with the previous token.
- **Feature switches.** `enable_fs`, `enable_lsp`, `enable_terminal`, `enable_task`, `enable_installer` and `enable_forward` disable individual channels; requests receive `feature_disabled`. `system` is always available.
- **Connection keepalive.** QUIC sends keepalive packets every 15 seconds with a 60-second idle timeout; connection loss triggers cleanup.

The agent exposes two QUIC endpoints:

- Local: `127.0.0.1:58920`, a fixed loopback port, QUIC/TLS.
- LAN: `<LAN IP>:<QUIC port>`. `lan.enabled` defaults to `true`; `lan.port` defaults to `0` (random) and the actual port is published through mDNS.

mDNS behavior:

- Service type: `_foxeditor._udp.local.`.
- UDP 5353 is shared with the system mDNSResponder/Avahi through `SO_REUSEADDR`/`SO_REUSEPORT`; do not bind it exclusively.
- PTR, SRV, TXT and A records are advertised. The SRV port is the actual QUIC port; A records are the host's non-loopback IPv4 addresses.
- TXT keys: `id`, `proto=1`, `alpn=foxeditor`, `fp` (TLS SHA-256 fingerprint), `caps`, `v`. The token is never included.
- The advertiser probes/announces at startup, re-announces on the TTL schedule, sends TTL=0 goodbyes on shutdown and re-joins multicast groups when interfaces change.
- If the port is random and mDNS is disabled, remote clients cannot discover the service; use a fixed port or manual endpoints.

Discovery flow:

1. The agent binds its fixed local port and its random/fixed LAN QUIC listener, then publishes the actual port in the mDNS SRV record.
2. A client browses `_foxeditor._udp.local.`, resolves SRV/TXT/A from the responses and connects QUIC using the A-record IP and SRV port. It does not rely on system resolution of `.local`.
3. After the TLS handshake the client performs the mutual token challenge-response. The mDNS fingerprint is a pinning hint, not the trust root.
4. If discovery fails, use a manual `host:port` and token.

The mDNS port 5353 is fixed by the protocol and cannot be randomized; the QUIC service port is the randomized one. If the system mDNS daemon binds 5353 exclusively and sharing fails, the agent logs the failure and disables discovery; use a fixed QUIC port and manual endpoint. mDNS is link-local only; internet access needs a fixed port, VPN or relay.

CLI:

```bash
foxeditor-agent discover
foxeditor-agent discover --json --timeout 2s
foxeditor-agent discover --port 5353
```

`discover` does not need the token and never writes it to mDNS. Apple clients should prefer native Bonjour browsing (avoiding the iOS raw-multicast entitlement) and pass host/port to the Go SDK; the Go/CLI/desktop clients use the built-in mDNS browser.

TLS identity:

- On first start the agent writes `~/.foxeditor/tls/server.crt` and `server.key` (ECDSA P-256, self-signed, 10 years, private key `0600`); local and LAN QUIC share it.
- The certificate SAN includes the host name, `localhost`, `127.0.0.1` and `::1`. Clients may pin the fingerprint, but the token handshake is the authentication check.
- Delete both files to rotate the identity; clients must rediscover the fingerprint.
- The firewall must allow UDP 5353 (mDNS) and the actual QUIC UDP port. A random port changes on restart; configure a fixed `lan.port` when stable firewall rules are required.

`Client.DiscoverServers` (mDNS) and `Client.Connect` (QUIC + token) in `agent/` implement this flow. See the [Go Mobile client SDK guide](docs/client.md). The client-side remote-development workflow is documented in [Remote development](docs/swift-package.md#remote-development).

## CLI reference


```text
foxeditor-agent start [--host HOST] [--port PORT]
foxeditor-agent token [--rotate]
foxeditor-agent discover [--timeout DURATION] [--json] [--token TOKEN] [--port PORT]
foxeditor-agent lsp list
foxeditor-agent lsp install <language>
foxeditor-agent lsp uninstall <language>
foxeditor-agent doctor [--json]
foxeditor-agent service install|uninstall|status
foxeditor-agent version
foxeditor-agent help
```

| Command | Behavior |
| --- | --- |
| `start` | Runs the fixed local QUIC endpoint and the LAN QUIC listener in the foreground and handles `SIGINT`/`SIGTERM` gracefully. `--host` must be a loopback address; the LAN port and mDNS are configured by the `lan` and `mdns` sections of `agent.json`. Explicit `--host` / `--port` values are persisted to `agent.json`, so a later `token` prints matching details. |
| `token` | Prints the loopback `Host`, `Port`, `Token` and import `URI`. Creates the config file on first use. Use `discover` for LAN endpoints. |
| `discover` | Browses the LAN with mDNS/DNS-SD and prints the QUIC port, addresses, version and TLS fingerprint from TXT. `--json` prints the result array, `--timeout` defaults to 3s, and `--port` defaults to 5353. Discovery does not require the token. |
| `token --rotate` | Generates and persists a new token. A running agent reloads it automatically and closes old connections. |
| `lsp list` | Shows each registered language, server binary, managed install state, final availability, source (`config`, `managed`, `path`) and resolved path. |
| `lsp install <language>` | Installs or updates a server. Progress is printed to stderr and the final path to stdout. |
| `lsp uninstall <language>` | Removes only files managed under `~/.foxeditor/lsp`; global installations on `PATH` are untouched. |
| `doctor` | Collects OS, architecture, hostname, shell, login PATH, toolchain versions and the status of all language servers. `--json` prints the same report as JSON. |
| `service` | Installs, removes or reports the launchd/systemd service. |
| `version` | Prints agent version, commit and build date, injected with `-ldflags -X main.version=...` etc. |

Languages and accepted aliases:

```text
go, typescript, php, python, rust, cpp, lua, bash, yaml, json, html, css,
markdown, dockerfile, vue, svelte, graphql, prisma, vim, sql
golang → go; ts, js, javascript → typescript; py, python3 → python;
rs → rust; c, c++, cc, cxx → cpp; sh, shell, shellscript → bash;
yml → yaml; jsonc → json; htm, xhtml → html; scss, less → css;
md → markdown; docker, containerfile → dockerfile; gql → graphql;
vimscript → vim
```

## Configuration

Default location: `~/.foxeditor/agent.json`. Set `FOXEDITOR_HOME` to relocate the whole configuration directory (useful for tests and multiple instances).

```json
{
  "host": "127.0.0.1",
  "port": 58920,
  "lan": {
    "enabled": true,
    "host": "0.0.0.0",
    "port": 0
  },
  "mdns": {
    "enabled": true
  },
  "token": "fxe_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
  "enable_fs": true,
  "enable_lsp": true,
  "enable_terminal": true,
  "enable_task": true,
  "enable_installer": true,
  "enable_forward": true,
  "forward_allow_hosts": [],
  "session_resume_seconds": 300,
  "lsp": {
    "go": {
      "command": "/opt/homebrew/bin/gopls",
      "args": ["-rpc.trace"],
      "env": {"GOFLAGS": "-mod=mod"}
    },
    "python": {
      "command": "/usr/local/bin/pyright-langserver",
      "args": ["--stdio"]
    }
  }
}
```

Field semantics:

| Field | Description |
| --- | --- |
| `host`, `port` | Local listener address. `host` must be a loopback address (`127.0.0.1`, `::1` or `localhost`); missing defaults are `127.0.0.1` and `58920`. |
| `lan.enabled` | Enables the LAN QUIC listener and mDNS advertisement. Defaults to `true`. |
| `lan.host` | LAN QUIC bind address, default `0.0.0.0` (all interfaces). |
| `lan.port` | LAN QUIC port. Default `0` lets the kernel choose a random port, which is published in the mDNS SRV record; a non-zero value is a fixed port. A fixed port must differ from the local `port`. |
| `mdns.enabled` | Enables mDNS/DNS-SD advertisement. Defaults to `true`; the mDNS port is fixed at UDP 5353. |
| `token` | Access token. If missing, the agent generates one and writes it back. |
| `enable_fs`, `enable_lsp`, `enable_terminal`, `enable_task`, `enable_installer`, `enable_forward` | Per-channel switches, all `true` by default. Missing fields in an older/partial file default to `true`. |
| `forward_allow_hosts` | Additional hosts reachable through the `forward` channel. Loopback targets are always allowed; `"*"` allows any host. Empty by default. |
| `session_resume_seconds` | How long detached terminal, LSP, task and file-watch sessions are kept for reattachment. Default `300`; zero uses the default. |
| `lsp` | Optional per-language overrides keyed by canonical language ID or alias. |

LSP override semantics:

- `command` may be an absolute path, a `~/...` path, a relative path (resolved against the home directory) or a bare command name found on the login PATH. If it is unavailable, lookup falls back to the managed binary and then the login PATH rather than failing hard.
- Omit `args` to use the built-in default arguments (for example `--stdio` for TypeScript/PHP/Python). Supply `"args": []` to explicitly start with no arguments.
- `env` is merged into the inherited environment. If `env.PATH` is present it replaces the PATH for the server process; otherwise the login Shell PATH plus the managed `bin` directory is used.
- `lsp` is read at startup; restart the agent after editing it.

Startup and persistence:

- If the file does not exist, a default config with a new token is written.
- Invalid JSON is reported and left untouched.
- A missing token is generated and saved.
- The file's mode is re-applied to `0600` on every load.
- `agent.json` writes are atomic (temporary file, `fsync`, rename).
- A missing or partial `lan` object inherits any omitted LAN defaults; existing configs pick up `lan.enabled = true` on upgrade.

## Environment

| Variable | Used by | Purpose |
| --- | --- | --- |
| `FOXEDITOR_HOME` | agent, CLI | Overrides `~/.foxeditor` for config, the LAN TLS identity and LSP installs (service logs remain under the service account's home). |
| `SHELL` | Shell discovery | Preferred login shell. Falls back to the account database and then `/bin/sh`. |
| `GITHUB_TOKEN` | installer | Optional token for the GitHub Releases API when resolving tags. Download URLs themselves are public. |
| `FOXEDITOR_AGENT_PREFIX` | install script | Installation directory. |
| `FOXEDITOR_AGENT_BINARY` | install script | Prebuilt binary path or HTTP(S) URL. |
| `FOXEDITOR_AGENT_REPO` | install script | Source repository URL cloned when `--from-source` runs outside a checkout. |
| `FOXEDITOR_AGENT_SOURCE_REF` | install script | Optional branch or tag to clone for `--from-source`. |
| `FOXEDITOR_AGENT_RELEASE_URL` | install script | Base URL for release archives, for example `https://github.com/foxterm/foxeditor-agent/releases/latest/download`. |
| `FOXEDITOR_AGENT_VERSION` | install script | Version string embedded when building from source. |
| `FOXEDITOR_AGENT_SHA256` | install script | Optional expected SHA-256 for a downloaded binary or archive. |

Shell PATH discovery loads the user's interactive login Shell (`-ilc`), so nvm, Homebrew, asdf, mise and similar setups are visible even when the daemon is launched by launchd/systemd. Query results are cached per connection; failures fall back to the process PATH.

## QUIC protocol

### Connection and envelope

- Transport: QUIC (`quic-go`), ALPN `foxeditor`, TLS 1.3; 0-RTT is disabled.
- Local endpoint: `127.0.0.1:58920`; LAN endpoints come from mDNS or manual configuration.
- Each client connection is one QUIC connection. The client opens the streams:
  - a control stream for token authentication, connection-level messages and events;
  - one session stream per terminal, LSP, task or file watch;
  - one RPC stream per stateless request.
- Each stream frame is a 4-byte big-endian length followed by a msgp-encoded `protocol.Message`. Authentication and control messages use msgp as well.
- `Message` fields include `type`, `flags`, `payloadFormat`, `id`, `channel`, `action`, `sessionId`, `language`, `workspaceRoot`, the response status (`ok`, `errorCode`, `errorMessage`), `seq` and `payload`. The client generates a UUID request `id`; responses echo `id`, `channel` and `action`.
- The outer frame, authentication, control messages and all channel payloads use msgp. The `system`, `fs`, `lsp`, `installer`, `terminal`, `task` and `forward` channels use typed payloads generated from `internal/protocol`; the JSON snippets in the tables below describe field names and semantics, not wire encoding. LSP `message` payloads and events remain raw JSON-RPC as required by LSP. There is no generic JSON request API.
- Successful responses set `ok`; failures set `ok: false` with `errorCode` and `errorMessage` in the response message and a typed `ErrorResponse` payload carrying the same code and message.
- Session-scoped events carry a monotonically increasing `seq`. The agent keeps a bounded replay buffer per logical session and replays events after a reconnect.
- Server-initiated events have no `id` and are correlated by `channel`, `action` and `sessionId`.
- Start requests may be followed immediately by events; clients should buffer by `sessionId` and must not assume the start response arrives first.
- Requests on one session stream are handled in order; RPC streams run concurrently. For dependent filesystem operations, wait for the previous response.
- After the connection is established the server sends `system` / `ready` on the control stream with `authenticated: true`, feature switches and host information. Token validation already happened in the QUIC authentication handshake.
- Limits: one message 160 MiB, file read/write 64 MiB, LSP payload 128 MiB, LSP header block 64 KiB, terminal dimensions 1000 × 1000.
- Closing the QUIC connection detaches its logical sessions; PTYs, tasks, LSP processes and watchers stay alive for the resume window before they are terminated.

### Session recovery

- Logical sessions (terminal, LSP, task, file watch and installer progress) are owned by the agent service rather than a QUIC connection.
- If the transport drops, the client automatically reconnects and sends `system` / `resume` with the last event sequence for each known session. Buffered events are replayed in order and already-seen sequence numbers are ignored.
- Terminal input requests carry a per-session input sequence. Retries after a reconnect reuse the same sequence, and the agent writes the bytes to the PTY at most once.
- Detached sessions remain for `session_resume_seconds` (default 300). After that, their PTYs, LSP processes, tasks, watchers and replay buffers are terminated.
- Local port forwards are closed when the transport drops; re-open them after reconnect. Logical sessions do not survive an agent restart.
- An intentional server close, such as token rotation or server shutdown, closes the Session and invokes `OnClosed` instead of reconnecting.

### `system` channel


| Action | Payload | Result |
| --- | --- | --- |
| `auth`, `hello` | `{}` | Host metadata plus `authenticated: true`. |
| `info` | `{}` | Same host metadata. |
| `features` | `{}` | `{"ok": true, "features": {"system": true, "fs": true, ...}}`. |
| `ping` | `{}` | Typed `PingResult` with `ok` and UTC `time`. |
| `doctor` | `{}` | Typed `DoctorReport` with platform, shell, tools and language-server statuses. |
| `resume` | `{sessionId, lastSeq}` | Typed `SessionResumeResult` with `accepted`, sequence bounds, replayed count and missed count. |

Host metadata fields: `agentVersion`, `protocolVersion` (`"1.0"`), `hostname`, `os`, `arch`, `pid`, `startedAt`, `uptimeSeconds`, `features`. The token is never included.

`system` / `ready` is emitted once per connection. It uses the same fields as `auth`.

### `fs` channel

Paths are confined to the request's `workspaceRoot` (top-level, or `payload.workspaceRoot`). If no workspace root is supplied, the user's home directory is used. Relative paths are resolved against that root. `~` is expanded. Symlinks are resolved and checked again; any path whose real target is outside the workspace is rejected with `outside_workspace`. For delete/rename source paths, the final symlink itself is operated on and is not followed.

| Action | Payload | Result / notes |
| --- | --- | --- |
| `list` | `{"path": ".", "includeIgnored": false}` | Direct children only. `includeIgnored` reveals heavy directories; clients expand subdirectories on demand by calling `list` again with the child path. |
| `read` | `{"path": "src/main.go", "encoding": "utf8"}` | `encoding` is `utf8` (default) or `base64`. UTF-8 reads of non-UTF-8 bytes return `invalid_encoding`; use `base64`. |
| `write` | `{"path": "src/main.go", "content": "...", "encoding": "utf8"}` | Creates parent directories. Existing file permission bits are preserved; new files use `0644`. Atomic temporary-file + rename. |
| `mkdir` | `{"path": "a/b"}` | Equivalent to recursive mkdir. |
| `rename` | `{"from": "a.txt", "to": "b.txt", "overwrite": false}` | `overwrite` defaults to `false`. Directories are never overwritten. |
| `delete` | `{"path": "dir", "recursive": true}` | Files and symlinks need no flag; directories require `recursive: true`. Deleting a symlink removes only the link. The workspace root cannot be deleted. |
| `watch` | `{"path": ".", "id": "optional-watch-id"}` | Recursively watches directories. Returns `ok`, `watchId`, `workspaceRoot` and `path`. Watch IDs come from `payload.id`, `payload.watchId`, envelope `sessionId`, payload `sessionId`, or are generated. |
| `unwatch` | `{"id": "watch-id"}` (or every other ID source above) | Stops the watcher. |

`list` result:

```json
{
  "ok": true,
  "workspaceRoot": "/abs/workspace",
  "path": "/abs/workspace",
  "entries": [
    {
      "name": "src",
      "path": "/abs/workspace/src",
      "relativePath": "src",
      "isDir": true,
      "isSymlink": false,
      "size": 96,
      "modTime": "2026-01-02T03:04:05Z",
      "mode": "drwxr-xr-x"
    }
  ]
}
```

`read` includes `path`, `workspaceRoot`, `encoding`, `content` (raw bytes in the typed payload), `size`, `modTime`, `mode`. The `encoding` field reports how the file was interpreted; callers do not need to Base64-decode the content themselves.
`write` includes `path`, `workspaceRoot`, `encoding`, `size`, `modTime`.

Ignored directories (unless `includeIgnored` is true): `.git`, `node_modules`, `vendor`, `dist`, `build`, `target`, `.next`, `.nuxt`, `.venv`, `venv`, `__pycache__`, `.idea`, `.cache`, `.turbo`, `coverage`, `.gradle`, `.mypy_cache`, `.pytest_cache`, `Pods`, `.dart_tool`. Directory watching does not descend into these either. If the watch path itself has an ignored name, that explicit root is still watched; only ignored descendants are skipped.

Change events are debounced for 150 ms. An event batch looks like:

```json
{
  "channel": "fs",
  "action": "changed",
  "sessionId": "watch-id",
  "workspaceRoot": "/abs/workspace",
  "payload": {
    "ok": true,
    "watchId": "watch-id",
    "workspaceRoot": "/abs/workspace",
    "path": "/abs/workspace",
    "changes": [
      {"path": "/abs/workspace/a.txt", "relativePath": "a.txt", "op": "create"}
    ],
    "time": "2026-01-02T03:04:05Z"
  }
}
```

`op` contains one or more of `create`, `write`, `remove`, `rename`, `chmod` joined by `|`; multiple operations on the same path within one window are coalesced. Watcher failures use channel `fs`, action `error`, code `watch_error`.

### `lsp` channel

Each LSP session is an independent stdio process. Multiple workspaces and languages can run concurrently on one connection; a session is not shared between clients. The client remains responsible for the LSP `initialize` / `initialized` handshake and all LSP 3.17 semantics.

| Action | Envelope / payload | Result |
| --- | --- | --- |
| `start`, `open`, `spawn` | Top-level `language` (required), `workspaceRoot` (default home), optional/generated `sessionId`. Payload may provide fallback `language` / `workspaceRoot` / `sessionId`. | `{"ok": true, "sessionId", "language", "workspaceRoot", "command", "args", "source", "pid"}`. |
| `message`, `send`, `request`, `notify` | Envelope `sessionId`; `payload` is the **entire LSP JSON message** (no `Content-Length` header, no wrapper object). | `{"ok": true, "bytes": N}` after the frame is written to stdin. |
| `stop`, `close` | Envelope `sessionId`. | Sends `SIGTERM` to the process group, closes stdin, waits up to 2 seconds, then `SIGKILL`. Returns `{"ok": true, "sessionId", "stopped": true}`. |
| `list` | — | `{"ok": true, "sessions": [...]}` with `sessionId`, `language`, `workspaceRoot`, `command`, `pid`, `source`, `startedAt`. |

Language server lookup priority:

1. User configuration in `agent.json` (`lsp.<language>`).
2. `~/.foxeditor/lsp/bin/<binary>`.
3. The login Shell's full `PATH`.

At most 16 LSP processes may run concurrently on one QUIC connection.

Default arguments:

| Language | Binary | Default args |
| --- | --- | --- |
| `go` | `gopls` | none |
| `typescript` | `typescript-language-server` | `--stdio` |
| `php` | `intelephense` | `--stdio` |
| `python` | `pyright-langserver` | `--stdio` |
| `rust` | `rust-analyzer` | none |
| `cpp` | `clangd` | none |
| `lua` | `lua-language-server` | none |
| `bash` | `bash-language-server` | `start` |
| `yaml` | `yaml-language-server` | `--stdio` |
| `json` | `vscode-json-language-server` | `--stdio` |
| `html` | `vscode-html-language-server` | `--stdio` |
| `css` | `vscode-css-language-server` | `--stdio` |
| `markdown` | `vscode-markdown-language-server` | `--stdio` |
| `dockerfile` | `docker-langserver` | `--stdio` |
| `vue` | `vue-language-server` | `--stdio` |
| `svelte` | `svelteserver` | `--stdio` |
| `graphql` | `graphql-lsp` | `server -m stream` |
| `prisma` | `prisma-language-server` | `--stdio` |
| `vim` | `vim-language-server` | `--stdio` |
| `sql` | `sql-language-server` | `up --method stdio` |

Events:

- `lsp` / `message`: `payload` is the exact JSON body read from the server's stdout, byte-for-byte. Header details are not re-emitted. `language` and `workspaceRoot` are included.
- `lsp` / `stderr`: typed payload with `ok` and `text`. Use for logs; stderr is not part of JSON-RPC framing.
- `lsp` / `exit`: typed payload with `ok`, `exitCode` and `signal`. A signaled process reports `128 + signal` (for example 143 for `SIGTERM`) and sets `signal`.
- `lsp` / `error`: typed `ErrorResponse` payload with the same `ok`/`code`/`message` fields as other failures. A malformed stdout frame terminates the process group because the stream is no longer synchronized.

Framing guarantees:

- Outgoing frames are exactly `Content-Length: <bytes>\r\n\r\n` plus the payload.
- Incoming header blocks are capped at 64 KiB, payloads at 128 MiB. Only `Content-Length` is interpreted; other headers are ignored. Truncated or invalid lengths terminate that session with an `error` event.
- Writes to stdin for one session are serialized. Requests affecting a session are also processed in arrival order when `sessionId` is supplied in the envelope, so `start` → `message` → `stop` can be sent without waiting for intermediate responses in normal use; waiting for the `start` response before sending `initialize` is still recommended.

Field example (not wire encoding; control requests are typed msgp and the message payload stays raw JSON-RPC):

```text
id=4fe3... channel=lsp action=start sessionId=go-1 language=go workspaceRoot=/Users/me/project payload={}
id=1a77... channel=lsp action=message sessionId=go-1 payload={"jsonrpc":"2.0","id":1,"method":"initialize","params":{"processId":null,"rootUri":"file:///Users/me/project","capabilities":{}}}
```

### `installer` channel

| Action | Envelope / payload | Result |
| --- | --- | --- |
| `install` | Top-level `language` (required). Optional `sessionId` is echoed on progress events. | Blocks until the install finishes. Progress is streamed; the final response is `{"ok": true, "language", "binary", "path", "binaries"}`. |
| `uninstall` | Top-level `language` (required). | `{"ok": true, "language", "removed": true, "removedPaths": [...]}`. Only managed files are removed. |
| `list`, `status` | — | `{"ok": true, "languages": [...]}`. Each entry includes `language`, `name`, `description`, `binary`, `method`, `installed` (managed install present), `available` (resolved through the normal lookup order), `source`, `path`, `defaultArgs`, `requirements`, `repo`. |

Progress events use channel `installer`, action `progress`, with typed fields `ok`, `language`, `percent`, `status`, `done` and `error` (for example `language: "typescript"`, `percent: 50`, `status: "npm: added 3 packages"`).

`done` is true on the final success or failure event. A failed event also has `"error": "..."`; the request itself still finishes with an `ok: false` error payload. Percentages are monotonic; log-style statuses can repeat the same percentage. Downloads report real byte progress when `Content-Length` is available. Installations of the same language are serialized across the daemon; unrelated languages can run concurrently.

Installation details:

- **Go (`gopls`)**: runs `go install golang.org/x/tools/gopls@latest` with `GOBIN=~/.foxeditor/lsp/bin`.
- **TypeScript**: `npm install --prefix <staging> --no-audit --no-fund --save-exact typescript-language-server typescript`, isolated under `lsp/npm/typescript`, then atomically moved into place. The wrapper is `lsp/bin/typescript-language-server`.
- **PHP**: isolated npm install of `intelephense`.
- **Python**: isolated npm install of `pyright`; wrappers expose both `pyright` and the actual language server command `pyright-langserver`.
- **Other npm servers**: Bash, YAML, JSON, HTML, CSS, Markdown, Dockerfile, Vue, Svelte, GraphQL, Prisma, Vimscript and SQL use the same isolated npm pipeline under `lsp/npm/<language>`. JSON, HTML, CSS and Markdown share the `vscode-langservers-extracted` package.
- **SQL**: also installs `vscode-languageserver-protocol@3.17.5`, the last release whose package exports still allow `sql-language-server` to load.
- **Rust**: downloads the official `rust-analyzer-<triple>.gz` (or `.zip`) from the latest GitHub release for `darwin/arm64`, `darwin/amd64`, `linux/amd64` or `linux/arm64`; `.gz` is unpacked directly into `lsp/bin`.
- **Lua**: resolves the latest LuaLS release, downloads the platform archive (`darwin-arm64`, `darwin-x64`, `linux-x64`, `linux-arm64`), extracts the complete distribution into `lsp/servers/lua`, and writes a wrapper to the real binary. Adjacent runtime files are preserved.
- **C/C++**: on `amd64`, downloads the official clangd archive into `lsp/servers/cpp` (keeping its resource directory) and writes `lsp/bin/clangd`. On `arm64`, official clangd archives are not published: macOS uses `xcrun --find clangd` (Xcode Command Line Tools) and then falls back to `brew install llvm`; Linux uses an existing `clangd` and then tries `apt-get`, `dnf`, `yum` or `pacman` (with `sudo -n` when not root). Errors explain the required tool or package.

Managed layout:

```text
~/.foxeditor/lsp/
├── bin/       # generated wrappers and directly installed binaries
├── npm/       # isolated npm prefixes per language
├── servers/   # extracted release distributions (LuaLS, clangd, rust zip)
└── tmp/       # download and staging workspace
```

Release downloads are limited to 1 GiB per asset; extraction limits are 2 GiB and 100,000 entries. Archive paths are protected against zip-slip/tar-slip and symlink/hardlink traversal. npm installs are staged first so a failed update does not destroy the previous prefix.

### `terminal` channel

This channel uses typed msgp payloads. The tables below describe field structure in JSON form for readability; they do not represent the wire encoding.

| Action | Payload | Result |
| --- | --- | --- |
| `create`, `open`, `start` | `{"shell": "/bin/zsh", "args": [...], "cwd": "...", "env": {...}, "cols": 80, "rows": 24}`. All optional. | Creates a PTY and starts the Shell. Response: `{"ok": true, "sessionId", "shell", "cwd", "cols", "rows", "pid"}`. |
| `input` | `data` (raw bytes) or `text` (raw Unicode text). | `{"ok": true, "bytes": N}`. |
| `resize` | `{"sessionId": "term-1", "cols": 120, "rows": 40}`. | Calls `TIOCSWINSZ` via `pty.Setsize`. Response: `{"ok": true, "cols", "rows"}`. |
| `close` | `{"sessionId": "term-1"}`. | Sends `SIGHUP` to the process group, closes the PTY and escalates to `SIGKILL` after 2 seconds if needed. |
| `list` | — | `{"ok": true, "sessions": [...]}`. |

Details:

- If `shell` is omitted, the user's login Shell is used. If `args` is omitted, the Shell is started with `-l`; supply `"args": []` to start it without arguments.
- If `cwd` is omitted and a `workspaceRoot` was supplied, that workspace is the working directory. Otherwise the home directory is used. Absolute `cwd` values are allowed.
- Default size: 80 × 24. Allowed range: 1–1000 for each dimension on resize; zero on create selects the default.
- The environment inherits the login Shell PATH, sets `TERM=xterm-256color` and `COLORTERM=truecolor`, and merges `env` overrides.
- `sessionId` is taken from the envelope, then payload fallback, then generated. Supply it explicitly if you want to send `input`/`resize`/`close` without waiting for the creation response.
- Output is raw bytes carried directly in the typed msgp `data` field; there is no Base64 step. Events use channel `terminal`:
  - `output`: typed msgp with `ok`, `data` (raw bytes) and `encoding: "binary"`;
  - `exit`: typed msgp with `ok`, `exitCode` and `signal`.
- Terminal actions for a session are processed in arrival order when `sessionId` is supplied in the envelope.
- Closing the QUIC connection detaches the PTY sessions; they remain for the resume window so a reconnecting client can reattach. Explicit close, resume timeout expiry or agent shutdown closes the PTY and reaps its process group.

### `task` channel

This channel uses typed msgp payloads. The tables below describe field structure in JSON form for readability; they do not represent the wire encoding.

| Action | Payload | Result |
| --- | --- | --- |
| `run`, `start` | `{"command": "go test ./...", "cwd": "...", "env": {...}, "shell": "/bin/zsh"}`. If `args` is omitted, `command` is executed by the login Shell with `-lc`. If `args` is present (even `[]`), `command` is executed directly with those arguments. | Immediate acknowledgement: `{"ok": true, "sessionId", "pid", "command", "mode", "cwd"}`. |
| `exec` | `{"command": "go", "args": ["test", "./..."], "cwd": "..."}`. | Always direct exec; `args` is optional. |
| `cancel` | `{"sessionId": "task-1"}`. | Sends `SIGTERM` to the whole process group, then `SIGKILL` after 2 seconds if still alive. Returns immediately; the `exit` event follows. |
| `list` | — | `{"ok": true, "tasks": [...]}` with `sessionId`, `command`, `mode`, `cwd`, `pid`, `startedAt`. |

Details:

- The task is started in its own process group. `cancel`, resume-timeout expiry and agent shutdown signal the entire group, so build tools and Shell children are included. A transport disconnect alone does not cancel the task.
- `stdin` is `/dev/null`; use `terminal` for interactive programs.
- `cwd` defaults to `workspaceRoot` when supplied, otherwise the home directory. Absolute `cwd` outside the workspace is allowed because task/terminal commands are inherently unsandboxed.
- Direct-mode executables without a slash are resolved through the login Shell PATH. `env` overrides are merged after PATH setup.
- Output events use channel `task`, action `output`, with a typed msgp payload containing `stream` (`stdout` or `stderr`), `data` (raw bytes) and `encoding: "binary"`.
- The final event is `task` / `exit` with `{"ok": true, "exitCode": N, "signal": "..."}`. A process terminated by a signal reports `128 + signal`; `signal` is set in that case. Output for both streams is drained before `exit` is emitted (bounded wait, then pipes are closed).
- `run` / `exec` acknowledge the spawn immediately; clients must watch events to learn the final exit code.
- Per-session task actions are processed in order, so `run` followed by `cancel` preserves the intended ordering.

### `forward` channel

Port forwarding lets a client connect its local TCP listener to a target reachable by the agent. Targets must pass the allowlist: loopback targets are allowed by default; `forward_allow_hosts` adds hosts and `"*"` allows any host.

| Action | Payload | Result |
| --- | --- | --- |
| `open` | `{"host": "127.0.0.1", "port": 8080}` | `{"ok": true, "tunnelId": "..."}` |
| `close` | `{"tunnelId": "..."}` | Removes the tunnel. |
| `list` | `{}` | Lists tunnels on this connection. |

For each local TCP connection the client opens a new QUIC bidirectional stream whose first message is `forward/connect` with `sessionId` set to the tunnel id. After the server acknowledges it, the stream switches to `data` and `tunnelEnd` binary frames bridged to the target TCP connection. QUIC stream flow control applies.

Go/Go Mobile SDK:

```go
forward, err := session.ForwardTCP("127.0.0.1", 8080, "127.0.0.1", 0)
if err != nil { return err }
defer forward.Close()
fmt.Println(forward.LocalAddress())
```

`ForwardTCP` returns a `Forward` with `LocalAddress()`, `LocalPort()` and `Close()`. The local listener defaults to loopback; when binding another address, evaluate the network exposure.

## Go Mobile client SDK

The public `agent/` package is a Go client for the daemon, designed for binding with Go Mobile. `make client` builds it into `dist/FoxEditorAgent.xcframework` with iOS device, iOS simulator and macOS slices. The SDK implements mDNS discovery, QUIC/TLS with mutual token authentication, optional certificate pinning, request/response correlation and ordered event dispatch, and exposes typed methods for all seven channels, including port forwarding.

Building the client requires macOS with a full Xcode installation and Go 1.26 or newer for the `mobilebuild/` module; the daemon and root module build with Go 1.26. Install the matching Go Mobile tools once and build:

```bash
make client-tools   # install gomobile/gobind matching mobilebuild/go.mod
make client         # dist/FoxEditorAgent.xcframework
```

The built XCFramework is committed under `dist/FoxEditorAgent.xcframework` so that SwiftPM consumers can use the package without running this macOS-only build.

The build script adds `GOBIN` to `PATH`, selects a full Xcode developer directory even when `xcode-select` points at CommandLineTools, verifies the Go Mobile tool versions, and only replaces the output after a successful build. The default minimum deployment targets are iOS 14.0 and macOS 14.0. Symbol tables and debug information are stripped, build paths are trimmed, and deprecated embedded Bitcode is removed, roughly halving the XCFramework size. Useful overrides include `FOXEDITOR_CLIENT_TARGETS`, `FOXEDITOR_CLIENT_OUTPUT`, `FOXEDITOR_CLIENT_PREFIX`, `FOXEDITOR_CLIENT_IOS_VERSION`, `FOXEDITOR_CLIENT_MACOS_VERSION` and `FOXEDITOR_CLIENT_VERBOSE=1`.

Add the XCFramework to the Xcode target under **Frameworks, Libraries, and Embedded Content** with **Do Not Embed** (it is a static library), then import it:

```swift
import FoxEditorAgent
```

The same framework is also available as a Swift Package below; use one integration method, not both.

### Swift Package Manager

For step-by-step Xcode instructions, local and Git dependencies, supported destinations, version pinning, updates and troubleshooting, see the [Swift Package guide](docs/swift-package.md).

The repository root also contains a `Package.swift` that exposes the `FoxEditorAgent` product as a Swift Package binary target. Add the package to the consuming `Package.swift`:

```swift
dependencies: [
    .package(path: "../github/foxeditor-agent"),
],
targets: [
    .target(
        name: "YourTarget",
        dependencies: [
            .product(name: "FoxEditorAgent", package: "foxeditor-agent"),
        ]
    ),
]
```

The package identity is `foxeditor-agent` and the product is `FoxEditorAgent`. The manifest declares iOS 14.0 and macOS 14.0 and requires the Swift 6.0 tools (Xcode 16 or newer). The XCFramework is checked in under `dist/`, so the package resolves directly from a fresh checkout and can be consumed as a local package or as a Git dependency on this repository. The prebuilt framework covers iOS device, iOS Simulator and macOS; Mac Catalyst, tvOS, watchOS and visionOS are not included. Consumers do not need Go or gomobile. Rebuild it with `make client` and commit the result after changing the Go client.

Remote development — agent LAN setup, discovery/TLS, opening a remote folder, directory and file read/write, change watching, LSP, terminal and tasks — is covered in the [Remote development section](docs/swift-package.md#remote-development).

The default Swift class prefix is `FoxEditorAgent`; the event handler protocol is `FoxEditorAgentEventHandlerProtocol`. The generated initializer `FoxEditorAgentClient(token)` and the top-level `FoxEditorAgentNewClient(token)` are optional. A minimal loopback connection:

```swift
import Foundation
import FoxEditorAgent

final class AgentEvents: NSObject, FoxEditorAgentEventHandlerProtocol {
    func onEvent(_ event: FoxEditorAgentEvent?) {
        // Callbacks run serially on a background dispatcher.
    }

    func onClosed(_ reason: String?) {
        // Unexpected connection loss.
    }
}

func openLocalSession(token: String) throws -> FoxEditorAgentSession? {
    guard let client = FoxEditorAgentNewClient(token) else { return nil }
    let session = try client.connectLocal(58920, handler: AgentEvents())
    print(session.host()?.agentVersion ?? "unknown")
    return session
}
```

- Connect to another machine with `try client.discoverServers(0, timeoutMilliseconds: 3000)` and `try client.connect(server, handler: events)`. Discovery uses mDNS and does not carry the token; `connect` uses QUIC/TLS and performs the mutual token handshake. A fingerprint in TXT pins the certificate; without one, the token handshake still authenticates the peer.
- Network calls block the calling thread, so call them off the main thread. Event callbacks run on a background goroutine and are serialized; dispatch UI work to the main queue. Callbacks may call `Session` methods, including `close()`.
- `OnClosed` is only for unexpected disconnects; an explicit `session.close()` does not call it. A session is single-use; a `Client` can create multiple sessions.
- Typed methods bridge protocol failures to `NSError` whose message is `"<code>: <message>"`. The stable code is the prefix before the first `": "`; parse it when the app needs the exact code without depending on the full message.
- Add `NSLocalNetworkUsageDescription` for iOS and LAN use on macOS, and enable the `com.apple.security.network.client` entitlement for a sandboxed macOS app.

The full Swift API, discovery/TLS flow, error handling, callback rules and platform notes are in the [Go Mobile client SDK guide](docs/client.md). Package setup is covered in the [Swift Package guide](docs/swift-package.md).

## Error code reference

Every protocol failure returns an error object with a stable, machine-readable `error.code` and a human-readable **English** `error.message`. An operation may add a more specific English detail while keeping the same code. The single source of truth is `internal/protocol/errors.go`; its default mapping is mirrored below.

```json
{"ok": false, "error": {"code": "invalid_request", "message": "The request is invalid."}}
```

| Code | Category | Default English message |
| --- | --- | --- |
| `already_exists` | filesystem | The target already exists. |
| `canceled` | protocol | The request was canceled. |
| `closed` | session | The relevant manager or pool is closed. |
| `command_not_found` | task | The command was not found or is not executable. |
| `download_failed` | installer | The download failed. |
| `feature_disabled` | protocol | This feature is disabled in the agent configuration. |
| `file_too_large` | filesystem | The file exceeds the configured size limit. |
| `install_failed` | installer | The language server installation failed. |
| `internal` | protocol | The agent encountered an internal error. |
| `invalid_encoding` | filesystem | The requested encoding is invalid or the content cannot be decoded. |
| `invalid_language` | lsp | The requested language is not supported. |
| `invalid_path` | filesystem | The supplied path is invalid. |
| `invalid_request` | protocol | The request is invalid. |
| `io_error` | filesystem | A filesystem operation failed. |
| `is_directory` | filesystem | The path is a directory. |
| `lsp_error` | lsp | The language server reported an error. |
| `missing_toolchain` | installer | A required build or package tool is not installed. |
| `not_directory` | filesystem | The path is not a directory. |
| `not_found` | filesystem | The requested resource was not found. |
| `not_installed` | installer | The language server is not installed in the managed directory. |
| `outside_workspace` | filesystem | The resolved path is outside the workspace root. |
| `permission_denied` | filesystem | Permission to access the path was denied. |
| `pool_limit_reached` | lsp | The maximum number of LSP processes for this connection has been reached. |
| `rate_limited` | auth | Too many failed authentication attempts. Try again later. |
| `resize_failed` | terminal | The terminal could not be resized. |
| `server_not_found` | lsp | The language server executable was not found. |
| `session_exists` | session | A session with this id already exists. |
| `session_not_found` | session | No session exists with this id. |
| `start_failed` | session | The process could not be started. |
| `unauthorized` | auth | Missing or invalid Bearer token. |
| `unsafe_archive` | installer | The archive contains an unsafe path or link. |
| `unsupported_action` | protocol | The requested action is not supported by this channel. |
| `unsupported_channel` | protocol | The requested channel is not supported. |
| `unsupported_target` | installer | The current OS/architecture is not supported by this operation. |
| `watch_error` | filesystem | The filesystem watcher reported an error. |
| `watch_exists` | filesystem | A filesystem watch with this id already exists. |
| `watch_not_found` | filesystem | No filesystem watch exists with this id. |
| `write_failed` | session | Data could not be written to the process. |

Error codes are also used by HTTP upgrade failures (`unauthorized`, `rate_limited`) and by channel error events (`watch_error`, `lsp_error`). In Go, `protocol.ErrorCodeSpecs()` returns this table and `protocol.DefaultErrorMessage(code)` resolves a code. Unknown codes fall back to `An unknown error occurred.`

## Language server registry

| Language | Server | Install method | Notes |
| --- | --- | --- | --- |
| `go` | `gopls` | `go install` | Requires Go. `GOBIN` points at `~/.foxeditor/lsp/bin`. |
| `typescript` | `typescript-language-server` | npm, isolated prefix | Installs the `typescript` dependency in the same prefix. Default arg `--stdio`. |
| `php` | `intelephense` | npm, isolated prefix | Default arg `--stdio`. |
| `python` | `pyright-langserver` (Pyright) | npm, isolated prefix | npm package is `pyright`; both `pyright` and `pyright-langserver` wrappers are exposed. Default arg `--stdio`. |
| `rust` | `rust-analyzer` | GitHub Releases | Official per-OS/arch archives. |
| `cpp` | `clangd` | GitHub Releases (amd64); Xcode CLT/Homebrew/system packages (arm64) | Official clangd releases currently provide x86_64 archives only. |
| `lua` | `lua-language-server` | GitHub Releases | Full LuaLS distribution is preserved. |
| `bash` | `bash-language-server` | npm, isolated prefix | Default arg `start`. |
| `yaml` | `yaml-language-server` | npm, isolated prefix | Default arg `--stdio`. |
| `json` | `vscode-json-language-server` | npm, isolated prefix | Package `vscode-langservers-extracted`. Default arg `--stdio`. |
| `html` | `vscode-html-language-server` | npm, isolated prefix | Package `vscode-langservers-extracted`. Default arg `--stdio`. |
| `css` | `vscode-css-language-server` | npm, isolated prefix | Package `vscode-langservers-extracted`. Default arg `--stdio`. |
| `markdown` | `vscode-markdown-language-server` | npm, isolated prefix | Package `vscode-langservers-extracted`. Default arg `--stdio`. |
| `dockerfile` | `docker-langserver` | npm, isolated prefix | Default arg `--stdio`. |
| `vue` | `vue-language-server` | npm, isolated prefix | Default arg `--stdio`. |
| `svelte` | `svelteserver` | npm, isolated prefix | Default arg `--stdio`. |
| `graphql` | `graphql-lsp` | npm, isolated prefix | Default args `server -m stream` (stdio transport). |
| `prisma` | `prisma-language-server` | npm, isolated prefix | Default arg `--stdio`. |
| `vim` | `vim-language-server` | npm, isolated prefix | Default arg `--stdio`. |
| `sql` | `sql-language-server` | npm, isolated prefix | Default args `up --method stdio`; pins `vscode-languageserver-protocol@3.17.5`. |

The installer is self-contained: release lookup, download, safe extraction, wrapper creation and managed-state listing. Release integrity relies on HTTPS to the configured GitHub repositories; the install script adds optional SHA-256 verification for archives. `doctor` reports each server's final source and path.

## System service

### macOS

```bash
foxeditor-agent service install
foxeditor-agent service status
foxeditor-agent service uninstall
```

- Install path: `~/Library/LaunchAgents/app.foxterm.foxeditor.agent.plist`.
- Label: `app.foxterm.foxeditor.agent`.
- ProgramArguments: `<absolute agent path> start`.
- `RunAtLoad` and `KeepAlive` are enabled; `ProcessType` is `Background`.
- Logs: `~/.foxeditor/logs/agent.out.log` and `~/.foxeditor/logs/agent.err.log`.
- Run the command as the desktop user. The CLI refuses root/sudo because a root-owned LaunchAgent and config directory would break the user-scoped service.
- Install writes the plist, runs `launchctl bootout` (ignoring “not loaded”), then `launchctl bootstrap gui/<uid> <plist>` with one retry.
- Uninstall boots out the job and removes the plist; logs are retained.
- Installing or uninstalling also unloads the pre-release `app.foxterm.agent` label and removes its plist, so an upgraded machine cannot run two agents.
- Status checks the plist and `launchctl print gui/<uid>/app.foxterm.foxeditor.agent`.

### Linux

```bash
foxeditor-agent service install
foxeditor-agent service status
foxeditor-agent service uninstall
```

- Unit path: `/etc/systemd/system/foxeditor-agent.service`.
- Documentation: `https://github.com/foxterm/foxeditor-agent`.
- `service install` and `service uninstall` automatically re-execute themselves through `sudo` using the binary's absolute path. If you invoke `sudo` manually, pass the absolute path (`sudo "$(command -v foxeditor-agent)" service install`), because `sudo` resets `PATH` and may not see a user-local install under `~/.foxeditor/bin`.
- The elevated service runs as `SUDO_USER` with that user's home and primary group. If invoked directly as root, it runs as root — avoid that unless you intend it. The one-line installer's `--service` mode already uses the absolute path.
- `Environment="HOME=<target home>"` ensures `~/.foxeditor/agent.json` is the correct user's configuration.
- ExecStart: `<absolute agent path> start`; `Restart=on-failure`; `RestartSec=3`; `LimitNOFILE=65536`.
- Install writes the unit, runs `systemctl daemon-reload`, then `systemctl enable --now foxeditor-agent.service`; a failure rolls back the unit file.
- Uninstall runs `systemctl disable --now`, removes the unit, reloads systemd and resets failed state. It is idempotent.
- Status checks the unit file and `systemctl is-active`.

The systemd unit is generated with escaping for spaces, quotes, `%` specifiers and `$` expansion in paths. Both service types depend on the agent binary remaining at the absolute path recorded at install time. Move/copy the binary to a stable location before installing the service.

## Stopping and uninstalling

There is no `service stop` subcommand. Use the platform service manager for a temporary stop, or run `service uninstall` to stop the agent and remove its auto-start registration. Remove the service before uninstalling the binary; otherwise launchd/systemd keeps trying to start an executable that no longer exists.

### Stop temporarily

```bash
# macOS, as the desktop user
launchctl bootout gui/$(id -u)/app.foxterm.foxeditor.agent

# Linux
sudo systemctl stop foxeditor-agent
```

The macOS plist stays in `~/Library/LaunchAgents`, so the agent starts again at the next login. An enabled systemd unit starts again at the next boot. Stop a foreground `foxeditor-agent start` with Ctrl-C.

### Remove the service

```bash
foxeditor-agent service uninstall
foxeditor-agent service status
```

macOS does not need `sudo`; Linux automatically re-executes the command through `sudo`. `service status` should then report `Installed: false` and `Running: false`. This stops the agent, removes `~/Library/LaunchAgents/app.foxterm.foxeditor.agent.plist` or `/etc/systemd/system/foxeditor-agent.service`, and keeps configuration, language servers and logs.

### Remove the binary

Homebrew:

```bash
brew uninstall foxterm/tap/foxeditor-agent
```

One-line installer:

```bash
rm -f "${FOXEDITOR_AGENT_PREFIX:-$HOME/.foxeditor/bin}/foxeditor-agent"
```

The install script does not edit shell startup files. If you added the printed `PATH` export manually, remove that line. If you installed to a custom `--prefix`, delete the binary from that directory.

### Remove user data

```bash
rm -rf "${FOXEDITOR_HOME:-$HOME/.foxeditor}"
```

This removes `agent.json` (including the access token), `tls/` (LAN TLS identity), managed language servers under `lsp/`, logs when present, and, for script installs using the default prefix, `bin/`. Homebrew does not manage these files. Without this step, a later installation keeps the existing token and language servers. Linux journal history is not removed by this command.

On macOS, FoxEditor may still keep the saved **FoxEditor Remote Agent** token in the login Keychain; removing the agent does not remove that item. Delete it in Keychain Access if you want to clear it. `brew untap foxterm/tap` removes the Homebrew tap when it is no longer needed.

### Full sequence

Homebrew on macOS:

```bash
foxeditor-agent service uninstall
foxeditor-agent service status
brew uninstall foxterm/tap/foxeditor-agent
rm -rf "${FOXEDITOR_HOME:-$HOME/.foxeditor}"   # optional: also remove token, LSPs and logs
```

Homebrew on Linux:

```bash
foxeditor-agent service uninstall   # requests sudo automatically
brew uninstall foxterm/tap/foxeditor-agent
rm -rf "${FOXEDITOR_HOME:-$HOME/.foxeditor}"   # optional
```

## Install script

Canonical one-line install/upgrade:

```bash
curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash

# Also install and start the system service
curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash -s -- --service
```

Non-interactive installs and upgrades:

```bash
curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash -s -- --lang zh
curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash -s -- --lang en --service
FOXEDITOR_LANG=zh ./scripts/install.sh
```

From a checkout:

```bash
scripts/install.sh --help
# Uses dist/foxeditor-agent-<platform> when present; --release forces the latest release
scripts/install.sh
scripts/install.sh --from-source --service
scripts/install.sh --binary ./dist/foxeditor-agent-darwin-arm64
```

Prebuilt binary from a URL, or a source build through the piped script:

```bash
curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash -s -- --binary https://example.com/foxeditor-agent
curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash -s -- --from-source
```

### Language selection

- When a controlling terminal is available, the script prompts first: `1) English`, `2) 简体中文`. Pressing Enter defaults to English. The prompt is written to and read from `/dev/tty`, so `curl … | bash` stays interactive.
- `--lang en|zh` selects the language and skips the prompt.
- `FOXEDITOR_LANG=en|zh` selects the language and skips the prompt when `--lang` is absent.
- Without a terminal and without either setting, the script inspects `LC_ALL`, `LC_MESSAGES` and `LANG`; a `zh*` locale selects Chinese, everything else selects English.
- An unsupported value for `--lang` or `FOXEDITOR_LANG` is rejected with an error.
- Help, errors, download/upgrade messages and the final summary follow the selected language.

### Install method selection

- When a controlling terminal is available, after the language prompt the script asks: `1) Prebuilt binary`, `2) Build from source`, `3) Download latest release`. Pressing Enter defaults to the prebuilt binary when `dist/foxeditor-agent-<platform>` exists in the checkout, otherwise to the latest release.
- `--binary <path|url>`, `--from-source` and `--release` skip the method prompt. `FOXEDITOR_AGENT_BINARY` and `FOXEDITOR_AGENT_RELEASE_URL` also select an implicit method.
- Without a terminal, the script automatically uses `dist/foxeditor-agent-<platform>` when it runs from a checkout that has one; otherwise it uses the latest release.
- For the prebuilt-binary choice, the interactive prompt accepts a local path or an HTTP(S) URL. If `dist/foxeditor-agent-<platform>` or `bin/foxeditor-agent` exists in the current checkout, it is offered as the default.
- Source builds use the local checkout when `go.mod` is present; otherwise the script clones `FOXEDITOR_AGENT_REPO` (optionally at `FOXEDITOR_AGENT_SOURCE_REF`). Go 1.26+ and git (for cloning) are required.

Options: `--lang <en|zh>`, `--binary <path|url>`, `--prefix <dir>`, `--service`, `--no-service`, `--from-source`, `--release`, `--force` (release method), and `-h/--help`.

Environment: `FOXEDITOR_LANG` (script language), `FOXEDITOR_AGENT_PREFIX`, `FOXEDITOR_AGENT_BINARY`, `FOXEDITOR_AGENT_REPO`, `FOXEDITOR_AGENT_SOURCE_REF`, `FOXEDITOR_AGENT_RELEASE_URL`, `FOXEDITOR_AGENT_VERSION`, `FOXEDITOR_AGENT_SHA256`.

Install method details:

1. Local dist binary: when the script runs from a checkout with `dist/foxeditor-agent-<platform>` (for example after `make dist`), that binary is used automatically for non-interactive runs and is the default method in interactive runs. `--release` forces the latest release instead.
2. `--binary <path|url>`: install the supplied prebuilt binary (always replaces the current one). An HTTP(S) URL is downloaded; a gzip tar archive is extracted and its root `foxeditor-agent` executable is installed. `FOXEDITOR_AGENT_SHA256` can verify the downloaded file.
3. `--from-source`: build the local checkout when it contains `go.mod`; otherwise clone `FOXEDITOR_AGENT_REPO` (optionally at `FOXEDITOR_AGENT_SOURCE_REF`). Requires Go 1.26+ and git for cloning; version comes from `FOXEDITOR_AGENT_VERSION` (default `0.1.0`).
4. `FOXEDITOR_AGENT_BINARY`: prebuilt binary path or URL, used when no method flag is given.
5. Release download: `FOXEDITOR_AGENT_RELEASE_URL` when set, otherwise the official `https://github.com/foxterm/foxeditor-agent/releases/latest/download` directory.

A release directory must provide:

- `foxeditor-agent-<os>-<arch>.tar.gz` containing `foxeditor-agent` at the archive root;
- `foxeditor-agent-<os>-<arch>.tar.gz.sha256` (optional but recommended);
- `VERSION` (used to skip a download when the installed binary is already current);
- the release workflow additionally publishes `SHA256SUMS` for convenient verification.

Archive verification: `FOXEDITOR_AGENT_SHA256` wins if set; otherwise the `.sha256` sibling is fetched and verified with `sha256sum` or `shasum`. If neither is available the script warns and continues.

Automatic upgrade behaviour:

- The target version is read from the release `VERSION` asset (falling back to the latest release tag for the official repository).
- If the installed version equals the target, the binary download is skipped. Use `--force` to reinstall.
- If both versions have numeric major.minor.patch cores and the installed one is newer, the newer local build is kept unless `--force` is passed.
- Download and extracted binary versions are checked against `VERSION`; a mismatch aborts the installation.
- The binary is replaced atomically (temporary file + rename).
- If a launchd/systemd service is already running, it is restarted after the upgrade. On Linux a restart that would require an interactive password prompt is skipped and the manual `sudo systemctl restart` command is printed. With `--service`, the service is installed/restarted unconditionally.
- `agent.json`, installed language servers and other user data are never removed.

On a fresh install, the script runs `token` and shows the connection details. If `agent.json` already exists, it is preserved and the script prints where it is kept. On Linux, `--service` uses `sudo` automatically when not root. To point at a fork or mirror, set `FOXEDITOR_AGENT_RELEASE_URL` for releases or `FOXEDITOR_AGENT_REPO` for source builds.

## Building and testing

```bash
make build          # current platform → bin/foxeditor-agent
make cross          # all four platforms → dist/
make dist           # cross + release archives + .sha256 + VERSION + SHA256SUMS
make test           # go test ./...
make test-race      # race detector, current platform
make vet
make check          # fmt-check + vet + test
make client-tools   # install gomobile/gobind matching mobilebuild/go.mod (Go 1.26+)
make client         # build dist/FoxEditorAgent.xcframework (macOS + full Xcode)
make install        # build + install into PREFIX (default ~/.foxeditor/bin)
```

Source comments, CLI diagnostics, protocol error messages and the default error-code catalog are in English. `README.zh-CN.md` is the Chinese README translation.

`make cross` produces:

```text
dist/foxeditor-agent-darwin-arm64
dist/foxeditor-agent-darwin-amd64
dist/foxeditor-agent-linux-amd64
dist/foxeditor-agent-linux-arm64
```

`make dist` additionally produces `foxeditor-agent-<os>-<arch>.tar.gz`, per-archive `.sha256` files, `VERSION`, `SHA256SUMS` and the Homebrew formula `foxeditor-agent.rb`. Run `make homebrew-formula` to regenerate the formula from an existing `dist/SHA256SUMS`. Set `VERSION`, `COMMIT` and `BUILD_DATE` to override embedded metadata. All builds use `CGO_ENABLED=0`; versions of Go and dependencies are pinned in `go.mod`/`go.sum`.

### CI and releases

GitHub Actions workflows live in `.github/workflows/`:

- `ci.yml` builds and uploads the four-platform release archives on Ubuntu. Tests are intentionally skipped in CI for speed.
- `release.yml` runs on tags matching `v*`, builds all release archives with metadata from the tag, and publishes a GitHub Release with the archives, checksums, `VERSION`, `SHA256SUMS` and the generated Homebrew formula. It publishes without running the test suite.

The Go Mobile client XCFramework is built locally on macOS with `make client`; it is not part of the Linux CI workflow. The built framework is committed under `dist/FoxEditorAgent.xcframework` so SwiftPM consumers can use the package directly.

The release workflow also uploads the generated Homebrew formula as a release asset; the tap repository syncs it from the latest release.

### Homebrew tap

The Homebrew tap lives in `foxterm/homebrew-tap`. Its `.github/workflows/sync-formula.yml` workflow downloads `foxeditor-agent.rb` from the latest release of this repository, commits it as `Formula/foxeditor-agent.rb`, and pushes the update. It runs every six hours and on manual dispatch. Trigger it immediately after a release with:

```bash
gh workflow run sync-formula.yml -R foxterm/homebrew-tap
```

No cross-repository token or secret is required: the tap workflow uses its own repository's `GITHUB_TOKEN` and reads public release assets from this repository. The release workflow must upload the generated `foxeditor-agent.rb` asset, which `make dist` and the release job already do.

The generated formula targets all four release archives (`darwin-arm64`, `darwin-amd64`, `linux-arm64`, `linux-amd64`) with their SHA-256 checksums. Homebrew 6 and newer requires explicit trust for third-party taps, so users should install with `brew install foxterm/tap/foxeditor-agent`, or run `brew tap foxterm/tap`, `brew trust --formula foxterm/tap/foxeditor-agent`, and then `brew install foxeditor-agent`.

The GitHub Actions workflows currently skip tests; run `make check` and `make test-race` locally before tagging a release. `bash -n scripts/install.sh` and `bash -n scripts/render-homebrew-formula.sh` are also quick local checks.

Publish a release by pushing a version tag:

```bash
git tag v0.1.0
git push origin v0.1.0
```

The tag without its leading `v` is embedded as the binary version. The one-line installer uses the latest published GitHub Release.

The test suite is self-contained and does not require network access. It uses temporary directories from `TMPDIR`; set `TMPDIR` to any writable location when running tests in constrained environments. Tests cover:

- Config generation, secure permissions, LAN defaults/validation, defaults for partial files and token rotation.
- Error-code catalog completeness, deterministic ordering and English default messages.
- Filesystem confinement (including symlink escapes), encodings, atomic writes, permission preservation, rename/delete semantics and debounced watching.
- LSP `Content-Length` parsing, malformed headers, process pooling through a fake LSP test binary, resolver priority (config → managed → login PATH), archive extraction safety and installer metadata.
- PTY I/O, resize, close behavior and exit codes.
- Task streaming, environment handling, direct/shell modes and process-group cancellation.
- TLS identity generation/pinning, mutual token handshake, wrong-token rejection, QUIC stream isolation and mDNS advertisement/browsing (including shared port 5353 verification).
- QUIC authentication, fs watch events, task/terminal streaming, LSP framing round-trip via `/bin/cat`, feature switches, unknown channels and graceful shutdown.
- Go Mobile client integration: loopback and discovered LAN connections, certificate pinning, typed channel methods, ordered events, unexpected disconnects, callback reentrancy and request timeouts.
- launchd plist XML (`plutil -lint` when available), systemd unit generation and service-state helpers.

## Project layout

```text
foxeditor-agent/
├── .github/workflows/ci.yml        # cross-build and artifact upload
├── .github/workflows/release.yml   # tagged release build and GitHub Release publishing
├── LICENSE
├── scripts/install.sh
├── scripts/build-client.sh         # macOS/iOS Go Mobile XCFramework build
├── agent/                          # Go Mobile client SDK (Client, Session, EventHandler, typed channels, tests)
├── mobilebuild/                    # Go Mobile bind module (go.mod, go.sum, tools.go)
├── docs/client.md                  # Go Mobile client SDK guide
├── docs/client.zh-CN.md            # Chinese client guide
├── docs/swift-package.md           # Swift Package integration guide
├── docs/swift-package.zh-CN.md     # Chinese Swift Package guide
├── cmd/agent/main.go               # CLI entry point
├── cmd/agent/main_test.go
├── internal/config/config.go       # config persistence, token generation, feature switches
├── internal/config/config_test.go
├── internal/protocol/envelope.go   # msgp wire envelope and helper types
├── internal/protocol/errors.go     # centralized error codes, categories and English defaults
├── internal/protocol/envelope_test.go
├── internal/protocol/errors_test.go
├── internal/shellenv/shellenv.go   # login shell / PATH discovery and environment helpers
├── internal/shellenv/shellenv_test.go
├── internal/fs/fs_manager.go       # scoped FS operations + fsnotify watcher
├── internal/fs/fs_manager_test.go
├── internal/lsp/pool.go            # LSP stdio process pool, Content-Length codec, resolver
├── internal/lsp/installer.go       # language registry, download/extract/install/uninstall
├── internal/lsp/doctor.go          # environment diagnostics
├── internal/lsp/pool_test.go
├── internal/lsp/installer_test.go
├── internal/terminal/pty_mgr.go    # PTY sessions and window resize
├── internal/terminal/pty_mgr_test.go
├── internal/task/runner.go         # streaming commands and process-group cancellation
├── internal/task/runner_test.go
├── internal/service/daemon.go      # launchd/systemd service management
├── internal/service/daemon_test.go
├── internal/server/server.go       # QUIC service, stream lifecycle, event routing and connection resources
├── internal/server/handlers.go     # channel handlers
├── internal/server/server_test.go
├── internal/lan/identity.go        # self-signed TLS identity, certificate generation and fingerprint
├── internal/lan/identity_test.go
├── Makefile
├── Package.swift                   # Swift Package Manager manifest (checked-in XCFramework binary target)
├── dist/FoxEditorAgent.xcframework  # checked-in SwiftPM binary target (rebuilt with make client)
├── go.mod
├── go.sum
├── README.md
├── README.zh-CN.md
└── .gitignore
```

`internal/transport` owns QUIC/TLS/token framing, `internal/auth` owns proof computation, `internal/mdns` owns DNS-SD advertisement and browsing, and `internal/server` owns connection resources, event routing and channel dispatch. `agent/` and `mobilebuild/` provide the Go Mobile client.

## Troubleshooting

- **`server_not_found` for a language**: run `foxeditor-agent doctor`, then `foxeditor-agent lsp install <language>`. Verify the server appears with `source=managed` or `source=path` in `lsp list`.
- **Tools not found when launched as a service**: verify the login Shell PATH with `doctor`. nvm/Homebrew PATH entries usually live in interactive startup files; the agent loads them through `-ilc`. Check the `Shell error` field if the query fails.
- **Language server uses the wrong binary**: user `lsp` overrides take priority; inspect `source` in the start result. Remove or correct the override, or provide explicit `args`.
- **Authentication loop / 429**: five failures lock the peer IP for 60 seconds. Wait for `Retry-After`. The limiter uses the TCP peer IP, not proxy headers.
- **Remote connection impossible**: the local listener only accepts loopback addresses. Use a fixed `lan.port` (for NAT/firewall) or `foxeditor-agent discover` for the random port; when UDP is unavailable use a VPN, leased line or SSH port forwarding.
- **LAN discovery finds nothing**: confirm `lan.enabled` and `mdns.enabled` are true, allow UDP 5353 multicast and the actual QUIC UDP port through the firewall, and run `discover` on the same subnet. If the system mDNS daemon owns 5353 exclusively and sharing fails, use a fixed port with a manual endpoint.
- **TLS certificate errors on LAN**: the LAN certificate is self-signed and not trusted by system roots; clients must pin the SHA-256 fingerprint returned by authenticated discovery.
- **macOS service fails to start**: run `foxeditor-agent service install` without `sudo`, make sure you are logged into the GUI session, and inspect `~/.foxeditor/logs/agent.err.log`.
- **Linux service fails to start**: run `sudo journalctl -u foxeditor-agent -n 100 --no-pager`; make sure the binary path in the unit still exists and the invoking user has access to it.
- **`sudo foxeditor-agent` says command not found**: `sudo` resets `PATH`. Run `foxeditor-agent service install` (it re-executes itself with sudo using the absolute path) or run `sudo "$(command -v foxeditor-agent)" service install`.
- **clangd on arm64**: official upstream archives are x86_64-only. Install Xcode Command Line Tools or `brew install llvm` on macOS; install `clangd` with your package manager on Linux. `lsp install cpp` detects and wraps the available binary.
- **Token rotated while the agent is running**: the agent reloads the new token from `agent.json` and closes sessions authenticated with the old token. Existing client Sessions receive `OnClosed` (they do not reconnect with an invalidated token); create a new Session with the new token.
- **Filesystem operation rejected with `outside_workspace`**: a symlink or `..` component resolves outside the requested workspace. Choose the correct workspace root or use a path inside it.

## License

MIT License. See [LICENSE](LICENSE).
