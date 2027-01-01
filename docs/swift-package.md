# Swift Package

**English** | [简体中文](swift-package.zh-CN.md) | [Project README](../README.md)

This repository is a Swift Package that distributes the FoxEditor Agent Swift
SDK as a prebuilt XCFramework. Add the `FoxEditorAgent` library product to an
iOS or macOS target to talk to the local loopback agent over QUIC. The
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
        // LSP and terminal events arrive here.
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

    let languages = try session.listInstallerLanguages()
    print("languages: \(languages.count())")
}
```

Client and session methods block the calling thread; call them from a
background queue, not the main thread. Event callbacks run sequentially on a
background dispatcher, so dispatch UI work to the main queue. This example uses
the loopback listener (`127.0.0.1:58920`, QUIC/TLS). `connectLocal` is the only
connection method; the agent is local-only.

Before shipping an app:

- Store the access token in secure storage such as the Keychain and treat it
  like a credential: it can execute commands through the terminal channel and
  launch language servers through the LSP channel.
- The Session reconnects automatically after a transient transport loss and
  replays buffered events. If the app is suspended past the agent's
  `session_resume_seconds`, detached sessions expire and `onClosed` is delivered;
  create a new session in that case.

See the [Go Mobile client SDK guide](client.md) for request/response APIs,
events, callback rules and platform notes.

## API guide

The [Go Mobile client SDK guide](client.md) covers the generated API in
detail:

- [Loopback connection and TLS](client.md#loopback-connection-and-tls)
- [Session API](client.md#session-api) — system/LSP/terminal, including LSP
  language-server installation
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
- **Loopback connection fails**: confirm the agent is running and `foxeditor-agent token` reports the port the app is using. A sandboxed macOS app needs the `com.apple.security.network.client` entitlement.
- **Package updates are not picked up**: reset the package cache in Xcode
  (**File > Packages > Reset Package Caches**) or remove the build directory
  before resolving again.
