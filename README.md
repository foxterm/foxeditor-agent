# FoxEditor Agent

**English** | [简体中文](README.zh-CN.md)

Repository: [github.com/foxterm/foxeditor-agent](https://github.com/foxterm/foxeditor-agent)

[![CI](https://github.com/foxterm/foxeditor-agent/actions/workflows/ci.yml/badge.svg)](https://github.com/foxterm/foxeditor-agent/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/foxterm/foxeditor-agent)](https://github.com/foxterm/foxeditor-agent/releases)

FoxEditor Agent is the local loopback companion for the native FoxEditor code editor. FoxEditor performs filesystem, search and Git work itself; the agent supplies only the process-oriented local services that need host access. It multiplexes three capabilities over one token-authenticated QUIC connection on `127.0.0.1`:

1. `system` — handshake, host information, feature flags, live process load and environment diagnostics.
2. `lsp` — multi-workspace, multi-language LSP 3.17 stdio process pool, plus language-server installation and management into `~/.foxeditor/lsp/`.
3. `terminal` — full interactive PTY sessions with dynamic `TIOCSWINSZ` resizing.

The agent targets **macOS (`darwin`) and Linux on `amd64` and `arm64`**, ships as a pure-Go static binary (`CGO_ENABLED=0`), and uses direct dependencies `quic-go`, `msgp`, `fsnotify` and `creack/pty`. It binds only to a loopback address; there is no LAN listener, mDNS discovery, tunnel/forwarding or remote profile support.

## Contents

- [Requirements](#requirements)
- [Quick start](#quick-start)
- [Security model](#security-model)
- [CLI reference](#cli-reference)
- [Configuration](#configuration)
- [Environment](#environment)
- [QUIC protocol](#quic-protocol)
  - [Connection and envelope](#connection-and-envelope)
  - [system](#system-channel)
  - [lsp](#lsp-channel)
  - [terminal](#terminal-channel)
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
- Runtime requirements depend on the language servers you install and run:
  - `go` toolchain for installing `gopls`.
  - `Node.js` and `npm` for the optional Node-based servers (PHP, Bash, YAML, JSON, HTML, CSS, Markdown, Dockerfile, Vue, Svelte, GraphQL, Prisma, Vimscript and SQL). The six native servers (Go, TypeScript, Python/`ty`, Rust, clangd and LuaLS) do not need Node.js.
  - Network access for GitHub Releases (Rust, ty, clangd, LuaLS), the official TypeScript platform package and npm packages.

The daemon itself has no runtime dependency on Go or Node.js. Those toolchains are only invoked by the installer for the servers that need them.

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

After the service is installed, Homebrew upgrades are picked up automatically: the service definition records Homebrew's stable `opt` path and the agent re-execs itself when its executable is replaced. Services installed before v0.3.1 need one `foxeditor-agent service install` to adopt this behavior.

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

`start` runs the agent in the foreground on `127.0.0.1:58920` (QUIC/TLS). The `host` must remain a loopback address; `--host` and `--port` override values persisted in `agent.json`. No LAN listener or discovery endpoint exists.

```bash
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
- **Loopback only.** The listener binds only `127.0.0.1`, `::1` or `localhost`; a non-loopback `host` is rejected by validation. All connections still use QUIC/TLS 1.3 with token authentication; there is no plaintext loopback exception.
- **Local TLS identity.** The server certificate is a self-signed ECDSA certificate under `~/.foxeditor/tls/`. The token mutual proof is the trust anchor. This identity is retained across upgrades.
- **The token is powerful.** Possession allows interactive commands as the agent user through `terminal` and launches language servers through `lsp`. Terminal processes are not sandboxed. Treat the token like an SSH private key.
- **Rotation.** `foxeditor-agent token --rotate` writes a new token. A running agent watches `agent.json`, switches to the new token and closes connections authenticated with the previous token.
- **Feature switches.** `enable_lsp` and `enable_terminal` disable those channels; requests receive `feature_disabled`. `system` is always available. Language-server installation and management follow `enable_lsp`. Removed legacy fields such as `enable_fs`, `lan` and `mdns` are ignored.
- **Connection keepalive.** QUIC sends keepalive packets every 15 seconds with a 60-second idle timeout; connection loss triggers cleanup.

The agent exposes exactly one QUIC endpoint: `127.0.0.1:58920` by default, configurable only to another loopback address and port.

TLS identity:

- On first start the agent writes `~/.foxeditor/tls/server.crt` and `server.key` (ECDSA P-256, self-signed, 10 years, private key `0600`).
- The certificate SAN includes the host name, `localhost`, `127.0.0.1` and `::1`.
- Delete both files to rotate the identity; local clients rely on the token handshake, so no discovery metadata needs updating.

## CLI reference

```text
foxeditor-agent start [--host HOST] [--port PORT] [--auto-restart]
foxeditor-agent token [--rotate]
foxeditor-agent lsp list
foxeditor-agent lsp install <language>
foxeditor-agent lsp uninstall <language>
foxeditor-agent doctor [--json]
foxeditor-agent service install|restart|uninstall|status
foxeditor-agent version
foxeditor-agent help
```

| Command | Behavior |
| --- | --- |
| `start` | Runs the loopback QUIC endpoint in the foreground and handles `SIGINT`/`SIGTERM` gracefully. `--host` must be a loopback address. Explicit `--host` / `--port` values are persisted to `agent.json`, so a later `token` prints matching details. `--auto-restart` watches the executable and re-execs it when the file is replaced; service definitions enable this automatically. |
| `token` | Prints the loopback `Host`, `Port`, `Token` and import `URI`. Creates the config file on first use. |
| `token --rotate` | Generates and persists a new token. A running agent reloads it automatically and closes old connections. |
| `lsp list` | Shows each registered language, server binary, managed install state, final availability, source (`config`, `managed`, `path`) and resolved path. |
| `lsp install <language>` | Installs or updates a server. Progress is printed to stderr and the final path to stdout. |
| `lsp uninstall <language>` | Removes only files managed under `~/.foxeditor/lsp`; global installations on `PATH` are untouched. |
| `doctor` | Collects OS, architecture, hostname, shell, login PATH, toolchain versions and the status of all language servers. `--json` prints the same report as JSON. |
| `service` | Installs, restarts, removes or reports the launchd/systemd service. `restart` re-renders the definition from the current executable before restarting. |
| `version` | Prints agent version, commit and build date, injected with `-ldflags -X main.version=...` etc. |

`discover` and LAN/mDNS options are intentionally absent. The only import endpoint is the loopback URI printed by `token`:

```text
foxeditor://connect?host=127.0.0.1&port=58920&token=fxe_<64 hex characters>
```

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
  "token": "fxe_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
  "enable_lsp": true,
  "enable_terminal": true,
  "session_resume_seconds": 300,
  "lsp": {
    "go": {
      "command": "/opt/homebrew/bin/gopls",
      "args": ["-rpc.trace"],
      "env": {"GOFLAGS": "-mod=mod"}
    },
    "python": {
      "command": "/usr/local/bin/ty",
      "args": ["server"]
    }
  }
}
```

Field semantics:

| Field | Description |
| --- | --- |
| `host`, `port` | Local listener address. `host` must be a loopback address (`127.0.0.1`, `::1` or `localhost`); missing defaults are `127.0.0.1` and `58920`. |
| `token` | Access token. If missing, the agent generates one and writes it back. |
| `enable_lsp` | Enables the LSP channel, including language-server install/manage actions. Defaults to `true`. |
| `enable_terminal` | Enables the terminal channel. Defaults to `true`. |
| `session_resume_seconds` | How long detached terminal and LSP sessions are kept for reattachment. Default `300`; zero uses the default. |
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
- Legacy files may still contain `lan`, `mdns`, `enable_fs`, `enable_task`, `enable_installer`, `enable_forward` and `forward_allow_hosts`. They are ignored on load; the next explicit save (for example `token --rotate`) drops them. Non-loopback `host` values are still rejected with a validation error rather than rewritten.

## Environment

| Variable | Used by | Purpose |
| --- | --- | --- |
| `FOXEDITOR_HOME` | agent, CLI | Overrides `~/.foxeditor` for config, the local TLS identity and LSP installs (service logs remain under the service account's home). |
| `SHELL` | Shell discovery | Preferred login shell. Falls back to the account database and then `/bin/sh`. |
| `GITHUB_TOKEN` | LSP installer | Optional token for the GitHub Releases API when resolving tags. Download URLs themselves are public. |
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
- Endpoint: the configured loopback address, `127.0.0.1:58920` by default.
- Each client connection is one QUIC connection. The client opens the streams:
  - a control stream for token authentication, connection-level messages and events;
  - one session stream per terminal, LSP session or LSP install;
  - one RPC stream per stateless request.
- Each stream frame is a 4-byte big-endian length followed by a msgp-encoded `protocol.Message`. Authentication and control messages use msgp as well.
- `Message` fields include `type`, `flags`, `payloadFormat`, `id`, `channel`, `action`, `sessionId`, `language`, `workspaceRoot`, the response status (`ok`, `errorCode`, `errorMessage`), `seq` and `payload`. The client generates a UUID request `id`; responses echo `id`, `channel` and `action`.
- The outer frame, authentication, control messages and all channel payloads use msgp. Only the `system`, `lsp` and `terminal` channels exist and use typed payloads generated from `internal/protocol`; the JSON snippets in the tables below describe field names and semantics, not wire encoding. LSP `message` payloads and events remain raw JSON-RPC as required by LSP. There is no generic JSON request API.
- Successful responses set `ok`; failures set `ok: false` with `errorCode` and `errorMessage` in the response message and a typed `ErrorResponse` payload carrying the same code and message.
- Session-scoped events carry a monotonically increasing `seq`. The agent keeps a bounded replay buffer per logical session and replays events after a reconnect.
- Server-initiated events have no `id` and are correlated by `channel`, `action` and `sessionId`.
- Start and install requests may be followed immediately by events; clients should buffer by `sessionId` and must not assume the response arrives first.
- Requests on one session stream are handled in order; RPC streams run concurrently.
- After the connection is established the server sends `system` / `ready` on the control stream with `authenticated: true`, feature switches and host information. Token validation already happened in the QUIC authentication handshake.
- Limits: one message 160 MiB, LSP payload 128 MiB, LSP header block 64 KiB, terminal dimensions 1000 × 1000.
- Closing the QUIC connection detaches its logical sessions; PTYs and LSP processes (including install work) stay alive for the resume window before they are terminated.

### Session recovery

- Logical sessions (terminal, LSP and LSP install) are owned by the agent service rather than a QUIC connection.
- If the transport drops, the client automatically reconnects and sends `system` / `resume` with the last event sequence for each known session. Buffered events are replayed in order and already-seen sequence numbers are ignored.
- Terminal input requests carry a per-session input sequence. Retries after a reconnect reuse the same sequence, and the agent writes the bytes to the PTY at most once.
- Detached sessions remain for `session_resume_seconds` (default 300). After that, their PTYs, LSP processes, LSP install progress streams and replay buffers are terminated.
- Logical sessions do not survive an agent restart.
- An intentional server close, such as token rotation or server shutdown, closes the Session and invokes `OnClosed` instead of reconnecting.

### `system` channel

| Action | Payload | Result |
| --- | --- | --- |
| `auth`, `hello` | `{}` | Host metadata plus `authenticated: true`. |
| `info` | `{}` | Same host metadata. |
| `features` | `{}` | `{"ok": true, "features": {"system": true, "lsp": true, "terminal": true}}`. |
| `ping` | `{}` | Typed `PingResult` with `ok` and UTC `time`. |
| `runtime` | `{}` | Typed `RuntimeInfo` with the Agent process's memory, CPU, goroutine and child-session load. |
| `doctor` | `{}` | Typed `DoctorReport` with platform, shell, tools and language-server statuses. |
| `resume` | `{sessionId, lastSeq}` | Typed `SessionResumeResult` with `accepted`, sequence bounds, replayed count and missed count. |

Host metadata fields: `agentVersion`, `protocolVersion` (`"1.0"`), `hostname`, `os`, `arch`, `pid`, `startedAt`, `uptimeSeconds`, `features`. The token is never included.

`runtime` fields: `timestamp`, `pid`, `startedAt`, `uptimeSeconds`, `goVersion`, `processors`, `maxProcs`, `goroutines`, `garbageCollections`, `heapObjects`, `heapAllocBytes`, `heapInuseBytes`, `heapSysBytes`, `stackInuseBytes`, `sysBytes`, `peakRSSBytes`, `userCPUSeconds`, `systemCPUSeconds`, `activeConnections`, `languageServers` and `terminalSessions`. Byte counts use the Go runtime's process view; `peakRSSBytes` is the operating system's getrusage high-water mark. Clients poll this action for a live load display.

`system` / `ready` is emitted once per connection. It uses the same fields as `auth`.

### `lsp` channel

Each LSP session is an independent stdio process. Multiple workspaces and languages can run concurrently on one connection; a session is not shared between clients. The client remains responsible for the LSP `initialize` / `initialized` handshake and all LSP 3.17 semantics.

The native TypeScript server and `ty` advertise `diagnosticProvider`; clients should advertise `textDocument.diagnostic` and request `textDocument/diagnostic` after document changes (LSP 3.17 pull diagnostics). Servers that prefer push diagnostics continue to emit `textDocument/publishDiagnostics`. The bundled FoxEditor client supports both modes.

| Action | Envelope / payload | Result |
| --- | --- | --- |
| `start`, `open`, `spawn` | Top-level `language` (required), `workspaceRoot` (default home), optional/generated `sessionId`. Payload may provide fallback `language` / `workspaceRoot` / `sessionId`. | `{"ok": true, "sessionId", "language", "workspaceRoot", "command", "args", "source", "pid"}`. |
| `message`, `send`, `request`, `notify` | Envelope `sessionId`; `payload` is the **entire LSP JSON message** (no `Content-Length` header, no wrapper object). | `{"ok": true, "bytes": N}` after the frame is written to stdin. |
| `stop`, `close` | Envelope `sessionId`. | Sends `SIGTERM` to the process group, closes stdin, waits up to 2 seconds, then `SIGKILL`. Returns `{"ok": true, "sessionId", "stopped": true}`. |
| `list` | — | `{"ok": true, "sessions": [...]}` with `sessionId`, `language`, `workspaceRoot`, `command`, `pid`, `source`, `startedAt`. |
| `install` | Top-level `language` (required). Optional `sessionId` is echoed on progress events. | Blocks until the install finishes. Progress is streamed; the final response is `{"ok": true, "language", "binary", "path", "binaries"}`. |
| `uninstall` | Top-level `language` (required). | `{"ok": true, "language", "removed": true, "removedPaths": [...]}`. Only managed files are removed. |
| `languages`, `status` | `{}` | `{"ok": true, "languages": [...]}` with registry and install status. |

Language server lookup priority:

1. User configuration in `agent.json` (`lsp.<language>`).
2. `~/.foxeditor/lsp/bin/<binary>`.
3. The login Shell's full `PATH`.

TypeScript skips step 3: a global `tsc` may be an older compiler without the `--lsp` entry point, so its native server is resolved only from an explicit `lsp.typescript` configuration or a managed install.

At most 16 LSP processes may run concurrently on one QUIC connection.

Default arguments:

| Language | Binary | Default args |
| --- | --- | --- |
| `go` | `gopls` | none |
| `typescript` | `tsc` | `--lsp --stdio` |
| `php` | `intelephense` | `--stdio` |
| `python` | `ty` | `server` |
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
- Client→server LSP messages are accepted into a per-session ordered outbound queue and acknowledged after enqueue; a dedicated writer serializes the stdin writes. A busy language server therefore cannot block the request stream, and `$/cancelRequest` is handled by a priority lane. Cancellation removes a matching request that has not been written yet.
- LSP stdout events are written by a per-session ordered delivery worker without holding the session lock during network I/O. Retained events are replayed from the client's `last_seq` after reconnect; if the replay buffer falls behind, the stream is detached so the client can resume with explicit gap information.
- Requests affecting a session are processed in arrival order when `sessionId` is supplied in the envelope, so `start` → `message` → `stop` can be sent without waiting for intermediate responses in normal use; waiting for the `start` response before sending `initialize` is still recommended.

Field example (not wire encoding; control requests are typed msgp and the message payload stays raw JSON-RPC):

```text
id=4fe3... channel=lsp action=start sessionId=go-1 language=go workspaceRoot=/Users/me/project payload={}
id=1a77... channel=lsp action=message sessionId=go-1 payload={"jsonrpc":"2.0","id":1,"method":"initialize","params":{"processId":null,"rootUri":"file:///Users/me/project","capabilities":{}}}
```

#### Language-server installation

Installation and management are actions on the LSP channel (the former separate `installer` channel has been removed). `list` remains the running-LSP-session query; use `languages` (or `status`) for the registry.

| Action | Envelope / payload | Result |
| --- | --- | --- |
| `install` | Top-level `language` (required). Optional `sessionId` is echoed on progress events. | Blocks until the install finishes. Progress is streamed; the final response is `{"ok": true, "language", "binary", "path", "binaries"}`. |
| `uninstall` | Top-level `language` (required). | `{"ok": true, "language", "removed": true, "removedPaths": [...]}`. Only managed files are removed. |
| `languages`, `status` | `{}` | `{"ok": true, "languages": [...]}`. Each entry includes `language`, `aliases`, `name`, `description`, `binary`, `method`, `installed` (managed install present), `available` (resolved through the normal lookup order), `source`, `path`, `defaultArgs`, `requirements`, `repo`. |

Progress events use channel `lsp`, action `progress`, with typed fields `ok`, `language`, `percent`, `status`, `done` and `error` (for example `language: "typescript"`, `percent: 76`, `status: "Extracting @typescript/typescript-darwin-arm64"`).

`done` is true on the final success or failure event. A failed event also has `"error": "..."`; the request itself still finishes with an `ok: false` error payload. Percentages are monotonic; log-style statuses can repeat the same percentage. Downloads report real byte progress when `Content-Length` is available. Installations of the same language are serialized across the daemon; unrelated languages can run concurrently.

Installation details:

- **Go (`gopls`)**: runs `go install golang.org/x/tools/gopls@latest` with `GOBIN=~/.foxeditor/lsp/bin`.
- **TypeScript / JavaScript**: downloads the official platform package (for example `@typescript/typescript-darwin-arm64@7.1.2`) from the npm registry, verifies its sha512 integrity value, extracts it into `lsp/servers/typescript`, and writes the `lsp/bin/tsc` wrapper. The server is the native TypeScript binary launched as `tsc --lsp --stdio`; npm and Node.js are never executed. The version and platform packages are pinned in the registry so an npm "latest" tag cannot silently select a compiler without an LSP.
- **PHP**: isolated `npm install` of `intelephense@1.18.5` under `lsp/npm/php`, then an `lsp/bin/intelephense` wrapper.
- **Python (`ty`)**: downloads the official Astral `ty-<triple>` archive for `darwin/arm64`, `darwin/amd64`, `linux/amd64` or `linux/arm64`, extracts the complete distribution into `lsp/servers/python`, and writes the `lsp/bin/ty` wrapper. The server is launched as `ty server` (stdio).
- **Other npm servers**: Bash, YAML, JSON, HTML, CSS, Markdown, Dockerfile, Vue, Svelte, GraphQL, Prisma, Vimscript and SQL use the isolated npm pipeline under `lsp/npm/<language>` with exact package versions pinned in the registry. JSON, HTML, CSS and Markdown share `vscode-langservers-extracted@4.10.0`.
- **SQL**: also installs `vscode-languageserver-protocol@3.17.5`, the last release whose package exports still allow `sql-language-server@1.7.1` to load.
- **Rust**: downloads the official `rust-analyzer-<triple>.gz` (or `.zip`) from the latest GitHub release for `darwin/arm64`, `darwin/amd64`, `linux/amd64` or `linux/arm64`; `.gz` is unpacked directly into `lsp/bin`.
- **Lua**: resolves the latest LuaLS release, downloads the platform archive (`darwin-arm64`, `darwin-x64`, `linux-x64`, `linux-arm64`), extracts the complete distribution into `lsp/servers/lua`, and writes a wrapper to the real binary. Adjacent runtime files are preserved.
- **C/C++ (`clangd`)**: downloads the official clangd archive into `lsp/servers/cpp` (keeping its resource directory) and writes `lsp/bin/clangd`. The current macOS archive is a universal x86_64/arm64 binary, so Apple Silicon uses it directly. The Linux archive is x86_64 only; Linux arm64 uses an existing `clangd` or tries `apt-get`, `dnf`, `yum` or `pacman` (with `sudo -n` when not root). Errors explain the required tool or package.

Managed layout:

```text
~/.foxeditor/lsp/
├── bin/       # generated wrappers and directly installed binaries
├── npm/       # isolated npm prefixes for Node-based language servers
├── servers/   # extracted native distributions (TypeScript, ty, clangd, LuaLS, rust zip)
└── tmp/       # download and staging workspace
```

Release downloads are limited to 1 GiB per asset; extraction limits are 2 GiB and 100,000 entries. Archive paths are protected against zip-slip/tar-slip and symlink/hardlink traversal. Native packages and release archives are staged first so a failed update does not destroy the previous installation. TypeScript platform packages are verified against the npm registry's sha512 integrity value before extraction.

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

## Go Mobile client SDK

The public `agent/` package is a Go client for the local agent, designed for binding with Go Mobile. `make client` builds it into `dist/FoxEditorAgent.xcframework` with iOS device, iOS simulator and macOS slices. The SDK handles loopback QUIC/TLS with mutual token authentication, request/response correlation, ordered event dispatch, automatic reconnect/session resume and a bounded event queue. It exposes the `system`, `lsp` and `terminal` channels, including language-server install/manage through LSP.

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

SDK surface relevant to the App:

- Client: `connectLocal(port:handler:)`, `setConnectTimeoutMilliseconds`. There is no discovery API and no remote endpoint connect API.
- System: `host()`, `info()`, `features()`, `ping()`, `runtime()`, `doctor()`.
- LSP: `startLSP`, `sendLSPMessage`, `stopLSP`, `listLSP`; language-server management keeps the public names `installLanguage`, `uninstallLanguage`, `listInstallerLanguages` and routes them through the LSP channel (`install`, `uninstall`, `languages`).
- Terminal: `createTerminal`, `sendTerminalInput`, `sendTerminalText`, `resizeTerminal`, `closeTerminal`, `listTerminals`.
- Events: `channel` is `system`, `lsp` or `terminal`; LSP install progress uses channel `lsp`, action `progress`, with `percent`, `status`, `done` and `errorMessage`. `droppedEvents`/`droppedBytes` report events lost from the SDK's bounded queue.
- Feature set fields: `system`, `lsp`, `terminal`. FS, task, forward, installer-channel and discovery APIs/types are intentionally absent.

- Network calls block the calling thread, so call them off the main thread. Event callbacks run on a background goroutine and are serialized; dispatch UI work to the main queue. Callbacks may call `Session` methods, including `close()`.
- `OnClosed` is only for unexpected disconnects; an explicit `session.close()` does not call it. A session is single-use; a `Client` can create multiple sessions.
- Typed methods bridge protocol failures to `NSError` whose message is `"<code>: <message>"`. The stable code is the prefix before the first `": "`; parse it when the app needs the exact code without depending on the full message.
- Enable the `com.apple.security.network.client` entitlement for a sandboxed macOS app that connects to the loopback agent.

The full Swift API, error handling, callback rules and platform notes are in the [Go Mobile client SDK guide](docs/client.md). Package setup is covered in the [Swift Package guide](docs/swift-package.md).

## Error code reference

Every protocol failure returns an error object with a stable, machine-readable `error.code` and a human-readable **English** `error.message`. An operation may add a more specific English detail while keeping the same code. The single source of truth is `internal/protocol/errors.go`; its default mapping is mirrored below.

```json
{"ok": false, "error": {"code": "invalid_request", "message": "The request is invalid."}}
```

| Code | Category | Default English message |
| --- | --- | --- |
| `canceled` | protocol | The request was canceled. |
| `closed` | session | The relevant manager or pool is closed. |
| `download_failed` | installer | The download failed. |
| `feature_disabled` | protocol | This feature is disabled in the agent configuration. |
| `install_failed` | installer | The language server installation failed. |
| `internal` | protocol | The agent encountered an internal error. |
| `invalid_language` | lsp | The requested language is not supported. |
| `invalid_request` | protocol | The request is invalid. |
| `lsp_error` | lsp | The language server reported an error. |
| `missing_toolchain` | installer | A required build or package tool is not installed. |
| `not_found` | session | The requested resource was not found. |
| `not_installed` | installer | The language server is not installed in the managed directory. |
| `pool_limit_reached` | lsp | The maximum number of LSP processes for this connection has been reached. |
| `rate_limited` | auth | Too many failed authentication attempts. Try again later. |
| `resize_failed` | terminal | The terminal could not be resized. |
| `resource_exhausted` | session | A connection resource limit has been reached. |
| `server_not_found` | lsp | The language server executable was not found. |
| `session_exists` | session | A session with this id already exists. |
| `session_not_found` | session | No session exists with this id. |
| `start_failed` | session | The process could not be started. |
| `unauthorized` | auth | Missing or invalid Bearer token. |
| `unsafe_archive` | installer | The archive contains an unsafe path or link. |
| `unsupported_action` | protocol | The requested action is not supported by this channel. |
| `unsupported_channel` | protocol | The requested channel is not supported. |
| `unsupported_target` | installer | The current OS/architecture is not supported by this operation. |
| `write_failed` | session | Data could not be written to the process. |

Error codes are also used by channel error events (for example `lsp_error`). In Go, `protocol.ErrorCodeSpecs()` returns this table and `protocol.DefaultErrorMessage(code)` resolves a code. Unknown codes fall back to `An unknown error occurred.`

## Language server registry

| Language | Server | Install method | Notes |
| --- | --- | --- | --- |
| `go` | `gopls` | `go install` | Requires Go. `GOBIN` points at `~/.foxeditor/lsp/bin`. |
| `typescript` | `tsc` (native TypeScript 7 LSP) | Official npm platform package, downloaded as a tarball | Pinned to an exact TypeScript release; no npm or Node.js is executed. Launched with `--lsp --stdio`. PATH lookup is disabled; install it or configure `lsp.typescript`. Requires a client that supports LSP 3.17 pull diagnostics (`textDocument/diagnostic`). |
| `php` | `intelephense` | npm, isolated prefix | Pinned to `intelephense@1.18.5`. Default arg `--stdio`. Requires Node.js/npm. |
| `python` | `ty` | GitHub Releases | Astral's native type checker and language server. Default subcommand `server`. |
| `rust` | `rust-analyzer` | GitHub Releases | Official per-OS/arch archives. |
| `cpp` | `clangd` | GitHub Releases | The macOS archive is a universal binary; Linux arm64 uses a system clangd. |
| `lua` | `lua-language-server` | GitHub Releases | Full LuaLS distribution is preserved. |
| `bash` | `bash-language-server` | npm, isolated prefix | Pinned to `bash-language-server@5.8.1`. Default arg `start`. Requires Node.js/npm. |
| `yaml` | `yaml-language-server` | npm, isolated prefix | Pinned to `yaml-language-server@2.0.0`. Default arg `--stdio`. Requires Node.js/npm. |
| `json` | `vscode-json-language-server` | npm, isolated prefix | Package `vscode-langservers-extracted@4.10.0`. Default arg `--stdio`. Requires Node.js/npm. |
| `html` | `vscode-html-language-server` | npm, isolated prefix | Package `vscode-langservers-extracted@4.10.0`. Default arg `--stdio`. Requires Node.js/npm. |
| `css` | `vscode-css-language-server` | npm, isolated prefix | Package `vscode-langservers-extracted@4.10.0`. Default arg `--stdio`. Requires Node.js/npm. |
| `markdown` | `vscode-markdown-language-server` | npm, isolated prefix | Package `vscode-langservers-extracted@4.10.0`. Default arg `--stdio`. Requires Node.js/npm. |
| `dockerfile` | `docker-langserver` | npm, isolated prefix | Package `dockerfile-language-server-nodejs@0.15.0`. Default arg `--stdio`. Requires Node.js/npm. |
| `vue` | `vue-language-server` | npm, isolated prefix | Package `@vue/language-server@3.4.5`. Default arg `--stdio`. Requires Node.js/npm. |
| `svelte` | `svelteserver` | npm, isolated prefix | Package `svelte-language-server@0.19.3`. Default arg `--stdio`. Requires Node.js/npm. |
| `graphql` | `graphql-lsp` | npm, isolated prefix | Package `graphql-language-service-cli@5.0.0`. Default args `server -m stream`. Requires Node.js/npm. |
| `prisma` | `prisma-language-server` | npm, isolated prefix | Package `@prisma/language-server@31.13.0`. Default arg `--stdio`. Requires Node.js/npm. |
| `vim` | `vim-language-server` | npm, isolated prefix | Pinned to `vim-language-server@2.3.1`. Default arg `--stdio`. Requires Node.js/npm. |
| `sql` | `sql-language-server` | npm, isolated prefix | Pins `sql-language-server@1.7.1` plus `vscode-languageserver-protocol@3.17.5`. Default args `up --method stdio`. Requires Node.js/npm. |

The registry has two tiers. The six native core servers (Go, TypeScript, Python/`ty`, Rust, clangd and LuaLS) ship as standalone executables and need no Node.js. The optional Node-based servers use isolated npm prefixes and require Node.js/npm at install and run time. Every entry speaks LSP 3.17 over stdio.

The Node-based package versions are pinned to current stable releases. Use Node.js 22.18 or newer for the complete set; `graphql-language-service-cli@5.0.0` has the highest engine floor. Any language can be overridden under `lsp.<language>` in `agent.json`.

The `languages` action is the only source of truth for clients. Each entry carries the canonical `language` identifier and every accepted `aliases` value, so an App can map its editor language identifiers without hardcoding a language table. Adding or removing a language on the Agent does not require an App release.

The installer is self-contained: release lookup, download, safe extraction, wrapper creation and managed-state listing. GitHub Release integrity relies on HTTPS; TypeScript platform packages are additionally verified against npm's sha512 integrity value. `doctor` reports each server's final source and path.

## System service

### macOS

```bash
foxeditor-agent service install
foxeditor-agent service restart
foxeditor-agent service status
foxeditor-agent service uninstall
```

- Install path: `~/Library/LaunchAgents/app.foxterm.foxeditor.agent.plist`.
- Label: `app.foxterm.foxeditor.agent`.
- ProgramArguments: `<stable agent path> start --auto-restart`.
- `RunAtLoad` and `KeepAlive` are enabled; `ProcessType` is `Background`.
- Logs: `~/.foxeditor/logs/agent.out.log` and `~/.foxeditor/logs/agent.err.log`.
- Run the command as the desktop user. The CLI refuses root/sudo because a root-owned LaunchAgent and config directory would break the user-scoped service.
- Homebrew installs record the stable `opt` symlink, for example `/opt/homebrew/opt/foxeditor-agent/bin/foxeditor-agent`, instead of the versioned Cellar path.
- Install writes the plist, runs `launchctl bootout` (ignoring “not loaded”), then `launchctl bootstrap gui/<uid> <plist>` with one retry.
- Restart rewrites the plist from the current executable and bootstraps it again, so it also migrates an older versioned path.
- Uninstall boots out the job and removes the plist; logs are retained.
- Installing or uninstalling also unloads the pre-release `app.foxterm.agent` label and removes its plist, so an upgraded machine cannot run two agents.
- Status checks the plist and `launchctl print gui/<uid>/app.foxterm.foxeditor.agent`.

### Linux

```bash
foxeditor-agent service install
foxeditor-agent service restart
foxeditor-agent service status
foxeditor-agent service uninstall
```

- Unit path: `/etc/systemd/system/foxeditor-agent.service`.
- Documentation: `https://github.com/foxterm/foxeditor-agent`.
- `service install`, `service restart` and `service uninstall` automatically re-execute themselves through `sudo` using the binary's absolute path. If you invoke `sudo` manually, pass the absolute path (`sudo "$(command -v foxeditor-agent)" service install`), because `sudo` resets `PATH` and may not see a user-local install under `~/.foxeditor/bin`.
- The elevated service runs as `SUDO_USER` with that user's home and primary group. If invoked directly as root, it runs as root — avoid that unless you intend it. The one-line installer's `--service` mode already uses the absolute path.
- `Environment="HOME=<target home>"` ensures `~/.foxeditor/agent.json` is the correct user's configuration.
- Homebrew installs record the stable `opt` symlink instead of the versioned Cellar path.
- ExecStart: `<stable agent path> start --auto-restart`; `Restart=on-failure`; `RestartSec=3`; `LimitNOFILE=65536`.
- Install writes the unit, runs `systemctl daemon-reload`, enables it, then runs `systemctl restart foxeditor-agent.service`; a failure rolls back the unit file.
- Uninstall runs `systemctl disable --now`, removes the unit, reloads systemd and resets failed state. It is idempotent.
- Status checks the unit file and `systemctl is-active`.

The systemd unit is generated with escaping for spaces, quotes, `%` specifiers and `$` expansion in paths. Homebrew and installer installations record stable paths. A service installed from a manually copied binary depends on that binary remaining at the recorded path; move it to a stable location before installing the service.

### Upgrades and automatic restart

Service definitions invoke `start --auto-restart`. The agent periodically checks its executable; when a package manager replaces it, the server shuts down and the process re-execs the new binary in place. The endpoint returns on the configured address after the new process starts. Active connections, LSP sessions and terminal sessions are dropped, while configuration and installed language servers are preserved.

- Homebrew: `brew upgrade` replaces the target behind the stable `opt` symlink; the running service notices the replacement and restarts onto the new release without a manual `service install`.
- One-line installer and custom installs: the service records the stable `~/.foxeditor/bin/foxeditor-agent` or the chosen `--prefix`.
- Manual: `foxeditor-agent service restart` re-renders the service definition from the current executable and restarts it.
- Migration: services created before v0.3.1 recorded a versioned Cellar path and did not enable the watcher. Run `foxeditor-agent service install` once after upgrading; later upgrades restart automatically.
- The service manager also restarts the process after a crash: macOS `KeepAlive`, Linux `Restart=on-failure`.

## Stopping and uninstalling

There is no `service stop` subcommand. Use `foxeditor-agent service restart` to restart the installed service, the platform service manager for a temporary stop, or `service uninstall` to stop the agent and remove its auto-start registration. Remove the service before uninstalling the binary; otherwise launchd/systemd keeps trying to start an executable that no longer exists.

### Restart

```bash
foxeditor-agent service restart
foxeditor-agent service status
```

Restart re-renders the service definition from the current executable, restarts it and is the simplest way to apply a manually replaced binary or changed host/port configuration. Linux requests `sudo` automatically.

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

This removes `agent.json` (including the access token), `tls/` (local TLS identity), managed language servers under `lsp/`, logs when present, and, for script installs using the default prefix, `bin/`. Homebrew does not manage these files. Without this step, a later installation keeps the existing token and language servers. Linux journal history is not removed by this command.

On macOS, FoxEditor may still keep the saved agent token in the login Keychain; removing the agent does not remove that item. Delete it in Keychain Access if you want to clear it. `brew untap foxterm/tap` removes the Homebrew tap when it is no longer needed.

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

- Config generation, secure permissions, loopback validation, legacy remote-field migration, defaults for partial files and token rotation.
- Error-code catalog completeness, deterministic ordering and English default messages.
- LSP `Content-Length` parsing, malformed headers, process pooling through a fake LSP test binary, resolver priority (config → managed → login PATH), archive extraction safety and installer metadata.
- PTY I/O, resize, close behavior and exit codes.
- Local TLS identity generation, mutual token handshake, wrong-token rejection and QUIC stream isolation.
- QUIC authentication, terminal streaming, LSP framing round-trip via `/bin/cat`, LSP install/list actions, feature switches, removed/unknown channels and graceful shutdown.
- Session attach/detach/replay/reaper behavior, terminal input sequencing, bounded event queue loss accounting and callback reentrancy.
- Go Mobile client integration: loopback connections, typed system/LSP/terminal methods, ordered events, unexpected disconnects, callback reentrancy and request timeouts.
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
├── internal/protocol/message.go    # msgp channel payload types
├── internal/protocol/envelope.go   # msgp wire envelope and helper types
├── internal/protocol/errors.go     # centralized error codes, categories and English defaults
├── internal/protocol/message_gen.go
├── internal/protocol/envelope_test.go
├── internal/protocol/errors_test.go
├── internal/shellenv/shellenv.go   # login shell / PATH discovery and environment helpers
├── internal/shellenv/shellenv_test.go
├── internal/lsp/pool.go            # LSP stdio process pool, Content-Length codec, resolver
├── internal/lsp/installer.go       # language registry, download/extract/install/uninstall
├── internal/lsp/doctor.go          # environment diagnostics
├── internal/lsp/pool_test.go
├── internal/lsp/installer_test.go
├── internal/terminal/pty_mgr.go    # PTY sessions and window resize
├── internal/terminal/pty_mgr_test.go
├── internal/service/daemon.go      # launchd/systemd service management
├── internal/service/daemon_test.go
├── internal/server/server.go       # QUIC service, stream lifecycle, event routing and connection resources
├── internal/server/handlers.go     # channel handlers
├── internal/server/sessions.go     # logical sessions, resume/replay and reaper
├── internal/server/server_test.go
├── internal/server/sessions_test.go
├── internal/tlsidentity/identity.go # self-signed local TLS identity and fingerprint
├── internal/tlsidentity/identity_test.go
├── internal/transport/transport.go # QUIC/TLS/token framing
├── internal/auth/auth.go           # token proof computation
├── Makefile
├── Package.swift                   # Swift Package Manager manifest (checked-in XCFramework binary target)
├── dist/FoxEditorAgent.xcframework  # checked-in SwiftPM binary target (rebuilt with make client)
├── go.mod
├── go.sum
├── README.md
├── README.zh-CN.md
└── .gitignore
```


`internal/transport` owns QUIC/TLS/token framing, `internal/auth` owns proof computation, `internal/tlsidentity` manages the local certificate, and `internal/server` owns connection resources, event routing and channel dispatch. `agent/` and `mobilebuild/` provide the Go Mobile client.

## Troubleshooting

- **`server_not_found` for a language**: run `foxeditor-agent doctor`, then `foxeditor-agent lsp install <language>`. Verify the server appears with `source=managed` or `source=path` in `lsp list`.
- **Tools not found when launched as a service**: verify the login Shell PATH with `doctor`. nvm, Homebrew, asdf, mise and similar PATH entries usually live in interactive startup files; the agent loads them through `-ilc`. Check the `Shell error` field if the query fails.
- **Language server uses the wrong binary**: user `lsp` overrides take priority; inspect `source` in the start result. Remove or correct the override, or provide explicit `args`.
- **Authentication failures / rate limit**: five consecutive failures lock the loopback peer for 60 seconds. The limiter uses the QUIC peer address, not proxy headers.
- **Port already in use**: another agent instance may be listening on 58920. Stop it, or start this agent with `--port` and update the App's local port.
- **Legacy `agent.json` contains LAN/FS/task fields**: those fields are ignored and removed on the next explicit save; the loopback listener is still the only endpoint.
- **macOS service fails to start**: run `foxeditor-agent service install` without `sudo`, make sure you are logged into the GUI session, and inspect `~/.foxeditor/logs/agent.err.log`.
- **Linux service fails to start**: run `sudo journalctl -u foxeditor-agent -n 100 --no-pager`; make sure the binary path in the unit still exists and the invoking user has access to it.
- **`sudo foxeditor-agent` says command not found**: `sudo` resets `PATH`. Run `foxeditor-agent service install` (it re-executes itself with sudo using the absolute path) or run `sudo "$(command -v foxeditor-agent)" service install`.
- **clangd on Linux arm64**: official upstream Linux archives are x86_64-only. Install `clangd` with your package manager; `lsp install cpp` detects and wraps the available binary. macOS arm64 uses the official universal archive.
- **Token rotated while the agent is running**: the agent reloads the new token from `agent.json` and closes sessions authenticated with the old token. Existing client Sessions receive `OnClosed` (they do not reconnect with an invalidated token); create a new Session with the new token.

## License

MIT License. See [LICENSE](LICENSE).
