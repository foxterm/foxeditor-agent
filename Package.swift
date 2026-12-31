// swift-tools-version: 6.0
import PackageDescription

// This manifest exposes the Go Mobile-built XCFramework in
// dist/FoxEditorAgent.xcframework to Swift Package Manager. The framework is
// checked in, so the package can be used directly from a checkout (as a local
// package or a Git dependency). Run `make client` to rebuild it after changing
// the Go client. Usage and integration instructions: docs/swift-package.md.
//
// Keep the iOS and macOS platform versions in sync with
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
