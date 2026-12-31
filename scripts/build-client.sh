#!/usr/bin/env bash
# Build the FoxEditor Agent Go Mobile client framework for macOS and iOS.
#
# Defaults:
#   output:  dist/FoxEditorAgent.xcframework
#   targets: ios,iossimulator,macos
#   prefix:  FoxEditor (Swift classes: FoxEditorAgentClient, FoxEditorAgentSession, ...)
#   minimum: iOS 14.0, macOS 14.0 (keep Package.swift platforms in sync)
#
# Requirements:
#   - macOS with a full Xcode installation (the iPhoneOS/macOS SDKs are required).
#   - Go 1.26 or newer for the mobilebuild module; the repository root itself
#     uses the repository root module with Go 1.26.
#   - gomobile and gobind built from the golang.org/x/mobile version pinned in
#     mobilebuild/go.mod. Install or update them with `make client-tools`.
#
# Overridable environment variables:
#   GO                            Go executable (default: go)
#   FOXEDITOR_CLIENT_TARGETS      gomobile -target value (default: ios,iossimulator,macos)
#   FOXEDITOR_CLIENT_OUTPUT       output XCFramework path (default: dist/FoxEditorAgent.xcframework)
#   FOXEDITOR_CLIENT_PREFIX       gomobile -prefix value (default: FoxEditor)
#   FOXEDITOR_CLIENT_IOS_VERSION  gomobile -iosversion value (default: 14.0)
#   FOXEDITOR_CLIENT_MACOS_VERSION gomobile -macosversion value (default: 14.0)
#   FOXEDITOR_CLIENT_VERBOSE      set to 1 to pass -v to gomobile bind
#
# The framework is built into a temporary directory first, so a failed build
# never leaves a partially written XCFramework in the output location. Symbols
# and debug information are stripped, build paths are trimmed, and deprecated
# embedded Bitcode is removed to keep the framework as small as possible.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
MOBILE_DIR="$REPO_ROOT/mobilebuild"
MODULE="github.com/foxterm/foxeditor-agent/agent"
GO_BIN="${GO:-go}"
TARGETS="${FOXEDITOR_CLIENT_TARGETS:-ios,iossimulator,macos}"
OUTPUT="${FOXEDITOR_CLIENT_OUTPUT:-$REPO_ROOT/dist/FoxEditorAgent.xcframework}"
PREFIX="${FOXEDITOR_CLIENT_PREFIX:-FoxEditor}"
IOS_VERSION="${FOXEDITOR_CLIENT_IOS_VERSION:-14.0}"
MACOS_VERSION="${FOXEDITOR_CLIENT_MACOS_VERSION:-14.0}"

BUILD_TMP=""
cleanup() {
	if [ -n "$BUILD_TMP" ] && [ -d "$BUILD_TMP" ]; then
		rm -rf "$BUILD_TMP"
	fi
}
trap cleanup EXIT

die() {
	printf 'error: %s\n' "$*" >&2
	exit 1
}

info() {
	printf '==> %s\n' "$*"
}

[ "$(uname -s)" = "Darwin" ] || die "the Go Mobile client XCFramework build requires macOS and Xcode"

command -v "$GO_BIN" >/dev/null 2>&1 || die "Go executable not found: $GO_BIN (install Go 1.26 or newer or set GO=/path/to/go)"
GO_PATH="$(command -v "$GO_BIN")"
GO_DIR="$(cd "$(dirname "$GO_PATH")" && pwd)"
export PATH="$GO_DIR:$PATH"

[ -f "$MOBILE_DIR/go.mod" ] || die "mobilebuild/go.mod is missing; run this script from a complete repository checkout"

# Resolve the toolchain selected for mobilebuild. With the default GOTOOLCHAIN
# setting, an older local Go can switch to the version required by go.mod.
if ! toolchain_version="$("$GO_BIN" -C "$MOBILE_DIR" env GOVERSION 2>&1)"; then
	printf '%s\n' "$toolchain_version" >&2
	die "the Go toolchain cannot resolve mobilebuild; install Go 1.26 or newer, or allow Go toolchain selection (do not force GOTOOLCHAIN=local)"
fi
info "Go toolchain: $toolchain_version"
info "Go executable: $GO_PATH"

# gomobile invokes gobind through PATH. Add the directory where go install
# places tools so the build works even when it is not on the user's PATH.
GOBIN_DIR="$("$GO_BIN" env GOBIN)"
if [ -z "$GOBIN_DIR" ]; then
	GOBIN_DIR="$("$GO_BIN" env GOPATH)/bin"
fi
export PATH="$GOBIN_DIR:$PATH"

GOMOBILE_BIN="$(command -v gomobile || true)"
GOBIND_BIN="$(command -v gobind || true)"
if [ -z "$GOMOBILE_BIN" ] || [ -z "$GOBIND_BIN" ]; then
	cat >&2 <<EOF
error: gomobile and gobind must be installed in $GOBIN_DIR.
Install versions matching the pinned golang.org/x/mobile module with:

    make client-tools

or run:

    cd mobilebuild && "$GO_BIN" install golang.org/x/mobile/cmd/gomobile golang.org/x/mobile/cmd/gobind
EOF
	exit 1
fi

PINNED_MOBILE_VERSION="$("$GO_BIN" -C "$MOBILE_DIR" list -m -f '{{.Version}}' golang.org/x/mobile)"
check_tool_version() {
	local name="$1"
	local path="$2"
	local installed
	installed="$("$GO_BIN" version -m "$path" 2>/dev/null | awk '$1 == "mod" && $2 == "golang.org/x/mobile" {print $3; exit}')"
	if [ -z "$installed" ]; then
		die "cannot determine the golang.org/x/mobile version of $name at $path; reinstall it with make client-tools"
	fi
	if [ "$installed" != "$PINNED_MOBILE_VERSION" ]; then
		die "$name was built from golang.org/x/mobile $installed, but mobilebuild pins $PINNED_MOBILE_VERSION; run make client-tools"
	fi
}
check_tool_version gomobile "$GOMOBILE_BIN"
check_tool_version gobind "$GOBIND_BIN"
info "gomobile: $GOMOBILE_BIN"
info "gobind: $GOBIND_BIN"
info "golang.org/x/mobile: $PINNED_MOBILE_VERSION"

# gomobile Apple targets require a full Xcode installation. The active developer
# directory may point at CommandLineTools, so fall back to /Applications/Xcode.app
# unless DEVELOPER_DIR already names a full Xcode.
developer_dir=""
candidates=()
if [ -n "${DEVELOPER_DIR:-}" ]; then
	candidates+=("$DEVELOPER_DIR")
fi
active_developer_dir="$(xcode-select -p 2>/dev/null || true)"
if [ -n "$active_developer_dir" ]; then
	candidates+=("$active_developer_dir")
fi
candidates+=("/Applications/Xcode.app/Contents/Developer")
for candidate in "${candidates[@]}"; do
	if [ -d "$candidate/Platforms/iPhoneOS.platform/Developer/SDKs" ]; then
		developer_dir="$candidate"
		break
	fi
done
if [ -z "$developer_dir" ]; then
	cat >&2 <<'EOF'
error: a full Xcode installation with the iOS SDK was not found.
Install Xcode from the App Store, then either select it with:

    sudo xcode-select -s /Applications/Xcode.app/Contents/Developer

or run this script with DEVELOPER_DIR=/path/to/Xcode.app/Contents/Developer.
EOF
	exit 1
fi
export DEVELOPER_DIR="$developer_dir"
for sdk in iphoneos iphonesimulator macosx; do
	if ! xcrun --sdk "$sdk" --show-sdk-path >/dev/null 2>&1; then
		die "xcrun cannot locate the $sdk SDK with DEVELOPER_DIR=$DEVELOPER_DIR"
	fi
done
info "Xcode developer directory: $DEVELOPER_DIR"

case "$OUTPUT" in
*.xcframework) ;;
*) die "the output path must end with .xcframework: $OUTPUT" ;;
esac
output_name="$(basename "$OUTPUT")"

BUILD_TMP="$(mktemp -d "${TMPDIR:-/tmp}/foxeditor-client-build.XXXXXX")"
build_output="$BUILD_TMP/$output_name"

bind_args=(
	-target="$TARGETS"
	-prefix="$PREFIX"
	-iosversion="$IOS_VERSION"
	-macosversion="$MACOS_VERSION"
	# Strip symbol tables and debug information, and keep absolute build paths
	# out of the binary. This is equivalent for callers and roughly halves the
	# size of the generated XCFramework.
	-ldflags="-s -w -buildid="
	-trimpath
	-o "$build_output"
	"$MODULE"
)
if [ "${FOXEDITOR_CLIENT_VERBOSE:-0}" = "1" ]; then
	bind_args=(-v "${bind_args[@]}")
fi

info "Binding $MODULE for $TARGETS (iOS >= $IOS_VERSION, macOS >= $MACOS_VERSION)"
# gomobile still unconditionally adds -fembed-bitcode to its cgo flags. Xcode 14
# and later no longer use Bitcode, so those sections only inflate the framework.
# Wrap the go command for this bind invocation only and remove the flag from the
# cgo environment before invoking the selected Go toolchain.
bind_bin="$BUILD_TMP/go-bin"
mkdir -p "$bind_bin"
cat > "$bind_bin/go" <<'EOF'
#!/bin/bash
for name in CGO_CFLAGS CGO_CXXFLAGS CGO_LDFLAGS; do
	value="${!name-}"
	if [ -n "$value" ]; then
		value="${value//-fembed-bitcode/}"
		export "$name=$value"
	fi
done
EOF
printf 'exec %q "$@"\n' "$GO_PATH" >> "$bind_bin/go"
chmod +x "$bind_bin/go"
(
	cd "$MOBILE_DIR"
	PATH="$bind_bin:$PATH" "$GOMOBILE_BIN" bind "${bind_args[@]}"
)

[ -d "$build_output" ] || die "gomobile did not produce $build_output"
[ -f "$build_output/Info.plist" ] || die "the generated XCFramework is missing Info.plist"

skipped="$(find "$build_output" -name '*.objc.h' -exec grep -n '// skipped ' {} + 2>/dev/null || true)"
if [ -n "$skipped" ]; then
	printf '%s\n' "$skipped" >&2
	die "gobind skipped part of the public API; adjust the exported types in agent/"
fi

mkdir -p "$(dirname "$OUTPUT")"
if [ -e "$OUTPUT" ]; then
	info "Replacing existing $OUTPUT"
	rm -rf -- "$OUTPUT"
fi
mv "$build_output" "$OUTPUT"
info "XCFramework written to $OUTPUT"
info "Add the XCFramework to the Xcode target's Frameworks, Libraries, and Embedded Content."
