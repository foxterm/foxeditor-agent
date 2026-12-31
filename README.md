# FoxEditor Agent

**English** | [简体中文](README.zh-CN.md)

Repository: [github.com/foxterm/foxeditor-agent](https://github.com/foxterm/foxeditor-agent)

[![CI](https://github.com/foxterm/foxeditor-agent/actions/workflows/ci.yml/badge.svg)](https://github.com/foxterm/foxeditor-agent/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/foxterm/foxeditor-agent)](https://github.com/foxterm/foxeditor-agent/releases)

FoxEditor Agent is the single-binary remote development daemon for the native FoxEditor code editor. It multiplexes six capabilities over one authenticated WebSocket connection:

1. `system` — handshake, host information, feature flags and environment diagnostics.
2. `fs` — scoped remote filesystem operations and recursive change watching.
3. `lsp` — multi-workspace, multi-language LSP 3.17 stdio process pool with exact `Content-Length` framing.
4. `installer` — one-command installation of popular language servers into `~/.foxeditor/lsp/`.
5. `terminal` — full interactive PTY sessions with dynamic `TIOCSWINSZ` resizing.
6. `task` — streaming build/test/Git command runner with process-group cancellation.

The agent targets **macOS (`darwin`) and Linux on `amd64` and `arm64`**, ships as a pure-Go static binary (`CGO_ENABLED=0`), and uses only three direct dependencies: `gorilla/websocket`, `fsnotify` and `creack/pty`.

## Contents

- [Requirements](#requirements)
- [Quick start](#quick-start)
- [Security model](#security-model)
- [LAN discovery](#lan-discovery)
- [CLI reference](#cli-reference)
- [Configuration](#configuration)
- [Environment](#environment)
- [WebSocket protocol](#websocket-protocol)
  - [Connection and envelope](#connection-and-envelope)
  - [system](#system-channel)
  - [fs](#fs-channel)
  - [lsp](#lsp-channel)
  - [installer](#installer-channel)
  - [terminal](#terminal-channel)
  - [task](#task-channel)
- [Go Mobile client SDK](#go-mobile-client-sdk)
- [Error code reference](#error-code-reference)
- [Language server registry](#language-server-registry)
- [System service](#system-service)
- [Install script](#install-script)
- [Building and testing](#building-and-testing)
- [Project layout](#project-layout)
- [Troubleshooting](#troubleshooting)
- [License](#license)

## Requirements

- Go **1.23 or newer** to build from source or use `--from-source`; release and prebuilt-binary installs do not require Go.
- The Go Mobile client SDK additionally requires macOS with a full Xcode installation and Go **1.26 or newer** for its `mobilebuild/` module; the daemon itself remains compatible with Go 1.23.
- macOS or Linux; `amd64` or `arm64`.
- Runtime requirements depend on the feature in use:
  - `go` toolchain for installing `gopls`.
  - Node.js and npm for TypeScript, PHP and Python servers.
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

`start` runs the agent in the foreground. By default it serves local clients on `ws://127.0.0.1:58920` and LAN clients on `wss://0.0.0.0:58921` with mandatory TLS; UDP discovery listens on `58920`. The local `host` must remain a loopback address. Adjust the `lan` section in `agent.json` to change the LAN listener or disable it.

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

To install a local build into `~/.foxeditor/bin` through the installer, run `./scripts/install.sh --from-source [--service]` (requires Go 1.23+). A prebuilt binary can be installed with `./scripts/install.sh --binary <path|url>`.

## Security model

- **Bearer token at upgrade time.** `GET /ws` must carry exactly one `Authorization: Bearer <token>` header. A token in the query string is never accepted.
- **Random token.** Generated tokens are `fxe_` followed by 32 cryptographically random bytes in lowercase hex (64 characters, 256 bits).
- **Filesystem permissions.** `agent.json` is forced to `0600` on every load and save; the configuration directory is forced to `0700`.
- **Brute-force protection.** Five consecutive authentication failures from one source IP lock that source for 60 seconds. While locked, even a valid token receives HTTP `429` with `Retry-After`. `X-Forwarded-For` is intentionally ignored; the TCP peer address is used.
- **Loopback is plain; LAN is TLS.** The local listener only accepts loopback hosts and speaks plain `ws://`. The LAN listener uses `wss://` with TLS 1.2+ and a self-signed ECDSA certificate stored under `~/.foxeditor/tls/`; non-loopback plaintext listeners are rejected. The certificate is pinned by SHA-256 fingerprint delivered through authenticated discovery. Keep the LAN firewall closed to untrusted networks; do not expose the service to the public internet.
- **Discovery is token-authenticated.** UDP discovery uses HMAC-SHA256 keys derived from the access token; the token is never transmitted. Only replies carrying a valid response MAC are accepted, and clients must pin the reported certificate fingerprint before sending the Bearer token. See [LAN discovery](#lan-discovery).
- **The token is powerful.** A token holder can execute arbitrary commands through `terminal` and `task` under the agent's user account. The `fs` channel confines operations to the supplied `workspaceRoot`, but terminal/task processes are not sandboxed. Treat the token like an SSH key.
- **Token rotation.** `foxeditor-agent token --rotate` writes a new token immediately. A running agent must be restarted to pick it up.
- **Feature switches.** `enable_fs`, `enable_lsp`, `enable_terminal`, `enable_task` and `enable_installer` disable their channels; requests receive `feature_disabled`. `system` is always enabled.
- **Heartbeats.** The server pings every 25 seconds and expects a pong within 60 seconds. Standard WebSocket clients answer automatically.

## LAN discovery

The agent exposes two WebSocket endpoints and one discovery responder:

- Local: `ws://127.0.0.1:58920/ws` — plaintext, loopback only.
- LAN: `wss://<LAN IP>:58921/ws` — TLS mandatory; `lan.enabled` defaults to `true`.
- Discovery: UDP `58920` — broadcast query and unicast authenticated reply.

Discovery flow:

1. A client with the access token derives discovery keys and broadcasts a query to UDP 58920 on each active IPv4 interface. The bundled CLI also queries loopback.
2. The agent verifies the query MAC, applies a per-source rate limit and replies unicast with its agent version, hostname, TLS port, certificate fingerprint and a response MAC.
3. The client verifies the response MAC and echoed nonce, uses the UDP source address as the host, pins the certificate fingerprint and connects to `wss://<IP>:<port>/ws`. The Bearer token is sent only inside TLS.

Because both the query and response are keyed by the token, discovery is not an unauthenticated scan: the client must already have the access token. The token itself never appears in UDP packets.

Wire format:

```text
Query:    FEDA | ver=1 | type=1 | flags=0 | reserved=0 | nonce[16] | MAC[32]
Response: FEDA | ver=1 | type=2 | flags=0 | reserved=0 | nonce[16] |
          tls_port[2] | cert_fp[32] | version_len[1] | version |
          hostname_len[1] | hostname | MAC[32]
```

- `tls_port` is big-endian. MAC is HMAC-SHA256 over every preceding byte.
- Keys: `master = HMAC-SHA256(token, "foxeditor-discovery-v1")`, `query_key = HMAC-SHA256(master, "query")`, `response_key = HMAC-SHA256(master, "response")`.
- Version strings are limited to 64 bytes and hostnames to 128 bytes; replies stay small.

CLI:

```bash
foxeditor-agent discover
foxeditor-agent discover --json --timeout 2s --token fxe_...
```

By default `discover` reads the token and discovery port from `agent.json`; pass `--token` when running on a client machine without an agent config.

TLS identity:

- On first LAN start the agent writes `~/.foxeditor/tls/server.crt` and `server.key` (ECDSA P-256, self-signed, 10-year validity, key mode `0600`).
- The certificate includes the machine hostname, `localhost`, `127.0.0.1` and `::1` in its SANs. Clients pin the SHA-256 fingerprint from the authenticated discovery reply, so no public CA is required.
- Delete both files to rotate the identity; clients must rediscover the new fingerprint.
- Allow TCP 58921 and UDP 58920 through the LAN firewall.

The editor client must verify the discovery MAC, pin the TLS fingerprint and send the access token only over `wss://`. `foxeditor-agent discover` is the reference discovery client.

The Go Mobile client in `agent/` implements this flow through `Client.DiscoverServers` and `Client.Connect`. See the [Go Mobile client SDK guide](docs/client.md). The [Remote development section](docs/swift-package.md#remote-development) covers the client-side workflow: opening a remote folder, browsing and editing files, watching changes, and running remote LSP, terminals and tasks.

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
| `start` | Runs the local WebSocket server and the LAN TLS listener in the foreground and handles `SIGINT`/`SIGTERM` gracefully. `--host` must be a loopback address; LAN TLS and discovery follow the `lan` section of `agent.json`. Explicit `--host` / `--port` values are persisted to `agent.json`, so a later `token` prints matching details. |
| `token` | Prints the loopback `Host`, `Port`, `Token` and import `URI`. Creates the config file on first use. Use `discover` for LAN endpoints. |
| `discover` | Sends token-authenticated UDP discovery queries and prints verified `wss://` endpoints with TLS fingerprints. `--json` prints the result array, `--timeout` defaults to 3s, `--token` defaults to `agent.json`, and `--port` defaults to the configured discovery port. |
| `token --rotate` | Generates and persists a new token. The warning about restarting a running agent is written to stderr. |
| `lsp list` | Shows each registered language, server binary, managed install state, final availability, source (`config`, `managed`, `path`) and resolved path. |
| `lsp install <language>` | Installs or updates a server. Progress is printed to stderr and the final path to stdout. |
| `lsp uninstall <language>` | Removes only files managed under `~/.foxeditor/lsp`; global installations on `PATH` are untouched. |
| `doctor` | Collects OS, architecture, hostname, shell, login PATH, toolchain versions and the status of all language servers. `--json` prints the same report as JSON. |
| `service` | Installs, removes or reports the launchd/systemd service. |
| `version` | Prints agent version, commit and build date, injected with `-ldflags -X main.version=...` etc. |

Languages and accepted aliases:

```text
go, typescript, php, python, rust, cpp, lua
golang → go; ts, js, javascript → typescript; py, python3 → python;
rs → rust; c, c++, cc, cxx → cpp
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
    "port": 58921,
    "discovery_enabled": true,
    "discovery_port": 58920
  },
  "token": "fxe_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
  "enable_fs": true,
  "enable_lsp": true,
  "enable_terminal": true,
  "enable_task": true,
  "enable_installer": true,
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
| `lan.enabled` | Enables the TLS LAN listener and discovery responder. Defaults to `true`. |
| `lan.host` | LAN TLS bind address, default `0.0.0.0` (all interfaces). |
| `lan.port` | LAN TLS WebSocket port, default `58921`; it must differ from `port`. |
| `lan.discovery_enabled` | Enables UDP discovery when `lan.enabled` is true. Defaults to `true`. |
| `lan.discovery_port` | UDP discovery port, default `58920`. It may equal `port` because TCP and UDP are separate. |
| `token` | Access token. If missing, the agent generates one and writes it back. |
| `enable_fs`, `enable_lsp`, `enable_terminal`, `enable_task`, `enable_installer` | Per-channel switches, all `true` by default. Missing fields in an older/partial file default to `true`. |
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

## WebSocket protocol

### Connection and envelope

- Local endpoint: `ws://<host>:<port>/ws` (`host` must be a loopback address).
- LAN endpoint: `wss://<lan-host>:<lan-port>/ws` (TLS required).
- Authentication: `Authorization: Bearer <token>` on the HTTP upgrade request.
- Health check (no auth): `GET /healthz`.
- Transport: JSON text frames (binary frames carrying JSON are accepted).
- Every message uses the same envelope:

```json
{
  "id": "request UUID",
  "channel": "system | fs | lsp | installer | terminal | task",
  "action": "action name",
  "sessionId": "session id",
  "language": "language id",
  "workspaceRoot": "workspace path",
  "payload": {}
}
```

Rules:

- Request `id`s are UUID v4 strings generated by the client. A response reuses the request's `id`, `channel` and `action`.
- Responses carry the result directly in `payload`, with `"ok": true`; failures use:
  ```json
  {"ok": false, "error": {"code": "stable_code", "message": "English detail"}}
  ```
- Server-initiated events have no `id`. Correlate them with `channel`, `action` and `sessionId`.
- Successful events may arrive immediately after a start request; a client should buffer events by `sessionId` rather than assuming the start response is always the first message. In particular, terminal and task output can be produced before the creation/start acknowledgement.
- Top-level `sessionId`, `language` and `workspaceRoot` are canonical. Some payloads also accept the same fields as fallbacks.
- Actions that affect one `lsp`, `terminal` or `task` session are executed in arrival order when `sessionId` is supplied in the envelope (recommended). Filesystem operations are concurrent; wait for a response when one operation depends on another (for example `write` then `rename`).
- On connect the server immediately emits a `system` / `ready` event with `authenticated: true`, feature flags and host metadata. The upgrade-time token check is the real authentication; `system` / `auth` is an in-band confirmation handshake and does not re-check a token.
- Limits: WebSocket message 160 MiB, file read/write 64 MiB, LSP payload 128 MiB, LSP header block 64 KiB, terminal dimensions 1000 columns × 1000 rows.
- On graceful shutdown, open WebSockets are closed and child processes are reclaimed.

### `system` channel

| Action | Payload | Result |
| --- | --- | --- |
| `auth`, `hello` | `{}` | Host metadata plus `authenticated: true`. |
| `info` | `{}` | Same host metadata. |
| `features` | `{}` | `{"ok": true, "features": {"system": true, "fs": true, ...}}`. |
| `ping` | `{}` | `{"ok": true, "time": "<RFC3339>"}`. |
| `doctor` | `{}` | The full doctor report expanded at the payload top level, with `ok: true`. |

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
| `watch` | `{"path": ".", "id": "optional-watch-id"}` | Recursively watches directories. Returns `{"ok": true, "watchId", "root", "path"}`. Watch IDs come from `payload.id`, `payload.watchId`, envelope `sessionId`, payload `sessionId`, or are generated. |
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

`read` includes `path`, `workspaceRoot`, `encoding`, `content`, `size`, `modTime`, `mode`.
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

At most 16 LSP processes may run concurrently on one WebSocket connection.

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

Events:

- `lsp` / `message`: `payload` is the exact JSON body read from the server's stdout, byte-for-byte. Header details are not re-emitted. `language` and `workspaceRoot` are included.
- `lsp` / `stderr`: `{"ok": true, "text": "..."}`. Use for logs; stderr is not part of JSON-RPC framing.
- `lsp` / `exit`: `{"ok": true, "exitCode": 0, "signal": ""}`. A signaled process reports `128 + signal` (for example 143 for `SIGTERM`) and sets `signal`.
- `lsp` / `error`: LSP framing errors use `{"ok": false, "error": {"code": "lsp_error", ...}}`. A malformed stdout frame terminates the process group because the stream is no longer synchronized.

Framing guarantees:

- Outgoing frames are exactly `Content-Length: <bytes>\r\n\r\n` plus the payload.
- Incoming header blocks are capped at 64 KiB, payloads at 128 MiB. Only `Content-Length` is interpreted; other headers are ignored. Truncated or invalid lengths terminate that session with an `error` event.
- Writes to stdin for one session are serialized. Requests affecting a session are also processed in arrival order when `sessionId` is supplied in the envelope, so `start` → `message` → `stop` can be sent without waiting for intermediate responses in normal use; waiting for the `start` response before sending `initialize` is still recommended.

Example:

```json
{"id":"4fe3...","channel":"lsp","action":"start","sessionId":"go-1","language":"go","workspaceRoot":"/Users/me/project","payload":{}}
{"id":"1a77...","channel":"lsp","action":"message","sessionId":"go-1","payload":{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"processId":null,"rootUri":"file:///Users/me/project","capabilities":{}}}}
```

### `installer` channel

| Action | Envelope / payload | Result |
| --- | --- | --- |
| `install` | Top-level `language` (required). Optional `sessionId` is echoed on progress events. | Blocks until the install finishes. Progress is streamed; the final response is `{"ok": true, "language", "binary", "path", "binaries"}`. |
| `uninstall` | Top-level `language` (required). | `{"ok": true, "language", "removed": true, "removedPaths": [...]}`. Only managed files are removed. |
| `list`, `status` | — | `{"ok": true, "languages": [...]}`. Each entry includes `language`, `name`, `description`, `binary`, `method`, `installed` (managed install present), `available` (resolved through the normal lookup order), `source`, `path`, `defaultArgs`, `requirements`, `repo`. |

Progress events use channel `installer`, action `progress`, and payload:

```json
{"language":"typescript","percent":50,"status":"npm: added 3 packages", "done":false}
```

`done` is true on the final success or failure event. A failed event also has `"error": "..."`; the request itself still finishes with an `ok: false` error payload. Percentages are monotonic; log-style statuses can repeat the same percentage. Downloads report real byte progress when `Content-Length` is available. Installations of the same language are serialized across the daemon; unrelated languages can run concurrently.

Installation details:

- **Go (`gopls`)**: runs `go install golang.org/x/tools/gopls@latest` with `GOBIN=~/.foxeditor/lsp/bin`.
- **TypeScript**: `npm install --prefix <staging> --no-audit --no-fund --save-exact typescript-language-server typescript`, isolated under `lsp/npm/typescript`, then atomically moved into place. The wrapper is `lsp/bin/typescript-language-server`.
- **PHP**: isolated npm install of `intelephense`.
- **Python**: isolated npm install of `pyright`; wrappers expose both `pyright` and the actual language server command `pyright-langserver`.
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

| Action | Payload | Result |
| --- | --- | --- |
| `create`, `open`, `start` | `{"shell": "/bin/zsh", "args": [...], "cwd": "...", "env": {...}, "cols": 80, "rows": 24}`. All optional. | Creates a PTY and starts the Shell. Response: `{"ok": true, "sessionId", "shell", "cwd", "cols", "rows", "pid"}`. |
| `input` | `{"sessionId": "term-1", "data": "<base64>"}`; alternatively `{"text": "raw unicode"}` or `{"data": "...", "encoding": "utf8"}`. | `{"ok": true, "bytes": N}`. |
| `resize` | `{"sessionId": "term-1", "cols": 120, "rows": 40}`. | Calls `TIOCSWINSZ` via `pty.Setsize`. Response: `{"ok": true, "cols", "rows"}`. |
| `close` | `{"sessionId": "term-1"}`. | Sends `SIGHUP` to the process group, closes the PTY and escalates to `SIGKILL` after 2 seconds if needed. |
| `list` | — | `{"ok": true, "sessions": [...]}`. |

Details:

- If `shell` is omitted, the user's login Shell is used. If `args` is omitted, the Shell is started with `-l`; supply `"args": []` to start it without arguments.
- If `cwd` is omitted and a `workspaceRoot` was supplied, that workspace is the working directory. Otherwise the home directory is used. Absolute `cwd` values are allowed.
- Default size: 80 × 24. Allowed range: 1–1000 for each dimension on resize; zero on create selects the default.
- The environment inherits the login Shell PATH, sets `TERM=xterm-256color` and `COLORTERM=truecolor`, and merges `env` overrides.
- `sessionId` is taken from the envelope, then payload fallback, then generated. Supply it explicitly if you want to send `input`/`resize`/`close` without waiting for the creation response.
- Output is raw bytes encoded with standard Base64, because PTY output may contain arbitrary or invalid UTF-8. Events use channel `terminal`:
  - `output`: `{"ok": true, "data": "<base64>", "encoding": "base64"}`;
  - `exit`: `{"ok": true, "exitCode": 130, "signal": "interrupt"}`.
- Terminal actions for a session are processed in arrival order when `sessionId` is supplied in the envelope.
- Closing the WebSocket closes all PTY sessions and reaps their process groups.

### `task` channel

| Action | Payload | Result |
| --- | --- | --- |
| `run`, `start` | `{"command": "go test ./...", "cwd": "...", "env": {...}, "shell": "/bin/zsh"}`. If `args` is omitted, `command` is executed by the login Shell with `-lc`. If `args` is present (even `[]`), `command` is executed directly with those arguments. | Immediate acknowledgement: `{"ok": true, "sessionId", "pid", "command", "mode", "cwd"}`. |
| `exec` | `{"command": "go", "args": ["test", "./..."], "cwd": "..."}`. | Always direct exec; `args` is optional. |
| `cancel` | `{"sessionId": "task-1"}`. | Sends `SIGTERM` to the whole process group, then `SIGKILL` after 2 seconds if still alive. Returns immediately; the `exit` event follows. |
| `list` | — | `{"ok": true, "tasks": [...]}` with `sessionId`, `command`, `mode`, `cwd`, `pid`, `startedAt`. |

Details:

- The task is started in its own process group. `cancel`, `close` of the connection and agent shutdown signal the entire group, so build tools and Shell children are included.
- `stdin` is `/dev/null`; use `terminal` for interactive programs.
- `cwd` defaults to `workspaceRoot` when supplied, otherwise the home directory. Absolute `cwd` outside the workspace is allowed because task/terminal commands are inherently unsandboxed.
- Direct-mode executables without a slash are resolved through the login Shell PATH. `env` overrides are merged after PATH setup.
- Output events use channel `task`, action `output`, with `stream` (`stdout` or `stderr`), `data` (Base64) and `encoding: "base64"`.
- The final event is `task` / `exit` with `{"ok": true, "exitCode": N, "signal": "..."}`. A process terminated by a signal reports `128 + signal`; `signal` is set in that case. Output for both streams is drained before `exit` is emitted (bounded wait, then pipes are closed).
- `run` / `exec` acknowledge the spawn immediately; clients must watch events to learn the final exit code.
- Per-session task actions are processed in order, so `run` followed by `cancel` preserves the intended ordering.

## Go Mobile client SDK

The public `agent/` package is a Go client for the daemon, designed for binding with Go Mobile. `make client` builds it into `dist/FoxEditorAgent.xcframework` with iOS device, iOS simulator and macOS slices. The SDK implements authenticated discovery, certificate pinning, token authentication, request/response correlation and ordered event dispatch, and exposes typed methods for all six channels.

Building the client requires macOS with a full Xcode installation and Go 1.26 or newer for the `mobilebuild/` module; the daemon and root module still build with Go 1.23. Install the matching Go Mobile tools once and build:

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

- Connect to another machine with `try client.discoverServers(0, timeoutMilliseconds: 3000)` and `try client.connect(server, handler: events)`. The token is required for discovery and is never sent over UDP; `connect` uses `wss://` and pins the discovered fingerprint. A non-loopback endpoint without a fingerprint is rejected.
- Network calls block the calling thread, so call them off the main thread. Event callbacks run on a background goroutine and are serialized; dispatch UI work to the main queue. Callbacks may call `Session` methods, including `close()`.
- `OnClosed` is only for unexpected disconnects; an explicit `session.close()` does not call it. A session is single-use; a `Client` can create multiple sessions.
- Typed methods bridge protocol failures to `NSError` whose message is `"<code>: <message>"`. Use `session.request(_:)` when the app needs `Response.errorCode` directly.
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
sudo foxeditor-agent service install
foxeditor-agent service status
sudo foxeditor-agent service uninstall
```

- Unit path: `/etc/systemd/system/foxeditor-agent.service`.
- Documentation: `https://github.com/foxterm/foxeditor-agent`.
- When invoked through `sudo`, the service runs as `SUDO_USER` with that user's home and primary group. If invoked directly as root, it runs as root — avoid that unless you intend it.
- `Environment="HOME=<target home>"` ensures `~/.foxeditor/agent.json` is the correct user's configuration.
- ExecStart: `<absolute agent path> start`; `Restart=on-failure`; `RestartSec=3`; `LimitNOFILE=65536`.
- Install writes the unit, runs `systemctl daemon-reload`, then `systemctl enable --now foxeditor-agent.service`; a failure rolls back the unit file.
- Uninstall runs `systemctl disable --now`, removes the unit, reloads systemd and resets failed state. It is idempotent.
- Status checks the unit file and `systemctl is-active`.

The systemd unit is generated with escaping for spaces, quotes, `%` specifiers and `$` expansion in paths. Both service types depend on the agent binary remaining at the absolute path recorded at install time. Move/copy the binary to a stable location before installing the service.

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
- Source builds use the local checkout when `go.mod` is present; otherwise the script clones `FOXEDITOR_AGENT_REPO` (optionally at `FOXEDITOR_AGENT_SOURCE_REF`). Go 1.23+ and git (for cloning) are required.

Options: `--lang <en|zh>`, `--binary <path|url>`, `--prefix <dir>`, `--service`, `--no-service`, `--from-source`, `--release`, `--force` (release method), and `-h/--help`.

Environment: `FOXEDITOR_LANG` (script language), `FOXEDITOR_AGENT_PREFIX`, `FOXEDITOR_AGENT_BINARY`, `FOXEDITOR_AGENT_REPO`, `FOXEDITOR_AGENT_SOURCE_REF`, `FOXEDITOR_AGENT_RELEASE_URL`, `FOXEDITOR_AGENT_VERSION`, `FOXEDITOR_AGENT_SHA256`.

Install method details:

1. Local dist binary: when the script runs from a checkout with `dist/foxeditor-agent-<platform>` (for example after `make dist`), that binary is used automatically for non-interactive runs and is the default method in interactive runs. `--release` forces the latest release instead.
2. `--binary <path|url>`: install the supplied prebuilt binary (always replaces the current one). An HTTP(S) URL is downloaded; a gzip tar archive is extracted and its root `foxeditor-agent` executable is installed. `FOXEDITOR_AGENT_SHA256` can verify the downloaded file.
3. `--from-source`: build the local checkout when it contains `go.mod`; otherwise clone `FOXEDITOR_AGENT_REPO` (optionally at `FOXEDITOR_AGENT_SOURCE_REF`). Requires Go 1.23+ and git for cloning; version comes from `FOXEDITOR_AGENT_VERSION` (default `0.1.0`).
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

`make dist` additionally produces `foxeditor-agent-<os>-<arch>.tar.gz`, per-archive `.sha256` files, `VERSION` and `SHA256SUMS`. Set `VERSION`, `COMMIT` and `BUILD_DATE` to override embedded metadata. All builds use `CGO_ENABLED=0`; versions of Go and dependencies are pinned in `go.mod`/`go.sum`.

### CI and releases

GitHub Actions workflows live in `.github/workflows/`:

- `ci.yml` builds and uploads the four-platform release archives on Ubuntu. Tests are intentionally skipped in CI for speed.
- `release.yml` runs on tags matching `v*`, builds all release archives with metadata from the tag, and publishes a GitHub Release with the archives, checksums, `VERSION` and `SHA256SUMS`. It publishes without running the test suite.

The Go Mobile client XCFramework is built locally on macOS with `make client`; it is not part of the Linux CI workflow. The built framework is committed under `dist/FoxEditorAgent.xcframework` so SwiftPM consumers can use the package directly.

The GitHub Actions workflows currently skip tests; run `make check` and `make test-race` locally before tagging a release. `bash -n scripts/install.sh` is also a quick local check.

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
- LAN TLS identity generation/pinning, discovery MAC/tamper checks, UDP discovery client/server behavior and the TLS LAN listener.
- WebSocket auth lockout, handshake, fs watch events, task/terminal streaming, LSP framing round-trip via `/bin/cat`, feature switches, unknown channels and graceful shutdown.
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
├── internal/protocol/envelope.go   # unified JSON envelope and helper types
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
├── internal/server/ws_server.go    # HTTP/WS, auth limiter, client lifecycle, routing
├── internal/server/handlers.go     # channel handlers
├── internal/server/server_test.go
├── internal/lan/identity.go        # self-signed LAN TLS identity, certificate generation and fingerprint
├── internal/lan/identity_test.go
├── internal/discovery/protocol.go  # UDP discovery packet format and HMAC keys
├── internal/discovery/server.go    # authenticated UDP discovery responder
├── internal/discovery/client.go    # discovery query client and verified results
├── internal/discovery/discovery_test.go
├── Makefile
├── Package.swift                   # Swift Package Manager manifest (checked-in XCFramework binary target)
├── dist/FoxEditorAgent.xcframework  # checked-in SwiftPM binary target (rebuilt with make client)
├── go.mod
├── go.sum
├── README.md
├── README.zh-CN.md
└── .gitignore
```

The extra modules beyond the original ten-file layout (`shellenv`, `server/handlers.go`, `lsp/doctor.go`, `lan`, `discovery`, tests) keep the connection lifecycle separate from channel-specific request parsing, LAN TLS and UDP discovery, and share the shell discovery logic between installers, tasks and diagnostics. The `agent/` package and `mobilebuild/` module add the Go Mobile client without changing the daemon's Go 1.23 root module.

## Troubleshooting

- **`server_not_found` for a language**: run `foxeditor-agent doctor`, then `foxeditor-agent lsp install <language>`. Verify the server appears with `source=managed` or `source=path` in `lsp list`.
- **Tools not found when launched as a service**: verify the login Shell PATH with `doctor`. nvm/Homebrew PATH entries usually live in interactive startup files; the agent loads them through `-ilc`. Check the `Shell error` field if the query fails.
- **Language server uses the wrong binary**: user `lsp` overrides take priority; inspect `source` in the start result. Remove or correct the override, or provide explicit `args`.
- **Authentication loop / 429**: five failures lock the peer IP for 60 seconds. Wait for `Retry-After`. The limiter uses the TCP peer IP, not proxy headers.
- **Remote connection impossible**: the local listener only accepts loopback connections. Use `foxeditor-agent discover` and connect to the verified `wss://` endpoint, or use an SSH tunnel (for example `ssh -L 58920:127.0.0.1:58920 user@host`).
- **LAN discovery finds nothing**: confirm `lan.enabled` and `lan.discovery_enabled` are true, allow UDP 58920 and TCP 58921 through the firewall, and run `discover` on the same subnet. Clients without `agent.json` need `--token`.
- **TLS certificate errors on LAN**: the LAN certificate is self-signed and not trusted by system roots; clients must pin the SHA-256 fingerprint returned by authenticated discovery.
- **macOS service fails to start**: run `foxeditor-agent service install` without `sudo`, make sure you are logged into the GUI session, and inspect `~/.foxeditor/logs/agent.err.log`.
- **Linux service fails to start**: run `sudo journalctl -u foxeditor-agent -n 100 --no-pager`; make sure the binary path in the unit still exists and the invoking user has access to it.
- **clangd on arm64**: official upstream archives are x86_64-only. Install Xcode Command Line Tools or `brew install llvm` on macOS; install `clangd` with your package manager on Linux. `lsp install cpp` detects and wraps the available binary.
- **Token rotated while the agent is running**: restart the agent; the process keeps using the token loaded at startup.
- **Filesystem operation rejected with `outside_workspace`**: a symlink or `..` component resolves outside the requested workspace. Choose the correct workspace root or use a path inside it.

## License

MIT License. See [LICENSE](LICENSE).
