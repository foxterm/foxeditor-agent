#!/usr/bin/env bash
# FoxEditor Agent installer and upgrader.
# Official repository: https://github.com/foxterm/foxeditor-agent
#
# Typical one-line install/upgrade (does not require a source checkout or Go):
#   curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash
#
# Install/restart the system service as well:
#   curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash -s -- --service
#
# Re-running the one-liner upgrades an existing installation when the latest
# GitHub Release is newer. Existing configuration is never overwritten.
#
# Source build (developer checkout):
#   scripts/install.sh --from-source [--service]
#
# By default, installs to ~/.foxeditor/bin/foxeditor-agent.
set -euo pipefail

REPO_URL="https://github.com/foxterm/foxeditor-agent"
OFFICIAL_RELEASE_URL="${REPO_URL}/releases/latest/download"
LAUNCHD_LABEL="app.foxterm.foxeditor.agent"
LAUNCHD_PLIST_REL="Library/LaunchAgents/app.foxterm.foxeditor.agent.plist"
SYSTEMD_UNIT="foxeditor-agent.service"
SYSTEMD_PATH="/etc/systemd/system/foxeditor-agent.service"

PREFIX="${FOXEDITOR_AGENT_PREFIX:-${HOME}/.foxeditor/bin}"
INSTALL_SERVICE=0
FORCE=0
FROM_SOURCE=0
EXPLICIT_BINARY=""
RELEASE_BASE="${FOXEDITOR_AGENT_RELEASE_URL:-}"
SOURCE_VERSION="${FOXEDITOR_AGENT_VERSION:-0.1.0}"
BINARY_CHANGED=0
BUILT_BINARY=""
TARGET_VERSION=""

SELF="${BASH_SOURCE[0]:-}"
if [ -n "$SELF" ] && [ -f "$SELF" ]; then
	PROJECT_DIR="$(cd "$(dirname "$SELF")/.." && pwd)"
else
	PROJECT_DIR=""
fi

WORK_DIR=""
NEW_BINARY=""
cleanup() {
	if [ -n "$NEW_BINARY" ]; then
		rm -f "$NEW_BINARY"
	fi
	if [ -n "$WORK_DIR" ]; then
		rm -rf "$WORK_DIR"
	fi
}
trap cleanup EXIT

usage() {
	cat <<'EOF'
Usage: install.sh [options]

Install the latest foxeditor-agent release, or upgrade an existing install.
The same command can be piped directly into bash:

  curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash
  curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash -s -- --service

Options:
  --binary <path>    Install a specific prebuilt binary (always replaces)
  --prefix <dir>     Installation directory (default: ~/.foxeditor/bin)
  --service          Install and start the launchd/systemd service
  --no-service       Do not install a service (default)
  --from-source      Build and install from the local source checkout
  --force            Reinstall even when the target version is already present
  -h, --help         Show this help

Environment:
  FOXEDITOR_AGENT_PREFIX       Installation directory
  FOXEDITOR_AGENT_BINARY       Prebuilt binary path
  FOXEDITOR_AGENT_RELEASE_URL  Release directory (defaults to the official
                               GitHub Releases latest/download directory)
  FOXEDITOR_AGENT_VERSION      Version for --from-source builds
  FOXEDITOR_AGENT_SHA256       Optional expected SHA-256 for a downloaded archive

Upgrade behaviour:
  - The latest release version is read from the release's VERSION asset.
  - If the installed version already matches, the download is skipped.
  - If the installed version is newer than the latest release, it is kept.
  - An existing running service is restarted after the binary is replaced.
  - agent.json, installed language servers and other user data are preserved.
EOF
}

while [ "$#" -gt 0 ]; do
	case "$1" in
		--binary)
			[ "$#" -ge 2 ] || { echo "error: --binary requires a path" >&2; exit 2; }
			EXPLICIT_BINARY="$2"
			shift 2
			;;
		--prefix)
			[ "$#" -ge 2 ] || { echo "error: --prefix requires a directory" >&2; exit 2; }
			PREFIX="$2"
			shift 2
			;;
		--service)
			INSTALL_SERVICE=1
			shift
			;;
		--no-service)
			INSTALL_SERVICE=0
			shift
			;;
		--from-source)
			FROM_SOURCE=1
			shift
			;;
		--force)
			FORCE=1
			shift
			;;
		-h|--help)
			usage
			exit 0
			;;
		*)
			echo "error: unknown option: $1" >&2
			usage >&2
			exit 2
			;;
	esac
done

if [ -n "$EXPLICIT_BINARY" ] && [ "$FROM_SOURCE" -eq 1 ]; then
	echo "error: --binary and --from-source cannot be used together" >&2
	exit 2
fi

if ! command -v curl >/dev/null 2>&1; then
	echo "error: curl is required" >&2
	exit 1
fi
if ! command -v tar >/dev/null 2>&1; then
	echo "error: tar is required" >&2
	exit 1
fi

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/foxeditor-agent-install.XXXXXX")"

# Detect the platform identifier; it must match the Makefile archive naming.
detect_platform() {
	local os arch
	case "$(uname -s)" in
		Darwin) os="darwin" ;;
		Linux) os="linux" ;;
		*) echo "error: unsupported operating system: $(uname -s)" >&2; exit 1 ;;
	esac
	case "$(uname -m)" in
		arm64|aarch64) arch="arm64" ;;
		x86_64|amd64) arch="amd64" ;;
		*) echo "error: unsupported architecture: $(uname -m)" >&2; exit 1 ;;
	esac
	printf '%s-%s\n' "$os" "$arch"
}

PLATFORM="$(detect_platform)"

verify_sha256() {
	local file="$1" expected="$2" actual
	if command -v sha256sum >/dev/null 2>&1; then
		actual="$(sha256sum "$file" | awk '{print $1}')"
	else
		actual="$(shasum -a 256 "$file" | awk '{print $1}')"
	fi
	if [ "$(printf '%s' "$actual" | tr 'A-F' 'a-f')" != "$(printf '%s' "$expected" | tr 'A-F' 'a-f')" ]; then
		echo "error: SHA-256 mismatch for $file" >&2
		echo "  expected: $expected" >&2
		echo "  actual:   $actual" >&2
		return 1
	fi
}

# normalize_version strips a leading v and surrounding whitespace.
normalize_version() {
	local value="$1"
	value="${value#"${value%%[![:space:]]*}"}"
	value="${value%"${value##*[![:space:]]}"}"
	value="${value#v}"
	printf '%s\n' "$value"
}

# version_core returns the numeric major.minor.patch prefix used for ordering.
version_core() {
	local value
	value="$(normalize_version "$1")"
	value="${value%%-*}"
	value="${value%%+*}"
	printf '%s\n' "$value"
}

is_numeric_core() {
	[[ "$1" =~ ^[0-9]+(\.[0-9]+){0,2}$ ]]
}

# compare_cores prints -1, 0 or 1 for two numeric version cores.
compare_cores() {
	awk -v a="$1" -v b="$2" 'BEGIN {
		na = split(a, A, ".");
		nb = split(b, B, ".");
		for (i = 1; i <= 3; i++) {
			x = (i <= na ? A[i] + 0 : 0);
			y = (i <= nb ? B[i] + 0 : 0);
			if (x < y) { print -1; exit }
			if (x > y) { print 1; exit }
		}
		print 0;
	}'
}

# binary_version reads the version token printed by "foxeditor-agent version".
binary_version() {
	local binary="$1" output
	output="$("$binary" version 2>/dev/null | head -1 || true)"
	printf '%s\n' "$output" | awk '$1 == "foxeditor-agent" && NF >= 2 { print $2; exit }'
}

installed_version() {
	local binary="${PREFIX}/foxeditor-agent"
	[ -x "$binary" ] || return 1
	local value
	value="$(binary_version "$binary" || true)"
	[ -n "$value" ] || return 1
	printf '%s\n' "$value"
}

# release_version returns the version advertised by the release directory.
# It prefers the VERSION asset (uploaded by the release workflow) and falls
# back to the latest GitHub release tag for the official repository.
release_version() {
	local base="$1" version=""
	version="$(curl -fsSL --retry 2 --max-time 30 "${base}/VERSION" 2>/dev/null | head -1 | tr -d '[:space:]' || true)"
	if [ -z "$version" ] && [ "$base" = "$OFFICIAL_RELEASE_URL" ]; then
		local final_url
		final_url="$(curl -fsSL -o /dev/null -w '%{url_effective}' "${REPO_URL}/releases/latest" 2>/dev/null || true)"
		case "$final_url" in
			*/releases/tag/*)
				version="${final_url##*/}"
				;;
		esac
	fi
	normalize_version "$version"
}

# download_release downloads, verifies and extracts the release archive.
download_release() {
	local base="${1%/}"
	local archive_name="foxeditor-agent-${PLATFORM}.tar.gz"
	local archive="${WORK_DIR}/${archive_name}"
	local archive_url="${base}/${archive_name}"
	local checksum_url="${archive_url}.sha256"

	echo "Downloading ${archive_url}"
	if ! curl -fsSL --retry 3 "${archive_url}" -o "$archive"; then
		echo "error: failed to download the ${PLATFORM} release archive. Is a release published for this platform?" >&2
		exit 1
	fi

	if [ -n "${FOXEDITOR_AGENT_SHA256:-}" ]; then
		verify_sha256 "$archive" "$FOXEDITOR_AGENT_SHA256"
	elif curl -fsSL --retry 3 "$checksum_url" -o "${WORK_DIR}/${archive_name}.sha256" 2>/dev/null; then
		# The checksum line contains the archive basename, so verify from the
		# directory that contains that basename.
		(
			cd "$WORK_DIR"
			if command -v sha256sum >/dev/null 2>&1; then
				sha256sum -c "${archive_name}.sha256"
			else
				shasum -a 256 -c "${archive_name}.sha256"
			fi
		)
	else
		echo "warning: no checksum available for ${archive_name}; continuing without verification" >&2
	fi

	mkdir -p "${WORK_DIR}/extract"
	tar -xzf "$archive" -C "${WORK_DIR}/extract"
	if [ ! -f "${WORK_DIR}/extract/foxeditor-agent" ]; then
		echo "error: foxeditor-agent binary not found in the release archive" >&2
		exit 1
	fi
	chmod 755 "${WORK_DIR}/extract/foxeditor-agent"
	BUILT_BINARY="${WORK_DIR}/extract/foxeditor-agent"
}

# build_from_source builds the local checkout. It is only used with --from-source.
build_from_source() {
	if [ -z "$PROJECT_DIR" ] || [ ! -f "${PROJECT_DIR}/go.mod" ]; then
		echo "error: --from-source requires running this script from a source checkout." >&2
		exit 1
	fi
	if ! command -v go >/dev/null 2>&1; then
		echo "error: building from source requires Go 1.23 or newer." >&2
		exit 1
	fi
	local go_version major minor
	go_version="$(go env GOVERSION 2>/dev/null || go version | awk '{print $3}')"
	major="$(printf '%s' "$go_version" | sed -E 's/^go([0-9]+)\.([0-9]+).*/\1/')"
	minor="$(printf '%s' "$go_version" | sed -E 's/^go([0-9]+)\.([0-9]+).*/\2/')"
	if ! [[ "$major" =~ ^[0-9]+$ && "$minor" =~ ^[0-9]+$ ]] || [ "$major" -lt 1 ] || { [ "$major" -eq 1 ] && [ "$minor" -lt 23 ]; }; then
		echo "error: Go 1.23+ is required (found ${go_version})." >&2
		exit 1
	fi
	TARGET_VERSION="$(normalize_version "$SOURCE_VERSION")"
	echo "Building foxeditor-agent ${TARGET_VERSION} for ${PLATFORM} from source"
	(
		cd "$PROJECT_DIR"
		CGO_ENABLED=0 go build -trimpath \
			-ldflags "-s -w -X main.version=${TARGET_VERSION}" \
			-o "${WORK_DIR}/foxeditor-agent" ./cmd/agent
	)
	BUILT_BINARY="${WORK_DIR}/foxeditor-agent"
}

# install_binary atomically replaces the installed binary.
install_binary() {
	if [ ! -f "$BUILT_BINARY" ]; then
		echo "error: no binary to install" >&2
		exit 1
	fi
	local destination="${PREFIX}/foxeditor-agent"
	if [ "$TARGET_VERSION" = "" ]; then
		TARGET_VERSION="$(binary_version "$BUILT_BINARY" || true)"
	fi
	echo "Installing foxeditor-agent ${TARGET_VERSION:-unknown} to ${destination}"
	mkdir -p "$PREFIX"
	NEW_BINARY="${PREFIX}/.foxeditor-agent.new.$$"
	install -m 755 "$BUILT_BINARY" "$NEW_BINARY"
	mv -f "$NEW_BINARY" "$destination"
	NEW_BINARY=""
	BINARY_CHANGED=1
}

install_service() {
	echo ""
	echo "Installing and starting the system service..."
	if [ "$(uname -s)" = "Linux" ] && [ "$(id -u)" -ne 0 ]; then
		if ! command -v sudo >/dev/null 2>&1; then
			echo "error: sudo is required to install the Linux systemd service" >&2
			exit 1
		fi
		sudo "${PREFIX}/foxeditor-agent" service install
	else
		"${PREFIX}/foxeditor-agent" service install
	fi
}

# restart_service_if_running restarts an already-loaded service so an upgrade
# takes effect without requiring the user to run another command.
restart_service_if_running() {
	local os
	os="$(uname -s)"
	if [ "$os" = "Darwin" ]; then
		local domain
		domain="gui/$(id -u)"
		if [ -f "${HOME}/${LAUNCHD_PLIST_REL}" ] && launchctl print "${domain}/${LAUNCHD_LABEL}" >/dev/null 2>&1; then
			if launchctl kickstart -k "${domain}/${LAUNCHD_LABEL}" >/dev/null 2>&1; then
				echo "Restarted LaunchAgent ${LAUNCHD_LABEL}."
			else
				echo "warning: binary upgraded, but the LaunchAgent could not be restarted; run: launchctl kickstart -k ${domain}/${LAUNCHD_LABEL}" >&2
			fi
		fi
	elif [ "$os" = "Linux" ]; then
		if [ -f "$SYSTEMD_PATH" ] && command -v systemctl >/dev/null 2>&1 && systemctl is-active --quiet "$SYSTEMD_UNIT" 2>/dev/null; then
			if [ "$(id -u)" -eq 0 ]; then
				systemctl restart "$SYSTEMD_UNIT"
				echo "Restarted systemd service ${SYSTEMD_UNIT}."
			elif command -v sudo >/dev/null 2>&1 && sudo -n systemctl restart "$SYSTEMD_UNIT" 2>/dev/null; then
				echo "Restarted systemd service ${SYSTEMD_UNIT}."
			else
				echo "warning: binary upgraded, but the systemd service could not be restarted without a password prompt." >&2
				echo "         Run: sudo systemctl restart ${SYSTEMD_UNIT}" >&2
			fi
		fi
	fi
}

prepared_configuration_message() {
	local config_dir="${FOXEDITOR_HOME:-${HOME}/.foxeditor}"
	local config_file="${config_dir}/agent.json"
	if [ -f "$config_file" ]; then
		echo ""
		echo "Configuration kept at ${config_file}."
		echo "Run '${PREFIX}/foxeditor-agent token' to show connection details."
	else
		# The first token run generates agent.json with a random fxe_ token and
		# displays import details.
		echo ""
		echo "Prepared configuration and connection details:"
		"${PREFIX}/foxeditor-agent" token
	fi
}

show_path_hint() {
	case ":${PATH}:" in
		*":${PREFIX}:"*) ;;
		*)
			echo ""
			echo "Add ${PREFIX} to PATH if you want to invoke foxeditor-agent directly:"
			echo "  export PATH=\"${PREFIX}:\$PATH\""
			;;
	esac
}

SKIP_BINARY=0
SKIP_REASON=""
INSTALLED="$(installed_version || true)"

if [ -n "$EXPLICIT_BINARY" ]; then
	if [ ! -f "$EXPLICIT_BINARY" ]; then
		echo "error: binary not found: $EXPLICIT_BINARY" >&2
		exit 1
	fi
	BUILT_BINARY="$EXPLICIT_BINARY"
	TARGET_VERSION="$(binary_version "$BUILT_BINARY" || true)"
elif [ -n "${FOXEDITOR_AGENT_BINARY:-}" ]; then
	if [ ! -f "${FOXEDITOR_AGENT_BINARY}" ]; then
		echo "error: binary not found: ${FOXEDITOR_AGENT_BINARY}" >&2
		exit 1
	fi
	BUILT_BINARY="${FOXEDITOR_AGENT_BINARY}"
	TARGET_VERSION="$(binary_version "$BUILT_BINARY" || true)"
elif [ "$FROM_SOURCE" -eq 1 ]; then
	build_from_source
else
	BASE="${RELEASE_BASE:-$OFFICIAL_RELEASE_URL}"
	TARGET_VERSION="$(release_version "$BASE")"
	if [ "$FORCE" -eq 0 ] && [ -n "$TARGET_VERSION" ] && [ -n "$INSTALLED" ]; then
		if [ "$(normalize_version "$INSTALLED")" = "$(normalize_version "$TARGET_VERSION")" ]; then
			SKIP_BINARY=1
			SKIP_REASON="already up to date"
		else
			installed_core="$(version_core "$INSTALLED")"
			target_core="$(version_core "$TARGET_VERSION")"
			if is_numeric_core "$installed_core" && is_numeric_core "$target_core"; then
				if [ "$(compare_cores "$installed_core" "$target_core")" -gt 0 ]; then
					SKIP_BINARY=1
					SKIP_REASON="installed version is newer than the latest release"
				fi
			fi
		fi
	fi
	if [ "$SKIP_BINARY" -eq 0 ]; then
		download_release "$BASE"
		downloaded_version="$(binary_version "$BUILT_BINARY" || true)"
		if [ -n "$TARGET_VERSION" ] && [ -n "$downloaded_version" ] && [ "$(normalize_version "$downloaded_version")" != "$(normalize_version "$TARGET_VERSION")" ]; then
			echo "error: downloaded binary version ${downloaded_version} does not match release version ${TARGET_VERSION}" >&2
			exit 1
		fi
		if [ -z "$TARGET_VERSION" ] && [ -n "$downloaded_version" ]; then
			TARGET_VERSION="$downloaded_version"
		fi
	fi
fi

if [ "$SKIP_BINARY" -eq 1 ]; then
	echo "foxeditor-agent ${INSTALLED} installed; skipping binary download (${SKIP_REASON})."
	if [ "$FORCE" -eq 0 ] && [ -n "$INSTALLED" ]; then
		echo "Latest release: ${TARGET_VERSION:-(unknown)}. Use --force to reinstall."
	fi
else
	install_binary
	echo "Installed version: $("${PREFIX}/foxeditor-agent" version 2>/dev/null | head -1 || true)"
fi

prepared_configuration_message

if [ "$INSTALL_SERVICE" -eq 1 ]; then
	install_service
elif [ "$BINARY_CHANGED" -eq 1 ]; then
	restart_service_if_running
fi

show_path_hint

echo ""
echo "Done. Run '${PREFIX}/foxeditor-agent doctor' to inspect the environment."
