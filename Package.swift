// swift-tools-version: 6.0
import PackageDescription

// This manifest exposes the Go Mobile-built XCFramework to Swift Package
// Manager. Run `make client` in this repository first so that
// dist/FoxEditorAgent.xcframework exists. The XCFramework is a local build
// artifact and is not committed to git.
//
// For remote distribution, zip the XCFramework, publish it as a release asset
// and replace the local binaryTarget below with a url/checksum pair. Keep the
// iOS and macOS platform versions in sync with
// FOXEDITOR_CLIENT_IOS_VERSION and FOXEDITOR_CLIENT_MACOS_VERSION in
// scripts/build-client.sh (defaults: iOS 14.0 and macOS 14.0).
let package = Package(
    name: "FoxEditorAgent",
    platforms: [
        .iOS(.v14),
        .macOS(.v14),
    ],
    products: [
        .library(name: "FoxEditorAgent", targets: ["FoxEditorAgent"]),
    ],
    targets: [
        .binaryTarget(
            name: "FoxEditorAgent",
            path: "dist/FoxEditorAgent.xcframework"
        ),
    ]
)
