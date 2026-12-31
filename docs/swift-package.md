# Swift Package

**English** | [简体中文](swift-package.zh-CN.md) | [Project README](../README.md)

This repository is a Swift Package that distributes the FoxEditor Agent Swift
SDK as a prebuilt XCFramework. Add the `FoxEditorAgent` library product to an
iOS or macOS target to talk to a local or remote agent over QUIC. The
package does not compile Go; Go, gomobile and a full Xcode installation are only
needed when maintainers rebuild the checked-in XCFramework.

The generated Swift API is documented in the
[Go Mobile client SDK guide](client.md). This guide covers adding the package,
supported destinations, a minimal connection example, updating the dependency
and troubleshooting.

## Package reference

| Item | Value |
| --- | --- |
| Package identity | `foxeditor-agent` |
| Library product | `FoxEditorAgent` |
| Swift module | `FoxEditorAgent` |
| Manifest | `Package.swift` (`swift-tools-version: 6.0`) |
| Binary target | `dist/FoxEditorAgent.xcframework` (checked in) |
| Minimum deployment target | iOS 14.0, macOS 14.0 |

For a local path dependency, SwiftPM derives the package identity from the
checkout directory name. Use that name in `.product(package:)` if the directory
is not named `foxeditor-agent`. A Git URL dependency uses the repository name.
The examples below assume a checkout named `foxeditor-agent`.

## Requirements and supported destinations

- Xcode 16 or later is required for the Swift 6.0 tools used by `Package.swift`.
- An app target with a deployment target of iOS 14.0 or later, or macOS 14.0 or
  later.
- No Go toolchain, gomobile, or separate framework download is required. The
  XCFramework is part of this repository; adding it as a Git dependency only
  downloads the repository itself.
- The framework is a static library. Link it through Swift Package Manager;
  Xcode handles linking, and no embed step or bridging header is required.

The XCFramework contains these slices:

| Destination | Architectures |
| --- | --- |
| iOS device | arm64 |
| iOS Simulator | arm64, x86_64 |
| macOS | arm64, x86_64 |

Mac Catalyst, tvOS, watchOS and visionOS are not included in the prebuilt
framework. Do not link the XCFramework manually while the package product is
also linked; doing both duplicates symbols and can produce
`Multiple commands produce` build errors.

## Add the package in Xcode

1. Open your app project and choose **File > Add Package Dependencies...**.
2. For a Git dependency, enter
   `https://github.com/foxterm/foxeditor-agent.git` and choose a dependency
   rule:
   - use a version rule such as **Up to Next Major Version** when a matching
     version tag exists;
   - use **Branch** (`main`) or **Commit** for the latest sources or a pinned
     revision. A version rule cannot resolve until a matching tag exists.

   For a local checkout, click **Add Local...** and select the
   `foxeditor-agent` directory instead.
3. Add the package and select the **FoxEditorAgent** library product for your
   app target. It appears under **Frameworks, Libraries, and Embedded Content**.
   Xcode links the static framework automatically; do not add it to **Embed
   Frameworks** manually.
4. Import the module:

   ```swift
   import FoxEditorAgent
   ```

## Add the package in Package.swift

For a local checkout, add the package path and the `FoxEditorAgent` product to
your target:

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

For a Git dependency, reference the repository instead of the local path:

```swift
dependencies: [
    // Tracks main. Use `from:` with an existing version tag or `revision:`
    // with a commit hash when you need a fixed version.
    .package(url: "https://github.com/foxterm/foxeditor-agent.git", branch: "main"),
],
```

SwiftPM version constraints such as `.package(url: "...", from: "1.2.3")` only
resolve when the repository has a matching version tag. A branch dependency
follows the latest commit on that branch; a revision dependency pins an exact
commit. Declare a platform requirement of at least iOS 14.0 or macOS 14.0 for
the consuming target.

After editing the manifest, resolve and build with `swift package resolve` and
`swift build` (for a macOS package), or let Xcode resolve the package.

## Minimal connection example

```swift
import Foundation
import FoxEditorAgent

final class AgentEvents: NSObject, FoxEditorAgentEventHandlerProtocol {
    func onEvent(_ event: FoxEditorAgentEvent?) {
        // Filesystem, LSP, terminal and task events arrive here.
    }

    func onClosed(_ reason: String?) {
        // Session ended permanently; create a new one if needed.
    }
}

func connectToLocalAgent(token: String, workspace: String) throws {
    guard let client = FoxEditorAgentNewClient(token) else { return }
    let session = try client.connectLocal(58920, handler: AgentEvents())
    defer { try? session.close() }

    print("agent \(session.host()?.agentVersion ?? "unknown")")

    let entries = try session.listFiles(workspace, path: ".", includeIgnored: false)
    for index in 0..<entries.count() {
        guard let entry = entries.at(index) else { continue }
        print(entry.name)
    }
}
```

Client and session methods block the calling thread; call them from a
background queue, not the main thread. Event callbacks run sequentially on a
background dispatcher, so dispatch UI work to the main queue. This example uses
the loopback listener (`127.0.0.1:58920`, QUIC/TLS). For an agent on another machine,
see [Remote development](#remote-development); that flow uses mDNS discovery,
QUIC/TLS and the mutual token handshake.

Before shipping an app:

- Store the access token in secure storage such as the Keychain and treat it
  like a credential: it can execute commands through the terminal and task
  channels.
- The Session reconnects automatically after a transient transport loss and
  replays buffered events. If the app is suspended past the agent's
  `session_resume_seconds`, detached sessions expire and `onClosed` is delivered;
  create a new session in that case.

See the [Go Mobile client SDK guide](client.md) for discovery, request/response
APIs, events, callback rules and platform notes.

## Remote development

An agent on another machine can provide the same filesystem, language server,
terminal and task features through its LAN endpoint. The Swift API is unchanged:
all paths, language servers, shells and commands refer to the remote host. The
rest of this section covers preparing the agent, connecting, opening a remote
folder, editing files and watching changes.

### Prepare the remote agent

The LAN QUIC listener (`lan.port` defaults to 0, a random port) and mDNS
advertisement (UDP 5353) are enabled by default. A minimal `agent.json` on the
remote machine:

```json
{
  "lan": {
    "enabled": true,
    "host": "0.0.0.0",
    "port": 0
  },
  "mdns": {
    "enabled": true
  },
  "enable_fs": true,
  "enable_lsp": true,
  "enable_terminal": true,
  "enable_task": true,
  "enable_installer": true
}
```

- Allow UDP 5353 (mDNS) and the actual QUIC UDP port through the remote firewall. Configure a fixed `lan.port` when stable firewall/NAT rules are needed.
- Run `foxeditor-agent token` on the remote machine to get its access token.
- Restart the agent after changing `agent.json`.
- On first start the agent creates a self-signed TLS identity under
  `~/.foxeditor/tls/`, shared by the local and LAN QUIC listeners. Clients may
  pin the SHA-256 fingerprint from mDNS TXT; authentication comes from the
  mutual token handshake. Deleting `server.crt` and `server.key` rotates the
  identity, so clients must discover again.
- Set `lan.enabled` to `false` and restart to disable remote access. The loopback
  listener remains available for local or SSH-tunnelled connections.

### Discover and connect

`discoverServers` browses the LAN with mDNS, does not require the token, and
never puts it in mDNS packets. `connect` uses the discovered QUIC endpoint and
performs the mutual token handshake; it pins the certificate when TXT includes a
fingerprint. Keep the event handler object referenced for as long as the session
is used.

```swift
final class RemoteEvents: NSObject, FoxEditorAgentEventHandlerProtocol {
    func onEvent(_ event: FoxEditorAgentEvent?) {
        guard let event = event else { return }
        if event.channel == "fs", event.action == "changed" {
            for index in 0..<event.changeCount() {
                guard let change = event.change(at: index) else { continue }
                print("\(change.op) \(change.relativePath)")
            }
        }
    }

    func onClosed(_ reason: String?) {
        // Session ended permanently; create a new one if needed.
    }
}

func connectToRemoteAgent(token: String, workspace: String) throws {
    guard let client = FoxEditorAgentNewClient(token) else { return }
    let events = RemoteEvents()
    let servers = try client.discoverServers(0, timeoutMilliseconds: 3000)
    guard let server = servers.at(0) else { return }

    let session = try client.connect(server, handler: events)
    defer { try? session.close() }

    print("connected to \(server.hostname) at \(server.address):\(server.port)")
    let listing = try session.listFiles(workspace, path: ".", includeIgnored: false)
    print("\(listing.count()) entries in \(listing.path)")
}
```

If several agents answer, choose the entry by `server.hostname` or
`server.address`. When UDP discovery cannot cross a subnet or VPN, connect with
a known endpoint and its trusted fingerprint:

```swift
let session = try client.connectEndpoint(
    "192.168.1.20",
    port: 58921,
    fingerprint: "0123...cdef", // 64 hex characters; colons are accepted.
    handler: events
)
```

A non-loopback endpoint without a fingerprint is rejected before any network
I/O.

### Open a remote folder

The agent has no server-side "open project" call: opening a remote folder means
choosing an existing directory on the remote host and passing it as
`workspaceRoot` on filesystem, LSP, terminal and task requests. The filesystem
channel resolves relative paths inside that root and rejects symlink escapes
with `outside_workspace`.

To browse from the remote user's home directory, pass an empty `workspaceRoot`.
The result reports the resolved root. When the user opens a project, use an
absolute path returned for a directory entry as the new root.

```swift
// Start at the remote user's home directory.
let home = try session.listFiles("", path: ".", includeIgnored: false)
print("remote home: \(home.workspaceRoot)")

for index in 0..<home.count() {
    guard let entry = home.at(index) else { continue }
    print(entry.isDir ? "dir  \(entry.path)" : "file \(entry.path)")
}

// The folder the user selected on the remote host.
let workspace = "/home/alice/project"
let opened = try session.listFiles(workspace, path: ".", includeIgnored: false)
print("opened \(opened.workspaceRoot)")
```

The directory must exist on the remote host; an invalid path returns
`invalid_request`.

### Browse and edit remote files

The snippets below assume a connected `session` and the chosen `workspace` root.

```swift
let listing = try session.listFiles(workspace, path: "src", includeIgnored: false)
for index in 0..<listing.count() {
    guard let entry = listing.at(index) else { continue }
    print(entry.name, entry.size, entry.modTime, entry.mode)
}

let textFile = try session.readFile(workspace, path: "src/main.swift", encoding: "utf8")
if let bytes = textFile.content {
    print(String(decoding: bytes, as: UTF8.self))
}

let binaryFile = try session.readFile(workspace, path: "assets/icon.png", encoding: "base64")
if let bytes = binaryFile.content {
    print("icon bytes: \(bytes.count)")
}

_ = try session.writeTextFile(workspace, path: "notes/todo.txt", content: "ship it\n")
_ = try session.writeFile(workspace, path: "assets/export.bin", content: Data([0x00, 0x01, 0xFF]))
try session.mkdir(workspace, path: "build/cache")
try session.rename(workspace, from: "notes/todo.txt", to: "notes/done.txt", overwrite: false)
try session.delete(workspace, path: "build", recursive: true)
```

- `listFiles` returns direct children only; call it again with a child directory
  to expand a tree. With `includeIgnored: false`, heavy directories such as
  `.git`, `node_modules`, `build` and `dist` are hidden; pass `true` to include
  them.
- `readFile` defaults to UTF-8 when `encoding` is empty. UTF-8 reads of
  non-UTF-8 content fail with `invalid_encoding`; use `"base64"` for arbitrary
  bytes. The returned `content` is already decoded `Data`.
- `writeTextFile` requires valid UTF-8. `writeFile` accepts arbitrary `Data`.
  Writes create missing parent directories, preserve existing file modes, use
  `0644` for new files and replace the target atomically.
- `mkdir` is recursive. `rename` defaults to not overwriting and never
  overwrites a directory. `delete` requires `recursive: true` for directories
  and cannot delete the workspace root.
- File paths are confined to `workspaceRoot`. `outside_workspace` indicates an
  attempted escape.

### Watch remote changes

`watch` watches a remote directory recursively and debounces changes for 150 ms.
The batch uses channel `fs`, action `changed`, with the watch ID in `sessionId`.
`RemoteEvents` above prints the coalesced changes. Register a watcher:

```swift
let watch = try session.watch(workspace, path: ".", watchID: "remote-files-1")
print("watching \(watch.path) as \(watch.watchID)")

// When the UI no longer needs updates:
try session.unwatch("remote-files-1")
```

- Filter events with `event.channel == "fs"` and
  `event.sessionID == watch.watchID`. Each `change(at:)` entry has `path`,
  `relativePath` and `op` (`create`, `write`, `remove`, `rename`, `chmod`,
  possibly joined by `|`).
- Watch errors use channel `fs`, action `error` with code `watch_error`.
- Ignored directories are not traversed unless they are the explicit watch
  root. Watches survive a transport disconnect for `session_resume_seconds` and
  are reattached automatically; they do not survive an agent restart.

### Remote language servers, terminals, tasks and installer

The rest of the client API runs on the remote host without changes. The same
`session` and `workspace` are used:

| Capability | Swift API | Runs on |
| --- | --- | --- |
| Language server | `startLSP`, `sendLSPMessage`, `listLSP`, `stopLSP` | Remote agent host; the client still performs the LSP handshake. |
| Terminal | `createTerminal`, `sendTerminalInput`, `sendTerminalText`, `resizeTerminal`, `listTerminals`, `closeTerminal` | Remote PTY shell |
| Task | `runTask`, `cancelTask`, `listTasks` | Remote process (`stdin` is `/dev/null`; use a terminal for interactive programs) |
| Installer | `listInstallerLanguages`, `installLanguage`, `uninstallLanguage` | Remote `~/.foxeditor/lsp/` |

See [LSP](client.md#lsp), [Terminal](client.md#terminal), [Tasks](client.md#tasks)
and [Installer](client.md#installer) for the full API. For example, a remote
terminal:

```swift
let terminalOptions = FoxEditorAgentTerminalOptions()
terminalOptions.workspaceRoot = workspace
terminalOptions.sessionID = "term-1"
let terminal = try session.createTerminal(terminalOptions)
print("remote shell pid \(terminal.pid) in \(terminal.cwd)")
try session.sendTerminalText("term-1", text: "git status\n")
```

Terminal output arrives as `terminal`/`output` events. Feed the decoded `Data`
to a terminal emulator; the agent does not render escape sequences.

### Network permissions and security

- Add `NSLocalNetworkUsageDescription` to `Info.plist` when the app uses LAN
  discovery or connects to non-loopback agents. Enable the
  `com.apple.security.network.client` entitlement for a sandboxed macOS app.
- mDNS discovery does not cross routers, VPNs or client-isolated Wi-Fi. Use
  `connectEndpoint` with the LAN address, port and a trusted fingerprint instead.
  If the LAN listener must stay closed, forward the remote loopback port over
  SSH and use `connectLocal` with the forwarded port.
- The certificate is self-signed. Clients may pin the mDNS TXT fingerprint, but
  the token appears only as derived HMAC proofs and is never written to mDNS. On
  iOS, `discoverServers` uses raw multicast and needs the
  `com.apple.developer.networking.multicast` entitlement; native Bonjour browsing
  followed by `connectEndpoint` is recommended. Rotating the TLS identity
  requires rediscovery.
- iOS needs `NSLocalNetworkUsageDescription` and the local-network permission;
  sandboxed macOS apps need network entitlements.
- The access token can read and write files inside `workspaceRoot` and execute
  commands, language servers and installers through `terminal`, `task` and
  `lsp`. Those process channels are not sandboxed to the workspace. Treat the
  token like an SSH key; rotate it with `foxeditor-agent token --rotate`,
  restart the agent, and update clients.
- A Session reconnects automatically and reattaches terminal, LSP, task and
  watch sessions for `session_resume_seconds` (default 300). An intentional
  server close (token rotation or agent shutdown) does not reconnect and
  delivers `onClosed`. Local port forwards are closed on disconnect and must be
  reopened. Logical sessions do not survive an agent restart.

## API guide

The [Go Mobile client SDK guide](client.md) covers the generated API in
detail:

- [Discovery and TLS](client.md#discovery-and-tls)
- [Session API](client.md#session-api) — filesystem, LSP, installer, terminal,
  task and port forwarding
- [Events](client.md#events)
- [Errors](client.md#errors)
- [Platform notes](client.md#platform-notes)

## Updating the package

- **Local package:** pull the repository; Xcode uses the checked-out files.
  Rebuild the app to pick up a newer framework.
- **Git dependency:** update through Xcode under **File > Packages > Update to
  Latest Package Versions**, or with `swift package update` for a command-line
  build.
- A branch dependency follows the latest commit on the branch. A version
  dependency changes only when you move to a new version. Commit
  `Package.resolved` for an app so every build resolves the same revision.
- The XCFramework is checked in at `dist/FoxEditorAgent.xcframework`. Consumers
  do not need to run `make client` or download a release asset. Maintainers
  rebuild and commit the framework after changing the Go client.

## Rebuilding the XCFramework

Only maintainers changing the Go client need this macOS-only build. It requires
a full Xcode installation and Go 1.26 or newer for the `mobilebuild/` module.
See [Building the XCFramework](client.md#building-the-xcframework) for the full
toolchain and environment details.

```bash
make client-tools   # install gomobile/gobind matching mobilebuild/go.mod
make client         # rebuild dist/FoxEditorAgent.xcframework
```

Then commit the updated `dist/FoxEditorAgent.xcframework` with the Go changes.

## Troubleshooting

- **`The package product 'FoxEditorAgent' requires minimum platform version 14.0...`**:
  raise the app target's deployment target to iOS 14.0 or macOS 14.0, or
  rebuild the XCFramework with a lower minimum.
- **`No versions of foxeditor-agent satisfy...`**: a version rule needs a
  matching tag. Use `branch: "main"`, a commit `revision:`, or a local path.
- **`No such module 'FoxEditorAgent'`**: make sure the `FoxEditorAgent` product
  is linked to the target, resolve the package, and clean the build folder.
  Confirm that Xcode is using a Swift 6.0 toolchain.
- **`Multiple commands produce...` or duplicate symbols**: the manual
  XCFramework and the Swift package product are both linked. Remove one of them.
- **Unsupported platform errors**: the prebuilt framework does not contain
  Mac Catalyst, tvOS, watchOS or visionOS slices.
- **Manifest or Swift tools version errors**: update Xcode to 16 or later.
- **A checkout cannot find the binary target**: make sure the checkout includes
  `dist/FoxEditorAgent.xcframework`, especially with a sparse checkout, or run
  `make client` to regenerate it.
- **LAN connections fail on iOS or a sandboxed macOS app**: add
  `NSLocalNetworkUsageDescription` and, for a sandboxed macOS app, the
  `com.apple.security.network.client` entitlement.
- **A remote agent is not discovered**: confirm the agent is on the same
  network, mDNS UDP 5353 and the actual QUIC UDP port are allowed, and Wi-Fi
  client isolation is disabled; use `connectEndpoint` with the LAN address, port
  and trusted fingerprint when discovery is unavailable.
- **TLS fingerprint mismatch or remote connection failure**: the agent's TLS
  identity may have been rotated, or the address/port is wrong. Rediscover the
  agent or verify the fingerprint out of band before retrying.
- **`outside_workspace` while opening remote files**: the request resolves
  outside the chosen `workspaceRoot`. Open the intended project directory as
  the workspace root instead of navigating through a parent root.
- **Package updates are not picked up**: reset the package cache in Xcode
  (**File > Packages > Reset Package Caches**) or remove the build directory
  before resolving again.
