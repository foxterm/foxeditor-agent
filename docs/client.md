# Go Mobile Client SDK

**English** | [简体中文](client.zh-CN.md) | [Project README](../README.md)

The repository includes a Go client SDK at
`github.com/foxterm/foxeditor-agent/agent`. The package is written for
[Go Mobile](https://pkg.go.dev/golang.org/x/mobile) and is bound with
`gomobile bind` into a single XCFramework for iOS, iOS Simulator and macOS.

The SDK handles the protocol details so the app does not have to:

- mDNS/DNS-SD LAN discovery with SRV/TXT resolution;
- QUIC/TLS 1.3 connections, mutual token challenge-response and optional certificate pinning;
- one QUIC connection per client with per-session and RPC streams;
- request/response correlation and configurable request timeouts;
- ordered delivery of server-initiated events on a background dispatcher;
- typed methods for `system`, `fs`, `lsp`, `installer`, `terminal` and `task`.

The Go API is documented with comments in `agent/`. This guide covers building
the framework, the generated Swift API, and the integration details that are
specific to macOS and iOS.

For adding the prebuilt framework to an Xcode app or another Swift Package, see
the [Swift Package guide](swift-package.md).

## Requirements

- macOS with a **full Xcode installation**. The iPhoneOS, iPhoneSimulator and
  macOS SDKs are required. The build script can select
  `/Applications/Xcode.app/Contents/Developer` automatically when
  `xcode-select` points at CommandLineTools.
- Go **1.26 or newer** for `mobilebuild/` and the repository root module.
- `gomobile` and `gobind` built from the `golang.org/x/mobile` version pinned in
  `mobilebuild/go.mod`. The build script rejects mismatched tool versions.
- Deployment targets: **iOS 14.0+** and **macOS 14.0+** by default. The build
  script applies these minimums and `Package.swift` declares the same platforms.

## Building the XCFramework

Install the matching Go Mobile tools once per Go installation:

```bash
make client-tools
```

Then build the default macOS + iOS device + iOS simulator framework:

```bash
make client
```

The output is:

```text
dist/FoxEditorAgent.xcframework
```

The generated framework is committed under `dist/`, so SwiftPM consumers can
use the package without running this macOS-only build. Rebuild and commit it
after changing the Go client.

`make` passes the configured Go executable and output path to
`scripts/build-client.sh`. The script:

1. Selects the Go toolchain required by `mobilebuild`.
2. Adds `GOBIN` (or `GOPATH/bin`) to `PATH` so `gomobile` can find `gobind`.
3. Verifies that `gomobile` and `gobind` were built from the pinned
   `golang.org/x/mobile` version.
4. Selects a full Xcode developer directory and checks the three SDKs.
5. Builds into a temporary directory and only then replaces the output, so a
   failed build does not leave a partially written framework. It also fails if
   gobind reports that an exported method or field was skipped.
6. Applies the minimum deployment targets (iOS 14.0 and macOS 14.0 by default).

The bind step also strips symbol tables and debug information (`-s -w`), trims
build paths, and removes deprecated embedded Bitcode from the generated cgo
objects. This roughly halves the XCFramework size without changing the exported
API.

The framework contains three slices:

| Slice | Architectures |
| --- | --- |
| `ios-arm64` | arm64 (device) |
| `ios-arm64_x86_64-simulator` | arm64 and x86_64 (simulator) |
| `macos-arm64_x86_64` | arm64 and x86_64 (macOS) |

Supported environment variables:

| Variable | Default | Purpose |
| --- | --- | --- |
| `GO` | `go` | Go executable used for the build. |
| `FOXEDITOR_CLIENT_TARGETS` | `ios,iossimulator,macos` | `gomobile -target` value. |
| `FOXEDITOR_CLIENT_OUTPUT` | `dist/FoxEditorAgent.xcframework` | Output path; must end in `.xcframework`. |
| `FOXEDITOR_CLIENT_PREFIX` | `FoxEditor` | `gomobile -prefix` value; changes the generated Swift names. |
| `FOXEDITOR_CLIENT_IOS_VERSION` | `14.0` | `gomobile -iosversion` minimum deployment target. |
| `FOXEDITOR_CLIENT_MACOS_VERSION` | `14.0` | `gomobile -macosversion` minimum deployment target. |
| `FOXEDITOR_CLIENT_VERBOSE` | unset | Set to `1` to pass `-v` to `gomobile bind`. |

If you change either minimum version, update the platforms in `Package.swift`
to match.

Examples:

```bash
# macOS only
FOXEDITOR_CLIENT_TARGETS=macos make client

# Keep the default output path with a different framework prefix
FOXEDITOR_CLIENT_PREFIX=MyEditor make client
```

Changing the prefix changes all generated class names. The names in this guide
assume the default prefix `FoxEditor` and the Go package name `agent`.

The generated XCFramework is a static library. Add it to the Xcode target under
**Frameworks, Libraries, and Embedded Content** and choose **Do Not Embed**.
No bridging header is required. Import it from Swift with:

```swift
import FoxEditorAgent
```

The XCFramework build is local and macOS-only; it is not part of the Linux CI
workflow.

### Swift Package Manager

For the complete integration guide — Xcode steps, local and Git dependencies,
supported destinations, version pinning, updates and troubleshooting — see the
[Swift Package guide](swift-package.md).

The repository root contains a `Package.swift` that exposes the framework as the
`FoxEditorAgent` library product. Its binary target points at the checked-in
`dist/FoxEditorAgent.xcframework`, so the package resolves from a fresh
checkout without building the framework.

In a consuming `Package.swift`, add the local package and product:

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

Adjust the relative path for the consuming checkout, or reference this
repository as a Git dependency. The package identity is `foxeditor-agent` (the
repository directory name) and the product is `FoxEditorAgent`. Then use
`import FoxEditorAgent` as usual.

The consumer target must support at least iOS 14.0 or macOS 14.0, matching the
manifest. The manifest requires the Swift 6.0 tools (Xcode 16 or newer). In
Xcode, add the package with **File > Add Package Dependencies...** for a Git
URL or **Add Local...** for a checkout, then link the `FoxEditorAgent` product.
The prebuilt framework covers iOS device, iOS Simulator and macOS; Mac
Catalyst, tvOS, watchOS and visionOS are not included. Do not add the
XCFramework manually at the same time.

The XCFramework is checked in under `dist/FoxEditorAgent.xcframework`. A fresh
clone therefore resolves the package directly; no release asset or local build
is required. After changing the Go client, run `make client` and commit the
updated framework.

## Swift API shape

Go Mobile adds the Go package name to the prefix. With the default settings:

| Go symbol | Swift symbol |
| --- | --- |
| package `agent` + prefix `FoxEditor` | module and class prefix `FoxEditorAgent` |
| `Client` | `FoxEditorAgentClient` |
| `NewClient` | `FoxEditorAgentNewClient` and the `FoxEditorAgentClient` initializer |
| `Session` | `FoxEditorAgentSession` |
| `EventHandler` | class `FoxEditorAgentEventHandler` and protocol `FoxEditorAgentEventHandlerProtocol` |
| `Event` | `FoxEditorAgentEvent` |
| `StringList` | `FoxEditorAgentStringList` |
| `Environment` | `FoxEditorAgentEnvironment` |
| `TaskOptions` | `FoxEditorAgentTaskOptions` |
| `TerminalOptions` | `FoxEditorAgentTerminalOptions` |

A Swift handler class must subclass `NSObject` and conform to
`FoxEditorAgentEventHandlerProtocol`:

```swift
final class AgentEvents: NSObject, FoxEditorAgentEventHandlerProtocol {
    func onEvent(_ event: FoxEditorAgentEvent?) {
        // Server-initiated event.
    }

    func onClosed(_ reason: String?) {
        // Unexpected connection loss.
    }
}
```

Important Swift-specific details from the generated interface:

- `FoxEditorAgentNewClient(token)` and `FoxEditorAgentClient(token)` are
  optional because Go pointers are nullable. Both the top-level function and
  the failable initializer are supported.
- String, pointer and `Data` parameters are optional in Swift; passing a
  non-optional value works.
- Methods that return a nullable object and a Go error are imported as
  `throws` methods returning a **non-optional** result. For example,
  `try client.connectLocal(58920, handler: events)` returns
  `FoxEditorAgentSession`.
- `Session.Close` is `try session.close()`. `Session.IsClosed` is a method in
  Swift: `session.isClosed()`.
- `Event.ChangeAt` is imported as `event.change(at:)`; `Event.ChangeCount` is
  `event.changeCount()`.
- The diagnostics method is `try session.doctor()` and returns a typed
  `FoxEditorAgentDoctorReport` (`generatedAt`, platform fields, shell details,
  and `toolCount()`/`toolAt(_:)` and `lspCount()`/`lspAt(_:)` collections).
- Go slices and maps are not exposed. Collection results expose `count()` and
  `at(_:)`; list arguments are built with `FoxEditorAgentStringList`.

## Quick start

Call client and session methods from a background queue: they block the calling
thread while the request is in flight. Event callbacks run on a background
dispatcher thread, so UI updates must be dispatched to the main queue.

```swift
import Foundation
import FoxEditorAgent

final class AgentEvents: NSObject, FoxEditorAgentEventHandlerProtocol {
    private let lock = NSLock()
    private var output = Data()
    let taskFinished = DispatchSemaphore(value: 0)

    func onEvent(_ event: FoxEditorAgentEvent?) {
        guard let event = event else { return }
        guard event.channel == "task", event.sessionID == "build-1" else { return }

        if event.action == "output", let chunk = event.data {
            lock.lock()
            output.append(chunk)
            lock.unlock()
        } else if event.action == "exit" {
            taskFinished.signal()
        }
    }

    func onClosed(_ reason: String?) {
        // Unexpected disconnect; log or display the reason.
    }

    func text() -> String {
        lock.lock()
        defer { lock.unlock() }
        return String(data: output, encoding: .utf8) ?? ""
    }
}

func runBuild(token: String, workspace: String) throws {
    guard let client = FoxEditorAgentNewClient(token) else { return }
    let events = AgentEvents()
    let session = try client.connectLocal(58920, handler: events)
    defer { try? session.close() }

    print("agent \(session.host()?.agentVersion ?? "unknown")")

    let files = try session.listFiles(workspace, path: ".", includeIgnored: false)
    for index in 0..<files.count() {
        guard let entry = files.at(index) else { continue }
        print(entry.isDir ? "dir  \(entry.name)" : "file \(entry.name)")
    }

    // Supplying args selects direct execution. Leave args nil to run through
    // the shell with -lc.
    let args = FoxEditorAgentStringList()
    args.add("build")
    args.add("./...")

    let options = FoxEditorAgentTaskOptions()
    options.workspaceRoot = workspace
    options.sessionID = "build-1" // Correlates task events, including early output.
    options.command = "/usr/local/bin/go"
    options.args = args

    let task = try session.runTask(options)
    print("started pid \(task.pid)")

    if events.taskFinished.wait(timeout: .now() + 120) == .timedOut {
        throw NSError(
            domain: "FoxEditorAgentExample",
            code: 1,
            userInfo: [NSLocalizedDescriptionKey: "The task did not finish in time."]
        )
    }
    print(events.text())
}
```

The initial `system/ready` event is consumed by `connectLocal`/`connect`; the
host metadata is available from `session.host()`. The session's event handler
starts receiving later events after the connection is ready.

## Discovery and TLS

For a complete remote-development workflow, including opening remote folders
and reading, writing and watching files, see the
[Remote development section](swift-package.md#remote-development).

The local loopback listener uses QUIC/TLS on the fixed port
`127.0.0.1:58920`; there is no plaintext `ws://` exception:

```swift
let session = try client.connectLocal(58920, handler: events)
```

For another machine, discover agents with mDNS and connect through QUIC:

```swift
let servers = try client.discoverServers(0, timeoutMilliseconds: 3000)
for index in 0..<servers.count() {
    guard let server = servers.at(index) else { continue }
    print("\(server.hostname) \(server.address):\(server.port)")

    // QUIC/TLS + mutual token handshake; pins the certificate when present.
    let session = try client.connect(server, handler: events)
    // ...
}
```

When `Server.fingerprint` is non-empty, `Client.Connect` pins the SHA-256
certificate during the QUIC TLS handshake. Without a fingerprint the mutual
token handshake still authenticates the peer. A manual endpoint is available:

```swift
let session = try client.connectEndpoint(
    "192.168.1.20",
    port: 58921,
    fingerprint: "0123...cdef", // 64 hex characters; colons are accepted.
    handler: events
)
```

`DiscoverServers` uses mDNS (UDP 5353 by default), does not require the token,
and never puts the token in mDNS packets. After the connection is established
the client runs `AuthHello/AuthChallenge/AuthFinish` on the control stream; the
token appears only as derived HMAC proofs. A port of zero or less uses 5353 and
the default timeout is three seconds.

If the agent's TLS identity is rotated, old fingerprints stop working; discover
again to get the new `fp`. If mDNS is unavailable, call `connectEndpoint`
manually. Apps that browse with native Bonjour can pass the resolved host/port
to `connectEndpoint`.

## Session API

All network methods below are imported as throwing Swift methods. The signatures
shown here use the Swift parameter labels verified against the generated
framework. Go strings, object pointers and `Data` are optional in Swift.

### Lifecycle and host information

```swift
session.isClosed()                  // Bool
try session.close()                 // Also callable from an event callback.
session.setRequestTimeoutMilliseconds(0)
session.host()                      // FoxEditorAgentHostInfo? (cached from ready/info)
session.server()                    // FoxEditorAgentServer? (endpoint copy)
let info = try session.info()       // FoxEditorAgentHostInfo
let features = try session.features()
let ping = try session.ping()
let report = try session.doctor()   // typed DoctorReport
```

`Host()` is populated from the initial ready event. `Info()` refreshes it.
`SetRequestTimeoutMilliseconds(0)` is the default and means no per-request
timeout. The setting applies to every request on the session. Installer
operations can take several minutes, so avoid a short global request timeout
when installing or uninstalling language servers.

A Session survives a transient transport loss. The client reconnects
automatically, reattaches known terminal, LSP, task, watch and installer
sessions, and replays events after the last sequence number received for each
session. `IsClosed` remains false during this recovery window, so methods called
while reconnecting either fail with a transport error or wait for a terminal
input retry. `OnClosed` is delivered only for an intentional server close (for
example token rotation or agent shutdown), an explicit `Close`, or when a
session could not be reattached. Detached sessions stay alive on the agent for
`session_resume_seconds` (configured on the agent, default 300). Local forward
listeners are closed when the transport drops and must be reopened after
reconnect.

### Filesystem

```swift
let listing = try session.listFiles(workspace, path: ".", includeIgnored: false)
let read = try session.readFile(workspace, path: "README.md", encoding: "utf8")
try session.writeTextFile(workspace, path: "notes.txt", content: "hello")
let written = try session.writeFile(workspace, path: "image.bin", content: data)
try session.mkdir(workspace, path: "build/out")
try session.rename(workspace, from: "a.txt", to: "b.txt", overwrite: false)
try session.delete(workspace, path: "build", recursive: true)
let watch = try session.watch(workspace, path: ".", watchID: "files-1")
try session.unwatch("files-1")
```

- Paths are confined to the supplied workspace root.
- `readFile(..., encoding: "")` defaults to UTF-8. Use `"base64"` for binary
  files; `read.content` is always decoded `Data?`.
- `writeTextFile` accepts valid UTF-8 text. Use `writeFile` for arbitrary bytes.
- `listFiles` returns direct children only; call it again for subdirectories.
- Watch events use channel `fs`, action `changed` or `error`. Use
  `event.changeCount()` and `event.change(at:)`; each change has `path`,
  `relativePath` and `op`.
- Passing a known `watchID` lets the app correlate events with the watcher.

### LSP

```swift
let started = try session.startLSP(workspace, language: "go", sessionID: "lsp-1")
try session.sendLSPMessage("lsp-1", messageJSON: "{\"jsonrpc\":\"2.0\",...}")
let lspSessions = try session.listLSP()
try session.stopLSP("lsp-1")
```

`messageJSON` must be one complete JSON-RPC message. The agent adds the
`Content-Length` framing. LSP message events are intentionally delivered as raw
payloads: `event.payloadJSON` is the JSON-RPC message, while the agent event
fields such as `ok`, `errorCode` and `data` are not meaningful for
`lsp`/`message` events.

### Installer

```swift
let languages = try session.listInstallerLanguages()
let installed = try session.installLanguage("go", sessionID: "install-1")
let removed = try session.uninstallLanguage("go")
```

Install and uninstall can take a long time. Progress arrives as `installer`
channel events with action `progress`; pass a non-empty `sessionID` to
correlate them. `InstallerList` is exposed through `count()`/`at(index)`. Read
`InstallerLanguage.summary` for the description; it is named `summary` instead
of `description` to avoid the `NSObject.description` conflict. `defaultArgs`
and `requirements` are optional `FoxEditorAgentStringList` values.

### Terminal

```swift
let terminalOptions = FoxEditorAgentTerminalOptions()
terminalOptions.workspaceRoot = workspace
terminalOptions.sessionID = "term-1"
terminalOptions.shell = "/bin/sh"

let terminal = try session.createTerminal(terminalOptions)
try session.sendTerminalText("term-1", text: "pwd\n")
try session.sendTerminalInput("term-1", data: Data("ls\n".utf8))
try session.resizeTerminal("term-1", cols: 120, rows: 40)
let terminals = try session.listTerminals()
try session.closeTerminal("term-1")
```

Terminal output arrives as `terminal`/`output` events with raw bytes in
`event.data`; the exit code is delivered in a subsequent `terminal`/`exit` event. Output can arrive before `createTerminal` returns, so a
preselected `sessionID` is useful for early event correlation.

Leave `TerminalOptions.args` nil to use the agent's default login-shell
arguments. An empty non-nil list means no arguments; in Swift, create one with
`FoxEditorAgentStringList()` and assign it.

### Tasks

```swift
let taskOptions = FoxEditorAgentTaskOptions()
taskOptions.workspaceRoot = workspace
taskOptions.sessionID = "build-1"
taskOptions.command = "go"
taskOptions.shell = "/bin/zsh" // Used when args is nil.
let task = try session.runTask(taskOptions)
try session.cancelTask(task.sessionID)
let tasks = try session.listTasks()
```

- If `args` is nil, the command runs through the shell with `-lc`.
- If `args` is non-nil (including an empty list), the command is executed
  directly with exactly those arguments.
- `env` overrides environment variables for the process.
- Output arrives as `task`/`output` events with `event.stream` equal to
  `"stdout"` or `"stderr"` and `event.data` decoded. The final event is
  `task`/`exit` with the exit code. Output can arrive before `runTask` returns.
- `cancelTask` signals the entire process group, then reports the exit through
  the event stream.

### Port forwarding

`ForwardTCP` asks the agent to open a tunnel and starts a local TCP listener.
The target must pass the agent's forward allowlist (loopback by default).

```swift
let forward = try session.forwardTCP(
    "127.0.0.1",
    remotePort: 8080,
    localHost: "127.0.0.1",
    localPort: 0
)
defer { try? forward.close() }
print(forward.localAddress() ?? "")
```

Every local TCP connection opens a new QUIC stream to the agent and is bridged
to the target. Calls block; run them off the main thread. `Forward` is only
valid while the session is open. Closing the session closes all local forward
listeners.

## Events

`EventHandler` has two callbacks:

```swift
func onEvent(_ event: FoxEditorAgentEvent?)
func onClosed(_ reason: String?)
```

`FoxEditorAgentEvent` exposes the envelope fields plus decoded convenience
fields:

| Swift property/method | Meaning |
| --- | --- |
| `channel`, `action` | Channel and action of the event. |
| `sessionID` | Correlates LSP, terminal, task, watch and install events. |
| `seq` | Per-session event sequence number, increasing across reconnects. |
| `language`, `workspaceRoot` | Optional context from the agent. |
| `payloadJSON` | The raw JSON-RPC payload of `lsp`/`message` events; empty for typed msgp events. |
| `ok`, `errorCode`, `errorMessage` | Protocol status for known agent events. |
| `data` | Decoded `Data?` for terminal and task output. |
| `text` | Decoded text for events such as `lsp/stderr`. |
| `stream` | `stdout` or `stderr` for task output. |
| `exitCode`, `signal` | Exit information for process events. |
| `watchID`, `path`, `time` | Watch and filesystem event context. |
| `percent`, `status`, `done` | Installer progress fields. |
| `changeCount()`, `change(at:)` | Filesystem changes in `fs/changed`. |

Some important details:

- Callbacks are invoked sequentially on a background dispatcher goroutine.
  Do not update UI directly from them; dispatch to the main thread.
- A callback may call session methods, including `close()`. A slow or blocking
  callback delays subsequent event delivery, but requests continue to be
  processed because the event queue is separate from the response reader.
- The event queue is ordered and unbounded. Keep callbacks short so a fast
  producer cannot build an unbounded backlog.
- Transient connection loss triggers automatic reconnect and event replay;
  `OnClosed` is not called for it. Already-delivered events are deduplicated by
  `seq`.
- `OnClosed` is called for an intentional server close (token rotation, server
  shutdown), an unrecoverable connection, or an explicit `close()`, after queued
  events have been delivered. An explicit close discards events that have not
  yet been delivered.
- `OnClosed` is called at most once. After it, the session releases the handler.
- Raw LSP message events (`channel == "lsp"`, `action == "message"`) expose
  only the envelope and `payloadJSON`; their typed fields are not populated.

For a Swift handler called from a background thread, protect shared state with a
lock or another synchronization mechanism as shown in the quick-start sample.

## Options and helper types

- `FoxEditorAgentStringList`: `add(_:)`, `count()`, `at(_:)` (returns an empty
  string for an out-of-range index), `clear()`. Create one with the default
  initializer `FoxEditorAgentStringList()`.
- `FoxEditorAgentEnvironment`: `set(_:value:)`, `remove(_:)`, `count()`,
  `clear()`. Create one with `FoxEditorAgentEnvironment()`.
- `FoxEditorAgentServer`: `address`, `port`, `fingerprint`, `hostname`,
  `version`. Only `address`, `port` and `fingerprint` are required to connect.
- `FoxEditorAgentHostInfo`: host and agent metadata, including `agentVersion`,
  `protocolVersion`, `hostname`, `os`, `arch`, `pid`, `startedAt`,
  `uptimeSeconds` and `features`.
- `FoxEditorAgentDoctorReport`: `generatedAt`, `protocolVersion`,
  `agentVersion`, `os`, `arch`, `hostname`, shell fields (`shell`, `shellName`,
  `loginPath`, `shellError`), `toolCount()`/`toolAt(_:)` and
  `lspCount()`/`lspAt(_:)`. `FoxEditorAgentDoctorToolInfo` exposes `name`,
  `available`, `path`, `version` and `error`.
- `FoxEditorAgentFeatureSet`: boolean flags for `system`, `fs`, `lsp`,
  `installer`, `terminal`, `task` and `forward`.
- `FoxEditorAgentFSListResult`: `count()`, `at(_:)`, `workspaceRoot`, `path`.
  `FSEntry` has `name`, `path`, `relativePath`, `isDir`, `isSymlink`, `size`,
  `modTime` and `mode`.
- `FoxEditorAgentFSReadResult`: `content` (`Data?`), `encoding`, `size`,
  `modTime`, `mode`, `workspaceRoot`, `path`.
- `FoxEditorAgentFSWriteResult`: `workspaceRoot`, `path`, `encoding`, `size`,
  `modTime`.
- `FoxEditorAgentFSWatchResult`: `watchID`, `workspaceRoot`, `path`.
- `FoxEditorAgentServerList`: `count()`, `at(_:)`.
- `FoxEditorAgentInstallerList`, `FoxEditorAgentLSPListResult`,
  `FoxEditorAgentTaskList`, `FoxEditorAgentTerminalList`: `count()`, `at(_:)`.

There are no exported Go slices, maps, `uint64` values or non-pointer nested
structs in the public API because gobind cannot bind them. This is why list
results use `count()`/`at(_:)` and nested option values use optional object
properties.

## Errors

Swift methods that fail throw an `NSError`. For protocol errors,
`localizedDescription` is formatted by the Go error as `"<code>: <message>"`,
for example:

```swift
do {
    _ = try session.listFiles(workspace, path: "../outside", includeIgnored: false)
} catch {
    print((error as NSError).localizedDescription)
    // outside_workspace: path is outside the workspace
}
```

Transport failures (connection refused, timeout, TLS fingerprint mismatch)
also throw `NSError`, but their messages are not protocol error codes. For
protocol failures the stable code is the prefix before the first colon in the
`NSError` description. Parse up to the first `": "` when the app needs the exact
code rather than a human-readable message.

The Go `ProtocolError` type is exported by gobind as
`FoxEditorAgentProtocolError`, but Go errors are bridged to Swift as `NSError`;
do not rely on casting a caught error to that class.

## Platform notes

### iOS

- Add `NSLocalNetworkUsageDescription` to `Info.plist` when the app performs LAN
  discovery or connects to an agent on the LAN. Without it, iOS can deny local
  network access.
- `DiscoverServers` uses raw multicast sockets in Go. On iOS this needs the
  `com.apple.developer.networking.multicast` entitlement; alternatively browse
  with native Bonjour and pass the resolved host/port to `connectEndpoint`.
- iOS can suspend the app and close a background connection. The SDK reconnects
  automatically while the app is running and replays buffered events; if the app
  is suspended past the agent's `session_resume_seconds`, detached sessions are
  gone and `OnClosed` is delivered after resume. Recreate session-scoped
  resources in that case.
- The XCFramework is static; do not embed it.
- App Transport Security applies to the URL Loading System. The SDK uses Go's
  network stack with certificate pinning, so ATS exceptions are not required.

### macOS

- If the app uses the App Sandbox, enable the appropriate network entitlements
  (`com.apple.security.network.client`, plus `com.apple.security.network.server`
  when needed) for QUIC and discovery traffic.
- Recent macOS releases apply local-network privacy to LAN traffic. Add
  `NSLocalNetworkUsageDescription` when the app uses LAN discovery or
  non-loopback connections.
- Loopback `127.0.0.1` connections also use QUIC/TLS and token authentication;
  they generally do not need the LAN permission.

The access token grants command execution through `terminal` and `task`. Store
it in the Keychain (or the app's equivalent secure storage) and treat it like a
credential. The SDK never writes the token to mDNS and never sends it in
plaintext; only HMAC challenge proofs derived from the token are transmitted.

## Testing and verification

The Go client package has integration tests for loopback connections, host
information, typed channel methods, filesystem watching, terminal/task event
streaming, LSP forwarding, installer discovery, request timeouts, callback
reentrancy, event ordering, unexpected disconnects, LAN discovery and TLS
pinning. Run them with:

```bash
go test ./agent -count=1
go test -race ./agent -count=1
```

The XCFramework build was verified by type-checking Swift against the generated
framework, by running a macOS Swift client against a temporary agent, and by
building SwiftPM consumers that depend on this package both through its local
path and through a Git branch. The Swift names and method labels used in this
guide are the generated names for the default `FoxEditor` prefix. Verify the
generated header after changing the prefix or upgrading Go Mobile.
