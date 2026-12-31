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
# The script asks for English or Simplified Chinese on first run when an
# interactive terminal is available. In non-interactive environments use
# --lang en|zh or FOXEDITOR_LANG. Default install prefix: ~/.foxeditor/bin.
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
LANG_CODE=""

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

# normalize_language maps supported aliases to en or zh. Empty means unknown or
# unspecified.
normalize_language() {
	local value
	value="$(printf '%s' "$1" | tr '[:upper:]' '[:lower:]')"
	case "$value" in
		en|en-us|en_us|english)
			printf 'en\n'
			;;
		zh|zh-cn|zh_cn|cn|chinese|中文|简体中文)
			printf 'zh\n'
			;;
		*)
			return 1
			;;
	esac
}

# is_interactive_tty is true when the script can open the controlling terminal.
# curl | bash consumes stdin for the script itself, so prompts must use /dev/tty.
is_interactive_tty() {
	{ : </dev/tty; } 2>/dev/null
}

# say prints an English/Chinese message pair with printf-style arguments.
say() {
	local english="$1" chinese="$2"
	shift 2
	local message
	if [ "$LANG_CODE" = "zh" ]; then
		message="$chinese"
	else
		message="$english"
	fi
	if [ "$#" -gt 0 ]; then
		# shellcheck disable=SC2059
		printf "$message\n" "$@"
	else
		printf '%s\n' "$message"
	fi
}

say_err() {
	say "$@" >&2
}

# choose_language prompts on the controlling terminal, or infers the language
# from the locale when no terminal is attached.
choose_language() {
	local choice="" locale_value=""
	if is_interactive_tty; then
		printf '\nSelect language / 选择语言:\n  1) English\n  2) 简体中文\nChoice / 请选择 [1]: ' > /dev/tty || true
		if ! IFS= read -r choice < /dev/tty; then
			choice=""
		fi
		printf '\n' > /dev/tty || true
		case "$choice" in
			2|zh|zh-CN|zh-cn|zh_CN|zh_cn|cn|中文|简体中文)
				LANG_CODE="zh"
				;;
			*)
				LANG_CODE="en"
				;;
		esac
		return
	fi
	locale_value="${LC_ALL:-${LC_MESSAGES:-${LANG:-}}}"
	case "$locale_value" in
		zh*|ZH*)
			LANG_CODE="zh"
			;;
		*)
			LANG_CODE="en"
			;;
	esac
}

usage() {
	if [ "$LANG_CODE" = "zh" ]; then
		cat <<'EOF_ZH'
用法：install.sh [选项]

安装最新 foxeditor-agent 发布版本，或升级已有安装。
也可以直接通过管道交给 bash：

  curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash
  curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash -s -- --service

选项：
  --lang <en|zh>     选择脚本语言，不进入交互式选择
  --binary <路径>    安装指定的预编译二进制（始终替换）
  --prefix <目录>    安装目录（默认：~/.foxeditor/bin）
  --service          安装并启动 launchd/systemd 服务
  --no-service       不安装服务（默认）
  --from-source      从本地源码构建并安装
  --force            即使已安装目标版本也重新安装
  -h, --help         显示帮助

环境变量：
  FOXEDITOR_LANG              脚本语言（en 或 zh）；指定后跳过语言选择
  FOXEDITOR_AGENT_PREFIX      安装目录
  FOXEDITOR_AGENT_BINARY      预编译二进制路径
  FOXEDITOR_AGENT_RELEASE_URL 发布目录（默认使用官方 GitHub Releases 的 latest/download）
  FOXEDITOR_AGENT_VERSION     使用 --from-source 时嵌入的版本
  FOXEDITOR_AGENT_SHA256      下载归档的可选期望 SHA-256

升级行为：
  - 从 Release 的 VERSION 资产读取最新版本。
  - 已安装版本相同则跳过下载；本地版本更新则保留。
  - 二进制替换后，正在运行的服务会自动重启。
  - agent.json、已安装的语言服务器和其他用户数据都会保留。
  - 交互式终端会先提示选择语言；无终端时优先使用 --lang 或 FOXEDITOR_LANG，否则按系统 Locale 推断。
EOF_ZH
		return
	fi
	cat <<'EOF_EN'
Usage: install.sh [options]

Install the latest foxeditor-agent release, or upgrade an existing install.
The same command can be piped directly into bash:

  curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash
  curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash -s -- --service

Options:
  --lang <en|zh>     Select the script language and skip the interactive prompt
  --binary <path>    Install a specific prebuilt binary (always replaces)
  --prefix <dir>     Installation directory (default: ~/.foxeditor/bin)
  --service          Install and start the launchd/systemd service
  --no-service       Do not install a service (default)
  --from-source      Build and install from the local source checkout
  --force            Reinstall even when the target version is already present
  -h, --help         Show this help

Environment:
  FOXEDITOR_LANG               Script language (en or zh); skips the prompt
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
  - Interactive terminals prompt for a language first; without a terminal the
    script uses --lang or FOXEDITOR_LANG, then falls back to the system locale.
EOF_EN
}

detect_platform() {
	local os arch
	case "$(uname -s)" in
		Darwin) os="darwin" ;;
		Linux) os="linux" ;;
		*)
			say_err "error: unsupported operating system: %s" "错误：不支持的操作系统：%s" "$(uname -s)"
			exit 1
			;;
	esac
	case "$(uname -m)" in
		arm64|aarch64) arch="arm64" ;;
		x86_64|amd64) arch="amd64" ;;
		*)
			say_err "error: unsupported architecture: %s" "错误：不支持的架构：%s" "$(uname -m)"
			exit 1
			;;
	esac
	printf '%s-%s\n' "$os" "$arch"
}

verify_sha256() {
	local file="$1" expected="$2" actual
	if command -v sha256sum >/dev/null 2>&1; then
		actual="$(sha256sum "$file" | awk '{print $1}')"
	else
		actual="$(shasum -a 256 "$file" | awk '{print $1}')"
	fi
	if [ "$(printf '%s' "$actual" | tr 'A-F' 'a-f')" != "$(printf '%s' "$expected" | tr 'A-F' 'a-f')" ]; then
		say_err "error: SHA-256 mismatch for %s" "错误：%s 的 SHA-256 不匹配" "$file"
		say_err "  expected: %s" "  期望：%s" "$expected"
		say_err "  actual:   %s" "  实际：%s" "$actual"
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

	say "Downloading %s" "正在下载 %s" "$archive_url"
	if ! curl -fsSL --retry 3 "${archive_url}" -o "$archive"; then
		say_err "error: failed to download the %s release archive. Is a release published for this platform?" "错误：下载 %s 发布包失败。该平台是否已发布 Release？" "$PLATFORM"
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
		say_err "warning: no checksum available for %s; continuing without verification" "警告：%s 没有可用的校验文件，将继续但没有校验" "$archive_name"
	fi

	mkdir -p "${WORK_DIR}/extract"
	if ! tar -xzf "$archive" -C "${WORK_DIR}/extract"; then
		say_err "error: failed to extract the release archive" "错误：解压发布归档失败"
		exit 1
	fi
	if [ ! -f "${WORK_DIR}/extract/foxeditor-agent" ]; then
		say_err "error: foxeditor-agent binary not found in the release archive" "错误：发布归档中找不到 foxeditor-agent 二进制"
		exit 1
	fi
	chmod 755 "${WORK_DIR}/extract/foxeditor-agent"
	BUILT_BINARY="${WORK_DIR}/extract/foxeditor-agent"
}

# build_from_source builds the local checkout. It is only used with --from-source.
build_from_source() {
	if [ -z "$PROJECT_DIR" ] || [ ! -f "${PROJECT_DIR}/go.mod" ]; then
		say_err "error: --from-source requires running this script from a source checkout." "错误：--from-source 需要在源码目录中运行本脚本。"
		exit 1
	fi
	if ! command -v go >/dev/null 2>&1; then
		say_err "error: building from source requires Go 1.23 or newer." "错误：从源码构建需要 Go 1.23 或更新版本。"
		exit 1
	fi
	local go_version major minor
	go_version="$(go env GOVERSION 2>/dev/null || go version | awk '{print $3}')"
	major="$(printf '%s' "$go_version" | sed -E 's/^go([0-9]+)\.([0-9]+).*/\1/')"
	minor="$(printf '%s' "$go_version" | sed -E 's/^go([0-9]+)\.([0-9]+).*/\2/')"
	if ! [[ "$major" =~ ^[0-9]+$ && "$minor" =~ ^[0-9]+$ ]] || [ "$major" -lt 1 ] || { [ "$major" -eq 1 ] && [ "$minor" -lt 23 ]; }; then
		say_err "error: Go 1.23+ is required (found %s)." "错误：需要 Go 1.23+（当前为 %s）。" "$go_version"
		exit 1
	fi
	TARGET_VERSION="$(normalize_version "$SOURCE_VERSION")"
	say "Building foxeditor-agent %s for %s from source" "正在从源码构建 foxeditor-agent %s（%s）" "$TARGET_VERSION" "$PLATFORM"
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
		say_err "error: no binary to install" "错误：没有可安装的二进制"
		exit 1
	fi
	local destination="${PREFIX}/foxeditor-agent"
	if [ "$TARGET_VERSION" = "" ]; then
		TARGET_VERSION="$(binary_version "$BUILT_BINARY" || true)"
	fi
	say "Installing foxeditor-agent %s to %s" "正在安装 foxeditor-agent %s 到 %s" "$TARGET_VERSION" "$destination"
	mkdir -p "$PREFIX"
	NEW_BINARY="${PREFIX}/.foxeditor-agent.new.$$"
	install -m 755 "$BUILT_BINARY" "$NEW_BINARY"
	mv -f "$NEW_BINARY" "$destination"
	NEW_BINARY=""
	BINARY_CHANGED=1
}

install_service() {
	echo ""
	say "Installing and starting the system service..." "正在安装并启动系统服务..."
	if [ "$(uname -s)" = "Linux" ] && [ "$(id -u)" -ne 0 ]; then
		if ! command -v sudo >/dev/null 2>&1; then
			say_err "error: sudo is required to install the Linux systemd service" "错误：安装 Linux systemd 服务需要 sudo"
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
				say "Restarted LaunchAgent %s." "已重启 LaunchAgent %s。" "$LAUNCHD_LABEL"
			else
				say_err "warning: binary upgraded, but the LaunchAgent could not be restarted; run: launchctl kickstart -k %s" "警告：二进制已升级，但 LaunchAgent 重启失败；请执行：launchctl kickstart -k %s" "${domain}/${LAUNCHD_LABEL}"
			fi
		fi
	elif [ "$os" = "Linux" ]; then
		if [ -f "$SYSTEMD_PATH" ] && command -v systemctl >/dev/null 2>&1 && systemctl is-active --quiet "$SYSTEMD_UNIT" 2>/dev/null; then
			if [ "$(id -u)" -eq 0 ]; then
				systemctl restart "$SYSTEMD_UNIT"
				say "Restarted systemd service %s." "已重启 systemd 服务 %s。" "$SYSTEMD_UNIT"
			elif command -v sudo >/dev/null 2>&1 && sudo -n systemctl restart "$SYSTEMD_UNIT" 2>/dev/null; then
				say "Restarted systemd service %s." "已重启 systemd 服务 %s。" "$SYSTEMD_UNIT"
			else
				say_err "warning: binary upgraded, but the systemd service could not be restarted without a password prompt." "警告：二进制已升级，但无法在无密码提示的情况下重启 systemd 服务。"
				say_err "         Run: sudo systemctl restart %s" "         请执行：sudo systemctl restart %s" "$SYSTEMD_UNIT"
			fi
		fi
	fi
}

prepared_configuration_message() {
	local config_dir="${FOXEDITOR_HOME:-${HOME}/.foxeditor}"
	local config_file="${config_dir}/agent.json"
	if [ -f "$config_file" ]; then
		echo ""
		say "Configuration kept at %s." "已保留配置：%s。" "$config_file"
		say "Run '%s token' to show connection details." "运行 '%s token' 可查看连接信息。" "${PREFIX}/foxeditor-agent"
	else
		# The first token run generates agent.json with a random fxe_ token and
		# displays import details.
		echo ""
		say "Prepared configuration and connection details:" "已准备配置与连接信息："
		"${PREFIX}/foxeditor-agent" token
	fi
}

show_path_hint() {
	case ":${PATH}:" in
		*":${PREFIX}:"*) ;;
		*)
			echo ""
			say "Add %s to PATH if you want to invoke foxeditor-agent directly:" "如需直接执行 foxeditor-agent，请把 %s 加入 PATH：" "$PREFIX"
			echo "  export PATH=\"${PREFIX}:\$PATH\""
			;;
	esac
}

# ---------------------------------------------------------------------------
# Language selection and argument parsing
# ---------------------------------------------------------------------------

# Pre-scan --lang so that the language prompt (or --help) is presented in the
# requested language. Full validation still happens in the parsing loop below.
LANG_RAW=""
LANG_ARG_SET=0
previous_arg=""
for arg in "$@"; do
	case "$arg" in
		--lang=*)
			LANG_RAW="${arg#*=}"
			LANG_ARG_SET=1
			;;
	esac
	if [ "$previous_arg" = "--lang" ]; then
		LANG_RAW="$arg"
		LANG_ARG_SET=1
	fi
	previous_arg="$arg"
done
if [ "$LANG_ARG_SET" -eq 0 ]; then
	LANG_RAW="${FOXEDITOR_LANG:-}"
fi
if [ -n "$LANG_RAW" ]; then
	if ! LANG_CODE="$(normalize_language "$LANG_RAW")"; then
		printf 'error: unsupported language: %s (use en or zh)\n错误：不支持的语言：%s（请使用 en 或 zh）\n' "$LANG_RAW" "$LANG_RAW" >&2
		exit 2
	fi
else
	choose_language
fi

while [ "$#" -gt 0 ]; do
	case "$1" in
		--lang)
			[ "$#" -ge 2 ] || { say_err "error: --lang requires en or zh" "错误：--lang 需要 en 或 zh"; exit 2; }
			if ! LANG_CODE="$(normalize_language "$2")"; then
				say_err "error: unsupported language: %s (use en or zh)" "错误：不支持的语言：%s（请使用 en 或 zh）" "$2"
				exit 2
			fi
			shift 2
			;;
		--lang=*)
			lang_value="${1#*=}"
			if ! LANG_CODE="$(normalize_language "$lang_value")"; then
				say_err "error: unsupported language: %s (use en or zh)" "错误：不支持的语言：%s（请使用 en 或 zh）" "$lang_value"
				exit 2
			fi
			shift
			;;
		--binary)
			[ "$#" -ge 2 ] || { say_err "error: --binary requires a path" "错误：--binary 需要一个路径"; exit 2; }
			EXPLICIT_BINARY="$2"
			shift 2
			;;
		--prefix)
			[ "$#" -ge 2 ] || { say_err "error: --prefix requires a directory" "错误：--prefix 需要一个目录"; exit 2; }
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
			say_err "error: unknown option: %s" "错误：未知选项：%s" "$1"
			usage >&2
			exit 2
			;;
	esac
done

if [ -n "$EXPLICIT_BINARY" ] && [ "$FROM_SOURCE" -eq 1 ]; then
	say_err "error: --binary and --from-source cannot be used together" "错误：--binary 与 --from-source 不能同时使用"
	exit 2
fi
if ! command -v curl >/dev/null 2>&1; then
	say_err "error: curl is required" "错误：需要 curl"
	exit 1
fi
if ! command -v tar >/dev/null 2>&1; then
	say_err "error: tar is required" "错误：需要 tar"
	exit 1
fi

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/foxeditor-agent-install.XXXXXX")"
PLATFORM="$(detect_platform)"
SKIP_BINARY=0
SKIP_REASON_EN=""
SKIP_REASON_ZH=""
INSTALLED="$(installed_version || true)"

if [ -n "$EXPLICIT_BINARY" ]; then
	if [ ! -f "$EXPLICIT_BINARY" ]; then
		say_err "error: binary not found: %s" "错误：找不到二进制：%s" "$EXPLICIT_BINARY"
		exit 1
	fi
	BUILT_BINARY="$EXPLICIT_BINARY"
	TARGET_VERSION="$(binary_version "$BUILT_BINARY" || true)"
elif [ -n "${FOXEDITOR_AGENT_BINARY:-}" ]; then
	if [ ! -f "${FOXEDITOR_AGENT_BINARY}" ]; then
		say_err "error: binary not found: %s" "错误：找不到二进制：%s" "${FOXEDITOR_AGENT_BINARY}"
		exit 1
	fi
	BUILT_BINARY="${FOXEDITOR_AGENT_BINARY}"
	TARGET_VERSION="$(binary_version "$BUILT_BINARY" || true)"
elif [ "$FROM_SOURCE" -eq 1 ]; then
	build_from_source
else
	BASE="${RELEASE_BASE:-$OFFICIAL_RELEASE_URL}"
	BASE="${BASE%/}"
	TARGET_VERSION="$(release_version "$BASE")"
	if [ "$FORCE" -eq 0 ] && [ -n "$TARGET_VERSION" ] && [ -n "$INSTALLED" ]; then
		if [ "$(normalize_version "$INSTALLED")" = "$(normalize_version "$TARGET_VERSION")" ]; then
			SKIP_BINARY=1
			SKIP_REASON_EN="already up to date"
			SKIP_REASON_ZH="已是最新版本"
		else
			installed_core="$(version_core "$INSTALLED")"
			target_core="$(version_core "$TARGET_VERSION")"
			if is_numeric_core "$installed_core" && is_numeric_core "$target_core"; then
				if [ "$(compare_cores "$installed_core" "$target_core")" -gt 0 ]; then
					SKIP_BINARY=1
					SKIP_REASON_EN="installed version is newer than the latest release"
					SKIP_REASON_ZH="已安装版本比最新发布版本更新"
				fi
			fi
		fi
	fi
	if [ "$SKIP_BINARY" -eq 0 ]; then
		download_release "$BASE"
		downloaded_version="$(binary_version "$BUILT_BINARY" || true)"
		if [ -n "$TARGET_VERSION" ] && [ -n "$downloaded_version" ] && [ "$(normalize_version "$downloaded_version")" != "$(normalize_version "$TARGET_VERSION")" ]; then
			say_err "error: downloaded binary version %s does not match release version %s" "错误：下载的二进制版本 %s 与发布版本 %s 不一致" "$downloaded_version" "$TARGET_VERSION"
			exit 1
		fi
		if [ -z "$TARGET_VERSION" ] && [ -n "$downloaded_version" ]; then
			TARGET_VERSION="$downloaded_version"
		fi
	fi
fi

if [ "$SKIP_BINARY" -eq 1 ]; then
	if [ "$LANG_CODE" = "zh" ]; then
		skip_reason="$SKIP_REASON_ZH"
	else
		skip_reason="$SKIP_REASON_EN"
	fi
	say "foxeditor-agent %s installed; skipping binary download (%s)." "已安装 foxeditor-agent %s；跳过二进制下载（%s）。" "$INSTALLED" "$skip_reason"
	if [ "$FORCE" -eq 0 ] && [ -n "$INSTALLED" ]; then
		target_display="${TARGET_VERSION:-unknown}"
		if [ -z "$TARGET_VERSION" ] && [ "$LANG_CODE" = "zh" ]; then
			target_display="未知"
		fi
		say "Latest release: %s. Use --force to reinstall." "最新版本：%s。使用 --force 可重新安装。" "$target_display"
	fi
else
	install_binary
	installed_line="$("${PREFIX}/foxeditor-agent" version 2>/dev/null | head -1 || true)"
	say "Installed version: %s" "已安装版本：%s" "$installed_line"
fi

prepared_configuration_message

if [ "$INSTALL_SERVICE" -eq 1 ]; then
	install_service
elif [ "$BINARY_CHANGED" -eq 1 ]; then
	restart_service_if_running
fi

show_path_hint

echo ""
say "Done. Run '%s doctor' to inspect the environment." "完成。运行 '%s doctor' 检查环境。" "${PREFIX}/foxeditor-agent"
