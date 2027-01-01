# FoxEditor Agent

[English](README.md) | **简体中文**

仓库地址：[github.com/foxterm/foxeditor-agent](https://github.com/foxterm/foxeditor-agent)

[![CI](https://github.com/foxterm/foxeditor-agent/actions/workflows/ci.yml/badge.svg)](https://github.com/foxterm/foxeditor-agent/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/foxterm/foxeditor-agent)](https://github.com/foxterm/foxeditor-agent/releases)

FoxEditor Agent 是 FoxEditor 原生代码编辑器的本机回环伴随进程。FoxEditor 自行实现文件系统、搜索与 Git 功能；Agent 只提供需要访问本机进程环境的本地服务，通过一条经过 Token 认证的 QUIC 连接在 `127.0.0.1` 上多路复用三项能力：

1. `system` —— 鉴权握手、主机信息、功能开关、实时进程负载与环境体检。
2. `lsp` —— 多工作区、多语言的 LSP 3.17 `stdio` 进程池，以及在 `~/.foxeditor/lsp/` 中安装和管理语言服务器。
3. `terminal` —— 完整的交互式 PTY 会话，支持 `TIOCSWINSZ` 动态调整窗口。

支持 **macOS（`darwin`）与 Linux 的 `amd64`、`arm64`**，以纯 Go 静态二进制交付（`CGO_ENABLED=0`），直接依赖 `quic-go`、`msgp`、`fsnotify`、`creack/pty`。它只监听回环地址，不提供 LAN 监听、mDNS 发现、隧道/端口转发或远程配置档。

## 目录

- [环境要求](#环境要求)
- [快速开始](#快速开始)
- [安全模型](#安全模型)
- [CLI 参考](#cli-参考)
- [配置](#配置)
- [环境变量](#环境变量)
- [QUIC 协议](#quic-协议)
  - [连接与信封](#连接与信封)
  - [system 通道](#system-通道)
  - [lsp 通道](#lsp-通道)
  - [terminal 通道](#terminal-通道)
- [Go Mobile 客户端 SDK](#go-mobile-客户端-sdk)
- [错误码对照](#错误码对照)
- [语言服务器注册表](#语言服务器注册表)
- [系统服务](#系统服务)
- [停止与卸载](#停止与卸载)
- [安装脚本](#安装脚本)
- [构建与测试](#构建与测试)
- [项目结构](#项目结构)
- [故障排查](#故障排查)
- [许可证](#许可证)

## 环境要求

- 从源码构建或使用 `--from-source` 需要 Go **1.26 或更新版本**；Release 与预编译二进制安装不需要 Go。
- Go Mobile 客户端 SDK 还需要 macOS、完整 Xcode，以及 Go **1.26 或更新版本**；守护进程与根模块同样使用 Go 1.26 构建。
- macOS 或 Linux，`amd64` 或 `arm64`。
- 运行时依赖取决于你安装和运行的语言服务器：
  - `go` 工具链：安装 `gopls`。
  - `Node.js` 与 `npm`：安装可选的 Node 服务器（PHP、Bash、YAML、JSON、HTML、CSS、Markdown、Dockerfile、Vue、Svelte、GraphQL、Prisma、Vimscript 与 SQL）。六个原生服务器（Go、TypeScript、Python/`ty`、Rust、clangd 与 LuaLS）不需要 Node.js。
  - 网络访问：下载 GitHub Releases（Rust、ty、clangd、LuaLS）、TypeScript 官方平台包与 npm 包。

守护进程本身运行时不依赖 Go 或 Node.js；这些工具链只在安装需要它们的语言服务器时被调用。

## 快速开始

### 一行命令安装与升级

```bash
curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash
```

在同一条命令中安装并启动系统服务：

```bash
curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash -s -- --service
```

在交互式终端中，安装脚本会先让你选择脚本语言（English 或 简体中文），再选择安装方式：预编译二进制、源码编译或最新 Release。提示通过 `/dev/tty` 读写，因此 `curl … | bash` 管道方式同样可以交互选择。无人值守场景请传入 `--lang en|zh` 或设置 `FOXEDITOR_LANG`，并用 `--binary`/`--from-source`/`--release` 或对应环境变量选择安装方式；无终端且未指定安装方式选项或环境变量时，若在包含 `dist/foxeditor-agent-<platform>` 的源码目录中运行则使用该二进制，否则使用最新 Release。

使用 Release 方式时，安装脚本会识别 macOS/Linux 与 amd64/arm64，下载当前平台的最新 GitHub Release，校验 SHA-256 后安装到 `~/.foxeditor/bin/foxeditor-agent`。再次执行同一条命令即可升级：脚本把已安装版本与 Release 的 `VERSION` 资产比较，已是最新时跳过下载，替换二进制后重启正在运行的服务。已有的 `agent.json`、已安装的语言服务器和其他用户数据都会保留。预编译二进制可通过 `--binary <路径|URL>` 安装；源码编译使用 `--from-source`（本地源码目录，管道运行时会自动克隆仓库）。

Release 或预编译二进制安装不需要 Go 工具链。全新安装会输出连接信息；后续执行会保留已有配置，可用 `foxeditor-agent token` 查看连接信息。

### Homebrew

Homebrew 通过自定义 Tap `foxterm/homebrew-tap` 复用预编译 Release 归档。Tap 被 Release 填充后，可直接执行：

```bash
brew install foxterm/tap/foxeditor-agent
```

该命令会自动添加 Tap，并且只信任这个 Formula。Homebrew 6 及以上要求第三方 Tap 显式信任。若想使用短命令 `brew install foxeditor-agent`，请先添加并信任 Formula：

```bash
brew tap foxterm/tap
brew trust --formula foxterm/tap/foxeditor-agent
brew install foxeditor-agent
```

`foxterm/homebrew-tap` 通过自己的 GitHub Actions 工作流从最新 Release 同步 Formula，见 [Homebrew Tap](#homebrew-tap)。若既没有 Tap 也不做 trust，则只有 Formula 被 `homebrew-core` 收录后，裸 `brew install foxeditor-agent` 才能工作；本项目目前不提供 core Formula。

Formula 只会把二进制安装到 Homebrew 的 `bin` 目录，不会创建或启动服务。安装后请执行 `foxeditor-agent token`，再执行 `foxeditor-agent start`（或 `foxeditor-agent service install`）。

服务安装后，Homebrew 升级会自动生效：服务定义记录 Homebrew 的稳定 `opt` 路径，Agent 在可执行文件被替换后会重新执行自身。在 v0.3.1 之前安装的服务需要执行一次 `foxeditor-agent service install` 来启用这一机制。

### 从源码构建并运行

```bash
git clone https://github.com/foxterm/foxeditor-agent.git
cd foxeditor-agent
make build
./bin/foxeditor-agent token
./bin/foxeditor-agent start
```

首次执行 `token` 会创建 `~/.foxeditor/agent.json`，并输出：

```text
Host: 127.0.0.1
Port: 58920
Token: fxe_<64 位十六进制字符>
URI: foxeditor://connect?host=127.0.0.1&port=58920&token=fxe_<64 位十六进制字符>
```

把 URI 粘贴到 FoxEditor，或手动填写主机、端口与 Token。请仅在 FoxEditor 中打开该 URI，因为它包含访问密钥。

`start` 在前台运行守护进程，监听 `127.0.0.1:58920`（QUIC/TLS）。`host` 必须保持回环地址；`--host` 与 `--port` 会覆盖写入 `agent.json` 的值。不存在 LAN 监听或发现端点。

```bash
# 环境体检
./bin/foxeditor-agent doctor

# 管理语言服务器
./bin/foxeditor-agent lsp list
./bin/foxeditor-agent lsp install typescript
./bin/foxeditor-agent lsp install go
```

如需通过安装器把本地构建安装到 `~/.foxeditor/bin`，请运行 `./scripts/install.sh --from-source [--service]`（需要 Go 1.26+）。已编译好的二进制可通过 `./scripts/install.sh --binary <路径|URL>` 安装。

## 安全模型

- **双向 Token 握手。** QUIC/TLS 1.3 握手后，客户端在控制流上执行 `AuthHello → AuthChallenge → AuthFinish`，双方证明自己知道访问 Token。Token 本身从不在链路上传输，只发送由它派生、绑定到 QUIC 连接 TLS exporter 的 HMAC 证明。
- **随机密钥。** 自动生成的 Token 为 `fxe_` 加 32 个密码学随机字节的小写十六进制编码（256 位）。
- **文件权限。** 读取与保存都会将 `agent.json` 收紧到 `0600`，配置目录收紧到 `0700`。
- **暴力破解防护。** 同一来源 IP 连续五次认证失败会被锁定 60 秒；失败次数按 QUIC 对端地址统计，不信任转发头。
- **仅回环监听。** 监听地址只能是 `127.0.0.1`、`::1` 或 `localhost`；非回环 `host` 会被校验拒绝。所有连接仍使用 QUIC/TLS 1.3 与 Token 认证，不存在明文回环例外。
- **本机 TLS 身份。** 服务器证书是 `~/.foxeditor/tls/` 下的自签名 ECDSA 证书；Token 双向证明是信任锚，该身份在升级后保留。
- **Token 权限很大。** 持有 Token 可以通过 `terminal` 以 Agent 用户身份执行交互命令，并通过 `lsp` 启动语言服务器；终端进程没有沙箱隔离。请像对待 SSH 私钥一样对待 Token。
- **轮换。** `foxeditor-agent token --rotate` 写入新 Token；运行中的 Agent 监听 `agent.json`，切换到新 Token 并关闭使用旧 Token 的已认证连接。
- **功能开关。** `enable_lsp`、`enable_terminal` 可关闭对应通道，请求会收到 `feature_disabled`；`system` 始终可用。语言服务器安装与管理跟随 `enable_lsp`。已移除的旧字段（如 `enable_fs`、`lan`、`mdns`）会被忽略。
- **连接保活。** QUIC 每 15 秒发送保活包，空闲超时 60 秒；连接丢失会触发清理。

Agent 只暴露一个 QUIC 端点：默认 `127.0.0.1:58920`，只能改为其他回环地址与端口。

TLS 身份：

- 首次启动会写入 `~/.foxeditor/tls/server.crt` 与 `server.key`（ECDSA P-256、自签名、10 年、私钥 `0600`）。
- 证书 SAN 包含主机名、`localhost`、`127.0.0.1` 与 `::1`。
- 删除两个文件即可轮换身份；本机客户端依赖 Token 握手，不需要更新发现信息。

## CLI 参考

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

| 命令 | 行为 |
| --- | --- |
| `start` | 在前台运行回环 QUIC 端点，并优雅处理 `SIGINT`/`SIGTERM`。`--host` 必须是回环地址。显式 `--host`/`--port` 会写入 `agent.json`，之后 `token` 会输出匹配的连接信息。`--auto-restart` 会监视可执行文件，文件被替换时原地重新执行；服务定义会自动启用。 |
| `token` | 输出回环 `Host`、`Port`、`Token` 与导入 `URI`；首次使用时会创建配置文件。 |
| `token --rotate` | 生成并保存新 Token。运行中的 Agent 会自动重新加载，并关闭旧连接。 |
| `lsp list` | 列出每个已注册语言的服务器二进制、托管安装状态、最终可用性、来源（`config`、`managed`、`path`）与解析路径。 |
| `lsp install <language>` | 安装或更新服务器；进度输出到 stderr，最终路径输出到 stdout。 |
| `lsp uninstall <language>` | 只删除 `~/.foxeditor/lsp` 下的托管文件，不触碰 `PATH` 上的全局安装。 |
| `doctor` | 收集 OS、架构、主机名、Shell、登录 PATH、工具链版本与所有语言服务器状态；`--json` 输出相同的 JSON 报告。 |
| `service` | 安装、重启、移除或查询 launchd/systemd 服务状态。`restart` 会根据当前可执行文件重新生成服务定义后再重启。 |
| `version` | 输出版本、提交与构建时间（由 `-ldflags -X main.version=...` 等注入）。 |

`discover` 与 LAN/mDNS 选项已被有意移除。唯一的导入端点是 `token` 输出的回环 URI：

```text
foxeditor://connect?host=127.0.0.1&port=58920&token=fxe_<64 位十六进制字符>
```

语言及别名：

```text
go, typescript, php, python, rust, cpp, lua, bash, yaml, json, html, css,
markdown, dockerfile, vue, svelte, graphql, prisma, vim, sql
golang → go; ts, js, javascript → typescript; py, python3 → python;
rs → rust; c, c++, cc, cxx → cpp; sh, shell, shellscript → bash;
yml → yaml; jsonc → json; htm, xhtml → html; scss, less → css;
md → markdown; docker, containerfile → dockerfile; gql → graphql;
vimscript → vim
```

## 配置

默认位置：`~/.foxeditor/agent.json`。设置 `FOXEDITOR_HOME` 可整体迁移配置目录（用于测试或多实例）。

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

字段含义：

| 字段 | 说明 |
| --- | --- |
| `host`、`port` | 本机监听地址。`host` 必须是回环地址（`127.0.0.1`、`::1` 或 `localhost`）；缺省值为 `127.0.0.1` 与 `58920`。 |
| `token` | 访问 Token；缺失时会自动生成并写回。 |
| `enable_lsp` | 开启 LSP 通道（包括语言服务器安装与管理动作）；默认 `true`。 |
| `enable_terminal` | 开启终端通道；默认 `true`。 |
| `session_resume_seconds` | 分离后的终端与 LSP 会话保留多久等待重连；默认 `300`，零值使用默认值。 |
| `lsp` | 按规范语言 ID 或别名索引的可选服务器覆盖配置。 |

LSP 覆盖语义：

- `command` 可以是绝对路径、`~/...` 路径、相对路径（相对用户主目录）或登录 PATH 中的命令名。不可用时会退回到托管二进制与登录 PATH，而不是直接失败。
- 省略 `args` 使用内置默认参数（TypeScript 为 `--lsp --stdio`，Python 为 `server`）；提供 `"args": []` 表示显式不传参数。
- `env` 会合并到继承环境中；如果包含 `env.PATH`，则替换服务器进程的 PATH，否则使用登录 Shell PATH 加上托管 `bin` 目录。
- `lsp` 在启动时读取；修改后请重启 Agent。

启动与持久化：

- 文件不存在时会写入带新 Token 的默认配置。
- 非法 JSON 会报错且不覆盖原文件。
- 缺失 Token 会自动生成并保存。
- 每次读取都会把文件权限重新收紧为 `0600`。
- `agent.json` 使用原子写入（临时文件、`fsync`、rename）。
- 旧文件可能仍包含 `lan`、`mdns`、`enable_fs`、`enable_task`、`enable_installer`、`enable_forward`、`forward_allow_hosts`。读取时会忽略，下一次显式保存（如 `token --rotate`）会将其移除。非回环 `host` 仍会报校验错误，不会被默默改写。

## 环境变量

| 变量 | 使用方 | 用途 |
| --- | --- | --- |
| `FOXEDITOR_HOME` | agent、CLI | 覆盖 `~/.foxeditor`，用于配置、本机 TLS 身份与 LSP 安装（服务日志仍位于服务账号的主目录）。 |
| `SHELL` | Shell 发现 | 首选登录 Shell；回退到账号数据库，再回退到 `/bin/sh`。 |
| `GITHUB_TOKEN` | LSP 安装器 | 查询 GitHub Releases 时可选使用的 Token；下载 URL 本身是公开的。 |
| `FOXEDITOR_AGENT_PREFIX` | 安装脚本 | 安装目录。 |
| `FOXEDITOR_AGENT_BINARY` | 安装脚本 | 预编译二进制路径或 HTTP(S) URL。 |
| `FOXEDITOR_AGENT_REPO` | 安装脚本 | `--from-source` 在源码目录外运行时要克隆的仓库 URL。 |
| `FOXEDITOR_AGENT_SOURCE_REF` | 安装脚本 | `--from-source` 可选克隆的分支或标签。 |
| `FOXEDITOR_AGENT_RELEASE_URL` | 安装脚本 | Release 归档的基础 URL，例如 `https://github.com/foxterm/foxeditor-agent/releases/latest/download`。 |
| `FOXEDITOR_AGENT_VERSION` | 安装脚本 | 源码构建时嵌入的版本号。 |
| `FOXEDITOR_AGENT_SHA256` | 安装脚本 | 可选，下载二进制或归档的预期 SHA-256。 |

Shell PATH 发现会加载用户交互式登录 Shell（`-ilc`），因此即使守护进程由 launchd/systemd 启动，也能看到 nvm、Homebrew、asdf、mise 等配置。查询结果按连接缓存；失败时回退到当前进程 PATH。

## QUIC 协议

### 连接与信封

- 传输：QUIC（`quic-go`），ALPN `foxeditor`，TLS 1.3；0-RTT 关闭。
- 端点：配置的回环地址，默认 `127.0.0.1:58920`。
- 每条客户端连接是一条 QUIC 连接；客户端发起流：
  - 控制流：Token 认证、连接级消息和事件；
  - 会话流：每个终端、LSP 会话或 LSP 安装一条；
  - RPC 流：无状态请求一条。
- 流内帧是 4 字节大端长度加上 msgp 编码的 `protocol.Message`。认证与控制消息同样使用 msgp。
- `Message` 的字段包括 `type`、`flags`、`payloadFormat`、`id`、`channel`、`action`、`sessionId`、`language`、`workspaceRoot`、响应状态（`ok`、`errorCode`、`errorMessage`）、`seq` 与 `payload`。请求 `id` 由客户端生成 UUID，响应复用 `id`、`channel` 和 `action`。
- 外层帧、认证、控制消息和全部通道 payload 均使用 msgp。只存在 `system`、`lsp`、`terminal` 三个通道，均使用由 `internal/protocol` 生成的类型化结构；下表中的 JSON 片段只说明字段名与语义，不代表线缆编码。按 LSP 自身要求，`lsp` 的 `message` 请求 payload 与 message 事件保持原始 JSON-RPC。协议不提供通用 JSON 请求 API。
- 成功响应设置 `ok`；失败时响应消息带 `ok: false` 与 `errorCode`/`errorMessage`，类型化 `ErrorResponse` payload 中带有相同错误码和消息。
- 会话级事件带递增的 `seq`。Agent 为每个逻辑会话保留有界重放缓冲，重连后可按序号重放事件。
- 服务端主动事件没有 `id`，通过 `channel`、`action`、`sessionId` 关联。
- 启动与安装请求的响应之后可能立即出现事件；客户端应按 `sessionId` 缓冲，不要假设响应一定是第一条消息。
- 同一会话的请求在会话流上按顺序处理；RPC 流并发。
- 连接建立后服务端在控制流发送 `system` / `ready`，包含 `authenticated: true`、功能开关与主机信息。Token 校验已由 QUIC 认证握手完成。
- 限制：单条消息 160 MiB；LSP 负载 128 MiB；LSP 头部 64 KiB；终端宽高上限 1000 × 1000。
- 关闭 QUIC 连接会解绑其逻辑会话；PTY、LSP 子进程（包括安装任务）会在恢复窗口内继续存活，超时后才终止。

### 会话恢复

- 终端、LSP 与 LSP 安装等逻辑会话由 Agent 服务而不是某条 QUIC 连接持有。
- 传输断开后，客户端会自动重连，并对每个已知会话发送 `system` / `resume` 和最后收到的事件序号。缓冲事件按顺序重放，已见过的序号会被忽略。
- 终端输入请求带每会话输入序号。重连后的重试复用同一序号，Agent 最多只把字节写入 PTY 一次。
- 断开的会话保留 `session_resume_seconds`（默认 300）秒，之后其 PTY、LSP 进程、安装进度流与重放缓冲会被终止。
- 逻辑会话不会在 Agent 进程重启后保留。
- 服务端主动关闭连接（例如 Token 轮换或服务停止）会关闭 Session 并触发 `OnClosed`，而不是自动重连。

### system 通道

| 动作 | payload | 结果 |
| --- | --- | --- |
| `auth`、`hello` | `{}` | 主机信息，另带 `authenticated: true`。 |
| `info` | `{}` | 同上。 |
| `features` | `{}` | `{"ok": true, "features": {"system": true, "lsp": true, "terminal": true}}`。 |
| `ping` | `{}` | 类型化 `PingResult`，包含 `ok` 与 UTC `time`。 |
| `runtime` | `{}` | 类型化 `RuntimeInfo`，包含 Agent 进程的内存、CPU、goroutine 与子会话负载。 |
| `doctor` | `{}` | 类型化 `DoctorReport`，包含平台、Shell、工具链和语言服务器状态。 |
| `resume` | `{sessionId, lastSeq}` | 类型化 `SessionResumeResult`，包含 `accepted`、序号范围、重放数量与缺失数量。 |

主机信息字段：`agentVersion`、`protocolVersion`（`"1.0"`）、`hostname`、`os`、`arch`、`pid`、`startedAt`、`uptimeSeconds`、`features`。不包含 Token。

`runtime` 字段：`timestamp`、`pid`、`startedAt`、`uptimeSeconds`、`goVersion`、`processors`、`maxProcs`、`goroutines`、`garbageCollections`、`heapObjects`、`heapAllocBytes`、`heapInuseBytes`、`heapSysBytes`、`stackInuseBytes`、`sysBytes`、`peakRSSBytes`、`userCPUSeconds`、`systemCPUSeconds`、`activeConnections`、`languageServers` 与 `terminalSessions`。字节数使用 Go 运行时视角的进程内存；`peakRSSBytes` 是操作系统 getrusage 的高水位值。客户端可轮询该动作展示实时负载。

`system` / `ready` 每个连接只发送一次，字段与 `auth` 相同。

### lsp 通道

每个 LSP 会话都是独立的 `stdio` 进程。一条连接可以同时运行多个工作区、多种语言；会话不会在客户端之间共享。客户端负责 LSP 的 `initialize` / `initialized` 握手以及全部 LSP 3.17 语义。

原生 TypeScript 服务器与 `ty` 会声明 `diagnosticProvider`；客户端应声明 `textDocument.diagnostic` 能力，并在文档变化后请求 `textDocument/diagnostic`（LSP 3.17 pull 诊断）。偏好 push 诊断的服务器仍会发送 `textDocument/publishDiagnostics`。内置的 FoxEditor 客户端同时支持两种模式。

| 动作 | 信封/payload | 结果 |
| --- | --- | --- |
| `start`、`open`、`spawn` | 顶层 `language`（必填）、`workspaceRoot`（默认主目录）、可选或自动生成的 `sessionId`；payload 也可提供回退的 `language`/`workspaceRoot`/`sessionId`。 | `{"ok": true, "sessionId", "language", "workspaceRoot", "command", "args", "source", "pid"}`。 |
| `message`、`send`、`request`、`notify` | 信封 `sessionId`；`payload` 必须是**完整的 LSP JSON 消息**（不带 `Content-Length` 头，也不加包装对象）。 | 写入 stdin 后返回 `{"ok": true, "bytes": N}`。 |
| `stop`、`close` | 信封 `sessionId`。 | 向进程组发送 `SIGTERM`、关闭 stdin，等待最多 2 秒后发送 `SIGKILL`。返回 `{"ok": true, "sessionId", "stopped": true}`。 |
| `list` | — | `{"ok": true, "sessions": [...]}`，包含 `sessionId`、`language`、`workspaceRoot`、`command`、`pid`、`source`、`startedAt`。 |
| `install` | 顶层 `language`（必填）。可选 `sessionId` 会回显到进度事件中。 | 阻塞直到安装结束，同时持续推送进度。最终响应 `{"ok": true, "language", "binary", "path", "binaries"}`。 |
| `uninstall` | 顶层 `language`（必填）。 | `{"ok": true, "language", "removed": true, "removedPaths": [...]}`。只删除托管文件。 |
| `languages`、`status` | `{}` | `{"ok": true, "languages": [...]}`，包含注册表与安装状态。 |

语言服务器查找优先级：

1. `agent.json` 中的用户配置（`lsp.<language>`）。
2. `~/.foxeditor/lsp/bin/<binary>`。
3. 登录 Shell 的完整 `PATH`。

TypeScript 跳过第 3 步：全局 `tsc` 可能是没有 `--lsp` 入口的旧编译器，因此其原生服务器只从显式的 `lsp.typescript` 配置或托管安装解析。

同一条 QUIC 连接最多同时运行 16 个 LSP 进程。

默认参数：

| 语言 | 二进制 | 默认参数 |
| --- | --- | --- |
| `go` | `gopls` | 无 |
| `typescript` | `tsc` | `--lsp --stdio` |
| `php` | `intelephense` | `--stdio` |
| `python` | `ty` | `server` |
| `rust` | `rust-analyzer` | 无 |
| `cpp` | `clangd` | 无 |
| `lua` | `lua-language-server` | 无 |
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

事件：

- `lsp` / `message`：`payload` 是服务端 stdout 中读出的**逐字节原始 JSON 消息体**，不重新发送头部，附带 `language` 与 `workspaceRoot`。
- `lsp` / `stderr`：类型化 payload，包含 `ok` 与 `text`。用于查看日志，不参与 JSON-RPC 帧。
- `lsp` / `exit`：类型化 payload，包含 `ok`、`exitCode` 与 `signal`。被信号终止时报告 `128 + signal`（例如 `SIGTERM` 为 143），并设置 `signal`。
- `lsp` / `error`：类型化 `ErrorResponse` payload，与其它失败一样包含 `ok`/`code`/`message`。stdout 流已失步时进程组会被终止。

帧保证：

- 发送帧严格为 `Content-Length: <字节数>\r\n\r\n` + payload。
- 入站头部上限 64 KiB，负载上限 128 MiB。只解析 `Content-Length`，忽略其他头。长度非法或消息截断会以 `error` 事件终止该会话。
- 客户端发往语言服务器的 LSP 消息进入每会话有序出站队列，入队后即应答；由独立写协程串行写 stdin。语言服务器繁忙时不会阻塞请求流，`$/cancelRequest` 走优先通道；尚未写出的被取消请求会直接从队列移除。
- 语言服务器 stdout 事件由每会话有序投递协程写出，网络 I/O 期间不持有会话锁。重连后按客户端 `last_seq` 回放保留事件；若回放缓冲已落后，则断开 stream，让客户端带缺口信息恢复。
- 信封中提供 `sessionId` 时，同一会话的动作按到达顺序处理，因此通常可以连续发送 `start` → `message` → `stop`；仍建议等 `start` 响应后再发送 `initialize`。

字段示例（非线缆编码；控制请求是类型化 msgp，message payload 保持原始 JSON-RPC）：

```text
id=4fe3... channel=lsp action=start sessionId=go-1 language=go workspaceRoot=/Users/me/project payload={}
id=1a77... channel=lsp action=message sessionId=go-1 payload={"jsonrpc":"2.0","id":1,"method":"initialize","params":{"processId":null,"rootUri":"file:///Users/me/project","capabilities":{}}}
```

#### 语言服务器安装

安装与管理是 LSP 通道上的动作（原先独立的 `installer` 通道已移除）。`list` 仍用于查询正在运行的 LSP 会话；注册表查询请使用 `languages`（或 `status`）。

| 动作 | 信封/payload | 结果 |
| --- | --- | --- |
| `install` | 顶层 `language`（必填）。可选 `sessionId` 会回显到进度事件中。 | 阻塞直到安装结束，同时持续推送进度。最终响应 `{"ok": true, "language", "binary", "path", "binaries"}`。 |
| `uninstall` | 顶层 `language`（必填）。 | `{"ok": true, "language", "removed": true, "removedPaths": [...]}`。只删除托管文件。 |
| `languages`、`status` | `{}` | `{"ok": true, "languages": [...]}`。每项包含 `language`、`aliases`、`name`、`description`、`binary`、`method`、`installed`（托管安装是否存在）、`available`（按正常查找顺序是否可用）、`source`、`path`、`defaultArgs`、`requirements`、`repo`。 |

进度事件使用通道 `lsp`、动作 `progress`，类型化字段为 `ok`、`language`、`percent`、`status`、`done` 与 `error`（例如 `language: "typescript"`、`percent: 76`、`status: "Extracting @typescript/typescript-darwin-arm64"`）。

最终成功或失败事件带 `done: true`。失败事件还包含 `error`；请求本身最终仍返回 `ok: false` 的错误负载。百分比单调递增；日志类状态可能重复同一百分比。有 `Content-Length` 时下载报告真实字节进度。同一语言的安装在守护进程内串行化，不同语言可以并行。

安装细节：

- **Go（`gopls`）**：以 `GOBIN=~/.foxeditor/lsp/bin` 执行 `go install golang.org/x/tools/gopls@latest`。
- **TypeScript / JavaScript**：从 npm registry 下载官方平台包（例如 `@typescript/typescript-darwin-arm64@7.1.2`），校验 sha512 完整性后解压到 `lsp/servers/typescript`，并生成 `lsp/bin/tsc` 包装脚本。服务器是原生 TypeScript 二进制，以 `tsc --lsp --stdio` 启动；全程不执行 npm 或 Node.js。版本与平台包在注册表中固定，避免 npm 的 `latest` 标签静默选中没有 LSP 的编译器版本。
- **PHP**：在 `lsp/npm/php` 隔离执行 `npm install intelephense@1.18.5`，并生成 `lsp/bin/intelephense` 包装脚本。
- **Python（`ty`）**：下载 Astral 官方 `ty-<triple>` 归档（`darwin/arm64`、`darwin/amd64`、`linux/amd64`、`linux/arm64`），完整解压到 `lsp/servers/python`，并生成 `lsp/bin/ty` 包装脚本。服务器以 `ty server`（stdio）启动。
- **其他 npm 服务器**：Bash、YAML、JSON、HTML、CSS、Markdown、Dockerfile、Vue、Svelte、GraphQL、Prisma、Vimscript 与 SQL 沿用隔离 npm 流程，安装到 `lsp/npm/<language>`，包版本在注册表中精确固定。JSON、HTML、CSS、Markdown 共享 `vscode-langservers-extracted@4.10.0`。
- **SQL**：同时安装 `vscode-languageserver-protocol@3.17.5`，这是最后一个仍允许 `sql-language-server@1.7.1` 通过旧导出路径加载的版本。
- **Rust**：从最新 GitHub Release 下载对应 `darwin/arm64`、`darwin/amd64`、`linux/amd64` 或 `linux/arm64` 的官方 `rust-analyzer-<triple>.gz`（或 `.zip`）；`.gz` 直接解压到 `lsp/bin`。
- **Lua**：解析最新 LuaLS 版本，下载平台归档（`darwin-arm64`、`darwin-x64`、`linux-x64`、`linux-arm64`），完整解压到 `lsp/servers/lua`，再为真实二进制创建包装脚本，保留相邻的运行时文件。
- **C/C++（`clangd`）**：下载官方 clangd 归档到 `lsp/servers/cpp`（保留资源目录），并生成 `lsp/bin/clangd`。当前 macOS 归档是 x86_64/arm64 通用二进制，Apple Silicon 可直接使用。Linux 归档目前仅 x86_64；Linux arm64 先使用现有 `clangd`，再尝试 `apt-get`、`dnf`、`yum` 或 `pacman`（非 root 时使用 `sudo -n`）。错误信息会说明缺少的工具或软件包。

托管目录：

```text
~/.foxeditor/lsp/
├── bin/       # 生成的包装脚本与直接安装的二进制
├── npm/       # 按语言隔离的 Node 服务器 npm 前缀
├── servers/   # 解压后的原生发行包（TypeScript、ty、clangd、LuaLS、rust zip）
└── tmp/       # 下载与暂存目录
```

单个资产下载上限 1 GiB；解压上限 2 GiB 与 100,000 个条目。归档路径防护覆盖 zip-slip/tar-slip 以及符号链接/硬链接越界。原生包与发行归档先进入暂存目录，失败的更新不会破坏已有安装。TypeScript 平台包在解压前会按 npm registry 的 sha512 完整性值校验。

### terminal 通道

本通道的请求、响应和事件 payload 使用类型化 msgp；下表用 JSON 形式说明字段结构，仅表示字段语义，不是线缆编码。

| 动作 | payload | 结果 |
| --- | --- | --- |
| `create`、`open`、`start` | `{"shell": "/bin/zsh", "args": [...], "cwd": "...", "env": {...}, "cols": 80, "rows": 24}`，均可选。 | 创建 PTY 并启动 Shell。响应 `{"ok": true, "sessionId", "shell", "cwd", "cols", "rows", "pid"}`。 |
| `input` | `data`（原始字节）或 `text`（原始 Unicode 文本）。 | `{"ok": true, "bytes": N}`。 |
| `resize` | `{"sessionId": "term-1", "cols": 120, "rows": 40}`。 | 通过 `pty.Setsize` 调用 `TIOCSWINSZ`。响应 `{"ok": true, "cols", "rows"}`。 |
| `close` | `{"sessionId": "term-1"}`。 | 向进程组发送 `SIGHUP`，关闭 PTY；2 秒后仍未退出则 `SIGKILL`。 |
| `list` | — | `{"ok": true, "sessions": [...]}`。 |

细节：

- 省略 `shell` 时使用用户登录 Shell。省略 `args` 时以 `-l` 启动；传 `"args": []` 则不添加参数。
- 省略 `cwd` 且提供 `workspaceRoot` 时使用工作区；否则使用主目录。允许绝对路径的 `cwd`。
- 默认尺寸 80 × 24。resize 允许 1–1000；create 时 0 表示使用默认值。
- 环境继承登录 Shell PATH，设置 `TERM=xterm-256color` 与 `COLORTERM=truecolor`，并合入 `env` 覆盖。
- `sessionId` 依次取自信封、payload 回退、自动生成。如果希望不等创建响应就发送 `input`/`resize`/`close`，请显式提供它。
- 输出为原始字节，直接放在类型化 msgp 的 `data` 字段中，不再经过 Base64。事件使用通道 `terminal`：
  - `output`：类型化 msgp，字段为 `ok`、`data`（原始字节）、`encoding: "binary"`；
  - `exit`：类型化 msgp，字段为 `ok`、`exitCode`、`signal`。
- 同一会话的终端动作按到达顺序处理。
- 关闭 QUIC 连接会解绑 PTY 会话；会话在恢复窗口内继续存在，重连后可重新接入。显式 close、恢复超时或 Agent 关闭才会关闭 PTY 并回收进程组。

## Go Mobile 客户端 SDK

公开的 `agent/` 包是本机 Agent 的 Go 客户端，面向 Go Mobile 绑定设计。`make client` 会把它构建为 `dist/FoxEditorAgent.xcframework`，包含 iOS 真机、iOS 模拟器与 macOS 切片。SDK 处理本机 QUIC/TLS 与 Token 双向认证、请求/响应关联、有序事件分发、自动重连/会话恢复和有界事件队列，并暴露 `system`、`lsp`、`terminal` 三个通道，包括通过 LSP 安装与管理语言服务器。

构建客户端需要 macOS、完整 Xcode，以及 `mobilebuild/` 模块所需的 Go 1.26 或更新版本；守护进程与根模块同样使用 Go 1.26 构建。先安装一次匹配的 Go Mobile 工具，然后构建：

```bash
make client-tools   # install gomobile/gobind matching mobilebuild/go.mod
make client         # dist/FoxEditorAgent.xcframework
```

构建出的 XCFramework 会提交到 `dist/FoxEditorAgent.xcframework`，因此 SwiftPM 使用方无需运行这个仅限 macOS 的构建。

构建脚本会把 `GOBIN` 加入 `PATH`，在 `xcode-select` 指向 CommandLineTools 时选择完整 Xcode，校验 Go Mobile 工具版本，并且只在构建成功后替换输出。默认最低部署目标为 iOS 14.0 与 macOS 14.0。构建会移除符号表和调试信息、裁剪构建路径，并移除已弃用的嵌入 Bitcode，使 XCFramework 体积约减半。常用覆盖变量包括 `FOXEDITOR_CLIENT_TARGETS`、`FOXEDITOR_CLIENT_OUTPUT`、`FOXEDITOR_CLIENT_PREFIX`、`FOXEDITOR_CLIENT_IOS_VERSION`、`FOXEDITOR_CLIENT_MACOS_VERSION` 与 `FOXEDITOR_CLIENT_VERBOSE=1`。

将 XCFramework 添加到 Xcode target 的 **Frameworks, Libraries, and Embedded Content**，并选择 **Do Not Embed**（它是静态库），然后导入：

```swift
import FoxEditorAgent
```

同一个框架也以 Swift Package 形式提供（见下文）；请只选择一种集成方式，不要同时使用。

### Swift Package Manager

分步的 Xcode 操作、本地与 Git 依赖、支持的目标、版本固定、更新方式和常见问题见 [Swift Package 指南](docs/swift-package.zh-CN.md)。

仓库根目录还包含 `Package.swift`，把 `FoxEditorAgent` 产品暴露为 Swift Package binary target。在使用方的 `Package.swift` 中加入该包：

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

包标识为 `foxeditor-agent`，产品名为 `FoxEditorAgent`。manifest 声明 iOS 14.0 与 macOS 14.0，并要求 Swift 6.0 工具链（Xcode 16 或更新版本）。XCFramework 已提交在 `dist/` 下，因此新克隆的仓库可直接解析该 package，并可作为本地包或指向本仓库的 Git 依赖使用。预编译框架包含 iOS 真机、iOS 模拟器与 macOS 切片；不包含 Mac Catalyst、tvOS、watchOS 与 visionOS。使用方不需要 Go 或 gomobile。修改 Go 客户端后请用 `make client` 重新构建并提交结果。

默认 Swift 类前缀为 `FoxEditorAgent`，事件处理器协议为 `FoxEditorAgentEventHandlerProtocol`。生成的构造器 `FoxEditorAgentClient(token)` 与顶层函数 `FoxEditorAgentNewClient(token)` 都是可选的。最小回环连接示例：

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

App 相关的 SDK 能力：

- Client：`connectLocal(port:handler:)`、`setConnectTimeoutMilliseconds`。不存在发现 API，也不存在远程端点连接 API。
- System：`host()`、`info()`、`features()`、`ping()`、`runtime()`、`doctor()`。
- LSP：`startLSP`、`sendLSPMessage`、`stopLSP`、`listLSP`；语言服务器管理保留公开方法名 `installLanguage`、`uninstallLanguage`、`listInstallerLanguages`，但通过 LSP 通道动作 `install`、`uninstall`、`languages` 路由。
- Terminal：`createTerminal`、`sendTerminalInput`、`sendTerminalText`、`resizeTerminal`、`closeTerminal`、`listTerminals`。
- 事件：`channel` 为 `system`、`lsp` 或 `terminal`；LSP 安装进度使用通道 `lsp`、动作 `progress`，带 `percent`、`status`、`done`、`errorMessage`。`droppedEvents`/`droppedBytes` 表示 SDK 有界队列丢弃的事件数量与字节数。
- FeatureSet 字段：`system`、`lsp`、`terminal`。FS、task、forward、installer 通道与发现相关 API/类型已被有意移除。

- 网络调用会阻塞调用线程，请在主线程之外调用。事件回调在后台 goroutine 上串行执行，UI 更新应切回主队列。回调中可以调用 Session 方法，包括 `close()`。
- `OnClosed` 只用于意外断连；显式调用 `session.close()` 不会触发它。Session 只能使用一次；`Client` 可以创建多个 Session。
- 类型化方法会把协议失败桥接为 `NSError`，消息格式为 `"<code>: <message>"`。稳定错误码是第一个 `": "` 之前的前缀；应用需要精确错误码时可据此解析，不要依赖完整消息文本。
- 启用沙盒的 macOS 应用连接回环 Agent 时，需要开启 `com.apple.security.network.client` 权限。

完整的 Swift API、错误处理、回调规则与平台说明见 [Go Mobile 客户端 SDK 指南](docs/client.zh-CN.md)。Package 接入见 [Swift Package 指南](docs/swift-package.zh-CN.md)。

## 错误码对照

所有协议失败都以错误对象返回：`error.code` 是稳定、机器可读的错误码，`error.message` 是英文的人类可读信息。具体操作可以在保持错误码不变的前提下附带更详细的英文描述。错误码的唯一来源是 `internal/protocol/errors.go`，默认对照表如下。

```json
{"ok": false, "error": {"code": "invalid_request", "message": "The request is invalid."}}
```

| 错误码 | 分类 | 默认英文信息 |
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

通道错误事件也使用这些错误码（例如 `lsp_error`）。在 Go 中，`protocol.ErrorCodeSpecs()` 返回完整对照表，`protocol.DefaultErrorMessage(code)` 解析默认信息；未知错误码回退为 `An unknown error occurred.`。

## 语言服务器注册表

| 语言 | 服务器 | 安装方式 | 说明 |
| --- | --- | --- | --- |
| `go` | `gopls` | `go install` | 需要 Go。`GOBIN` 指向 `~/.foxeditor/lsp/bin`。 |
| `typescript` | `tsc`（原生 TypeScript 7 LSP） | 官方 npm 平台包，以 tarball 形式下载 | 固定到精确的 TypeScript 版本；不执行 npm 或 Node.js。以 `--lsp --stdio` 启动。禁用 PATH 查找；需安装或配置 `lsp.typescript`。客户端需支持 LSP 3.17 pull 诊断（`textDocument/diagnostic`）。 |
| `php` | `intelephense` | npm 隔离前缀 | 固定 `intelephense@1.18.5`。默认参数 `--stdio`。需要 Node.js/npm。 |
| `python` | `ty` | GitHub Releases | Astral 的原生类型检查器与语言服务器。默认子命令 `server`。 |
| `rust` | `rust-analyzer` | GitHub Releases | 各系统架构的官方归档。 |
| `cpp` | `clangd` | GitHub Releases | macOS 归档是通用二进制；Linux arm64 使用系统 clangd。 |
| `lua` | `lua-language-server` | GitHub Releases | 保留完整 LuaLS 发行包。 |
| `bash` | `bash-language-server` | npm 隔离前缀 | 固定 `bash-language-server@5.8.1`。默认参数 `start`。需要 Node.js/npm。 |
| `yaml` | `yaml-language-server` | npm 隔离前缀 | 固定 `yaml-language-server@2.0.0`。默认参数 `--stdio`。需要 Node.js/npm。 |
| `json` | `vscode-json-language-server` | npm 隔离前缀 | 包 `vscode-langservers-extracted@4.10.0`。默认参数 `--stdio`。需要 Node.js/npm。 |
| `html` | `vscode-html-language-server` | npm 隔离前缀 | 包 `vscode-langservers-extracted@4.10.0`。默认参数 `--stdio`。需要 Node.js/npm。 |
| `css` | `vscode-css-language-server` | npm 隔离前缀 | 包 `vscode-langservers-extracted@4.10.0`。默认参数 `--stdio`。需要 Node.js/npm。 |
| `markdown` | `vscode-markdown-language-server` | npm 隔离前缀 | 包 `vscode-langservers-extracted@4.10.0`。默认参数 `--stdio`。需要 Node.js/npm。 |
| `dockerfile` | `docker-langserver` | npm 隔离前缀 | 包 `dockerfile-language-server-nodejs@0.15.0`。默认参数 `--stdio`。需要 Node.js/npm。 |
| `vue` | `vue-language-server` | npm 隔离前缀 | 包 `@vue/language-server@3.4.5`。默认参数 `--stdio`。需要 Node.js/npm。 |
| `svelte` | `svelteserver` | npm 隔离前缀 | 包 `svelte-language-server@0.19.3`。默认参数 `--stdio`。需要 Node.js/npm。 |
| `graphql` | `graphql-lsp` | npm 隔离前缀 | 包 `graphql-language-service-cli@5.0.0`。默认参数 `server -m stream`。需要 Node.js/npm。 |
| `prisma` | `prisma-language-server` | npm 隔离前缀 | 包 `@prisma/language-server@31.13.0`。默认参数 `--stdio`。需要 Node.js/npm。 |
| `vim` | `vim-language-server` | npm 隔离前缀 | 固定 `vim-language-server@2.3.1`。默认参数 `--stdio`。需要 Node.js/npm。 |
| `sql` | `sql-language-server` | npm 隔离前缀 | 固定 `sql-language-server@1.7.1`，并安装 `vscode-languageserver-protocol@3.17.5`。默认参数 `up --method stdio`。需要 Node.js/npm。 |

注册表分两层：六个原生核心服务器（Go、TypeScript、Python/`ty`、Rust、clangd 与 LuaLS）以独立可执行文件分发，不需要 Node.js；可选的 Node 服务器使用隔离 npm 前缀，安装和运行时需要 Node.js/npm。所有条目均通过 stdio 提供 LSP 3.17。

Node 服务器的包版本固定到当前稳定版本。要使用完整集合，请使用 Node.js 22.18 或更新版本；`graphql-language-service-cli@5.0.0` 的引擎下限最高。任何语言都可以在 `agent.json` 的 `lsp.<language>` 中覆盖。

`languages` 动作是客户端唯一的事实来源。每项同时给出规范 `language` 标识与所有可接受的 `aliases`，App 可以据此把编辑器自己的语言标识映射到 Agent 语言，无需硬编码语言表。Agent 增加或移除语言不需要发布新的 App。

安装器是自包含的：发行版解析、下载、安全解压、包装脚本与托管状态列表。GitHub Release 完整性依赖 HTTPS；TypeScript 平台包还会按 npm 的 sha512 完整性值校验。`doctor` 会报告每个服务器的最终来源与路径。

## 系统服务

### macOS

```bash
foxeditor-agent service install
foxeditor-agent service restart
foxeditor-agent service status
foxeditor-agent service uninstall
```

- 安装路径：`~/Library/LaunchAgents/app.foxterm.foxeditor.agent.plist`。
- Label：`app.foxterm.foxeditor.agent`。
- ProgramArguments：`<Agent 稳定路径> start --auto-restart`。
- 开启 `RunAtLoad` 与 `KeepAlive`，`ProcessType` 为 `Background`。
- 日志：`~/.foxeditor/logs/agent.out.log` 与 `~/.foxeditor/logs/agent.err.log`。
- 请以桌面登录用户执行，不要使用 root/sudo；root 所有的 LaunchAgent 与配置目录会破坏用户级服务。
- Homebrew 安装会记录稳定的 `opt` 符号链接，例如 `/opt/homebrew/opt/foxeditor-agent/bin/foxeditor-agent`，而不是带版本号的 Cellar 路径。
- 安装会写入 plist，执行 `launchctl bootout`（忽略“未加载”错误），再执行 `launchctl bootstrap gui/<uid> <plist>`（失败时重试一次）。
- 重启会根据当前可执行文件重写 plist 并重新 bootstrap，因此也能迁移旧的带版本号路径。
- 卸载会 bootout 并删除 plist，日志保留。
- 安装或卸载时还会卸载预发布阶段的 `app.foxterm.agent` 标签并删除其 plist，避免升级后的机器同时运行两个 Agent。
- 状态查询检查 plist 与 `launchctl print gui/<uid>/app.foxterm.foxeditor.agent`。

### Linux

```bash
foxeditor-agent service install
foxeditor-agent service restart
foxeditor-agent service status
foxeditor-agent service uninstall
```

- 单元路径：`/etc/systemd/system/foxeditor-agent.service`。
- Documentation：`https://github.com/foxterm/foxeditor-agent`。
- `service install`、`service restart` 与 `service uninstall` 会自动使用二进制的绝对路径通过 `sudo` 重新执行。若手动调用 `sudo`，请传递绝对路径（`sudo "$(command -v foxeditor-agent)" service install`），因为 `sudo` 会重置 `PATH`，可能找不到安装在 `~/.foxeditor/bin` 下的用户级二进制。
- 提权后的服务以 `SUDO_USER` 身份、该用户的主目录和主组运行；直接以 root 调用则以 root 运行——除非确有必要，否则不要这样做。一行安装脚本的 `--service` 模式已经使用绝对路径。
- `Environment="HOME=<目标用户主目录>"` 保证读取正确的 `~/.foxeditor/agent.json`。
- Homebrew 安装会记录稳定的 `opt` 符号链接，而不是带版本号的 Cellar 路径。
- ExecStart：`<Agent 稳定路径> start --auto-restart`；`Restart=on-failure`；`RestartSec=3`；`LimitNOFILE=65536`。
- 安装写入单元后执行 `systemctl daemon-reload`、`systemctl enable foxeditor-agent.service`，再执行 `systemctl restart foxeditor-agent.service`；失败时会回滚单元文件。
- 卸载执行 `systemctl disable --now`、删除单元、reload systemd 并 reset failed，可重复执行。
- 状态查询检查单元文件与 `systemctl is-active`。

生成的 systemd 单元会转义路径中的空格、引号、`%` 说明符与 `$` 展开。Homebrew 与安装脚本记录稳定路径；从手动拷贝的二进制安装服务时，该二进制必须留在记录的路径。安装服务前请把二进制放到稳定位置。

### 升级与自动重启

服务定义会传入 `start --auto-restart`。Agent 会定期检查自身可执行文件；包管理器替换文件后，服务端关闭，进程原地重新执行新二进制。新进程启动后会在配置的地址上重新监听。活动连接、LSP 会话和终端会话会断开，配置和已安装语言服务器会保留。

- Homebrew：`brew upgrade` 会替换稳定 `opt` 符号链接指向的目标；运行中的服务发现替换后会自动重启到新版本，无需手动 `service install`。
- 一行安装脚本与自定义安装：服务记录稳定的 `~/.foxeditor/bin/foxeditor-agent` 或指定的 `--prefix`。
- 手动操作：`foxeditor-agent service restart` 会根据当前可执行文件重新生成服务定义并重启。
- 迁移：v0.3.1 之前创建的服务记录了带版本号的 Cellar 路径，且未启用监视器。升级后请执行一次 `foxeditor-agent service install`；之后的升级会自动重启。
- 崩溃时服务管理器也会重启进程：macOS 使用 `KeepAlive`，Linux 使用 `Restart=on-failure`。

## 停止与卸载

没有单独的 `service stop` 子命令。可以用 `foxeditor-agent service restart` 重启已安装的服务，用平台服务管理器临时停止，或用 `service uninstall` 停止服务并移除自动启动注册。请先移除服务再卸载二进制，否则 launchd/systemd 仍会尝试启动已经不存在的程序。

### 重启

```bash
foxeditor-agent service restart
foxeditor-agent service status
```

重启会根据当前可执行文件重新生成服务定义并启动，是应用手动替换的二进制或修改 host/port 配置的最简单方式。Linux 会自动请求 `sudo`。

### 临时停止

```bash
# macOS，以桌面登录用户执行
launchctl bootout gui/$(id -u)/app.foxterm.foxeditor.agent

# Linux
sudo systemctl stop foxeditor-agent
```

macOS 的 plist 仍在 `~/Library/LaunchAgents`，下次登录后会再次启动；Linux 上已启用的单元会在下次开机时再次启动。前台运行的 `foxeditor-agent start` 用 Ctrl-C 停止。

### 移除服务

```bash
foxeditor-agent service uninstall
foxeditor-agent service status
```

macOS 不需要 `sudo`；Linux 会自动通过 `sudo` 重新执行。随后 `service status` 应显示 `Installed: false` 与 `Running: false`。该命令会停止 Agent，删除 `~/Library/LaunchAgents/app.foxterm.foxeditor.agent.plist` 或 `/etc/systemd/system/foxeditor-agent.service`，但会保留配置、语言服务器和日志。

### 移除二进制

Homebrew：

```bash
brew uninstall foxterm/tap/foxeditor-agent
```

一行安装脚本：

```bash
rm -f "${FOXEDITOR_AGENT_PREFIX:-$HOME/.foxeditor/bin}/foxeditor-agent"
```

安装脚本不会修改 Shell 启动文件；如果你手动添加了提示输出的 `PATH` 配置，请自行删除那一行。使用自定义 `--prefix` 安装时，删除对应目录中的二进制。

### 移除用户数据

```bash
rm -rf "${FOXEDITOR_HOME:-$HOME/.foxeditor}"
```

这会删除 `agent.json`（包含访问 Token）、`tls/`（本机 TLS 身份）、`lsp/` 下托管的语言服务器、存在时的日志，以及使用默认前缀的一行脚本安装的 `bin/`。Homebrew 不管理这些文件。不执行这一步时，下次安装会继续使用原有 Token 和语言服务器。该命令不会删除 Linux 的 journal 历史记录。

macOS 上，FoxEditor 可能仍在登录钥匙串里保存 Agent 的 Token；移除 Agent 不会删除该条目。需要清理时请在“钥匙串访问”中删除。不再使用时，`brew untap foxterm/tap` 可以移除 Homebrew tap。

### 完整顺序

macOS，Homebrew：

```bash
foxeditor-agent service uninstall
foxeditor-agent service status
brew uninstall foxterm/tap/foxeditor-agent
rm -rf "${FOXEDITOR_HOME:-$HOME/.foxeditor}"   # 可选：同时删除 Token、语言服务器和日志
```

Linux，Homebrew：

```bash
foxeditor-agent service uninstall   # 自动请求 sudo
brew uninstall foxterm/tap/foxeditor-agent
rm -rf "${FOXEDITOR_HOME:-$HOME/.foxeditor}"   # 可选
```

## 安装脚本

标准的一行安装/升级命令：

```bash
curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash

# 同时安装并启动系统服务
curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash -s -- --service
```

在源码目录中也可以直接执行：

```bash
scripts/install.sh --help
# 存在 dist/foxeditor-agent-<platform> 时自动使用；--release 强制使用最新 Release
scripts/install.sh
scripts/install.sh --from-source --service
scripts/install.sh --binary ./dist/foxeditor-agent-darwin-arm64
```

通过 URL 安装预编译二进制，或通过管道进行源码编译（自动克隆仓库）：

```bash
curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash -s -- --binary https://example.com/foxeditor-agent
curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash -s -- --from-source
```

非交互安装与升级：

```bash
curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash -s -- --lang zh
curl -fsSL https://raw.githubusercontent.com/foxterm/foxeditor-agent/main/scripts/install.sh | bash -s -- --lang en --service
FOXEDITOR_LANG=zh ./scripts/install.sh
```

### 语言选择

- 存在控制终端时，脚本会先提示：`1) English`、`2) 简体中文`；直接回车默认英文。提示通过 `/dev/tty` 读写，因此 `curl … | bash` 仍可交互。
- `--lang en|zh` 指定语言并跳过提示。
- `FOXEDITOR_LANG=en|zh` 在未传入 `--lang` 时指定语言并跳过提示。
- 无终端且两者都未设置时，脚本读取 `LC_ALL`、`LC_MESSAGES`、`LANG`；`zh*` 使用中文，其余使用英文。
- `--lang` 或 `FOXEDITOR_LANG` 传入不支持的值会报错退出。
- 帮助、错误、下载/升级提示与结束信息都会跟随所选语言。

### 安装方式选择

- 存在控制终端时，脚本会在语言选择后提示：`1) 预编译二进制`、`2) 源码编译`、`3) 下载最新 Release`；若当前源码目录存在 `dist/foxeditor-agent-<platform>`，直接回车默认使用该预编译二进制，否则默认最新 Release。
- `--binary <路径|URL>`、`--from-source` 与 `--release` 会跳过安装方式选择。`FOXEDITOR_AGENT_BINARY` 与 `FOXEDITOR_AGENT_RELEASE_URL` 也会隐式指定方式。
- 无终端且未指定安装方式选项或环境变量时，若在包含 `dist/foxeditor-agent-<platform>` 的源码目录中运行则自动使用该二进制，否则使用最新 Release。
- 选择预编译二进制时，可输入本地路径或 HTTP(S) URL；若当前源码目录存在 `dist/foxeditor-agent-<platform>` 或 `bin/foxeditor-agent`，会作为默认值。
- 源码编译在含 `go.mod` 的本地源码目录直接构建；否则克隆 `FOXEDITOR_AGENT_REPO`（可选 `FOXEDITOR_AGENT_SOURCE_REF`）。需要 Go 1.26+，克隆时需要 git。

选项：`--lang <en|zh>`、`--binary <路径|URL>`、`--prefix <dir>`、`--service`、`--no-service`、`--from-source`、`--release`、`--force`（Release 方式）、`-h/--help`。

环境变量：`FOXEDITOR_LANG`（脚本语言）、`FOXEDITOR_AGENT_PREFIX`、`FOXEDITOR_AGENT_BINARY`、`FOXEDITOR_AGENT_REPO`、`FOXEDITOR_AGENT_SOURCE_REF`、`FOXEDITOR_AGENT_RELEASE_URL`、`FOXEDITOR_AGENT_VERSION`、`FOXEDITOR_AGENT_SHA256`。

安装方式明细：

1. 本地 dist 二进制：在包含 `dist/foxeditor-agent-<platform>` 的源码目录中运行时（例如执行 `make dist` 后），非交互运行会自动使用该二进制，交互式安装方式提示也把它作为默认值；传入 `--release` 可强制改用最新 Release。
2. `--binary <路径|URL>`：安装提供的预编译二进制（始终替换当前版本）。URL 会被下载；gzip tar 归档会被解压并安装其中的根目录 `foxeditor-agent`。可用 `FOXEDITOR_AGENT_SHA256` 校验下载文件。
3. `--from-source`：本地源码目录含 `go.mod` 时直接构建；否则克隆 `FOXEDITOR_AGENT_REPO`（可选 `FOXEDITOR_AGENT_SOURCE_REF`）。需要 Go 1.26+，克隆需要 git；版本来自 `FOXEDITOR_AGENT_VERSION`（默认 `0.1.0`）。
4. `FOXEDITOR_AGENT_BINARY`：预编译二进制路径或 URL，在未指定安装方式参数时使用。
5. Release 下载：设置了 `FOXEDITOR_AGENT_RELEASE_URL` 时使用该地址，否则使用官方 `https://github.com/foxterm/foxeditor-agent/releases/latest/download`。

发布目录需要提供：

- `foxeditor-agent-<os>-<arch>.tar.gz`，归档根目录包含 `foxeditor-agent`；
- `foxeditor-agent-<os>-<arch>.tar.gz.sha256`（可选但推荐）；
- `VERSION`（用于在已安装版本就是最新版时跳过下载）；
- Release 工作流还会额外发布 `SHA256SUMS` 便于统一校验。

归档校验：设置了 `FOXEDITOR_AGENT_SHA256` 时优先使用；否则下载同名 `.sha256`，用 `sha256sum` 或 `shasum` 校验。两者都不可用时脚本会警告并继续。

自动升级行为：

- 目标版本从 Release 的 `VERSION` 资产读取；官方仓库在缺失时回退到最新 Release Tag。
- 已安装版本与目标版本相同则跳过二进制下载；使用 `--force` 可强制重装。
- 如果双方都有数字形式的 major.minor.patch 核心版本，且已安装版本更新，则保留较新的本地版本，除非传入 `--force`。
- 会检查下载包内二进制的版本是否与 `VERSION` 一致；不一致则中止安装。
- 二进制通过临时文件 + rename 原子替换。
- 如果 launchd/systemd 服务正在运行，升级后会自动重启。Linux 上如果重启需要交互式输入密码，脚本会跳过并打印手动执行的 `sudo systemctl restart` 命令。带 `--service` 时会无条件安装/重启服务。
- `agent.json`、已安装的语言服务器和其他用户数据永远不会被删除。

全新安装会运行 `token` 并显示连接信息。如果 `agent.json` 已存在，脚本会保留配置并提示其路径。Linux 上非 root 使用 `--service` 会自动调用 `sudo`。如需使用 fork 或镜像，Release 方式可设置 `FOXEDITOR_AGENT_RELEASE_URL`，源码构建可设置 `FOXEDITOR_AGENT_REPO`。

## 构建与测试

```bash
make build          # 当前平台 → bin/foxeditor-agent
make cross          # 四个平台 → dist/
make dist           # 交叉编译 + 发布归档 + .sha256 + VERSION + SHA256SUMS
make test           # go test ./...
make test-race      # 当前平台竞态检测
make vet
make check          # fmt-check + vet + test
make client-tools   # 安装与 mobilebuild/go.mod 匹配的 gomobile/gobind（需要 Go 1.26+）
make client         # 构建 dist/FoxEditorAgent.xcframework（macOS + 完整 Xcode）
make install        # 构建并安装到 PREFIX（默认 ~/.foxeditor/bin）
```

源码注释、CLI 诊断、协议错误消息与默认错误码对照表均使用英文；`README.zh-CN.md` 是本文档的中文版本。

`make cross` 生成：

```text
dist/foxeditor-agent-darwin-arm64
dist/foxeditor-agent-darwin-amd64
dist/foxeditor-agent-linux-amd64
dist/foxeditor-agent-linux-arm64
```

`make dist` 还会为每个目标生成 `foxeditor-agent-<os>-<arch>.tar.gz`、对应的 `.sha256`、`VERSION`、`SHA256SUMS` 与 Homebrew Formula `foxeditor-agent.rb`。已有 `dist/SHA256SUMS` 时，可用 `make homebrew-formula` 重新生成 Formula。可以设置 `VERSION`、`COMMIT`、`BUILD_DATE` 覆盖嵌入元数据。所有构建均使用 `CGO_ENABLED=0`；Go 版本与依赖固定在 `go.mod`/`go.sum`。

### CI 与发布

GitHub Actions 工作流位于 `.github/workflows/`：

- `ci.yml` 在 Ubuntu 上构建并上传四平台发布归档；为加快构建，CI 中有意跳过测试。
- `release.yml` 在推送 `v*` Tag 时运行：用 Tag 元数据构建全部发布归档，并创建包含归档、校验文件、`VERSION`、`SHA256SUMS` 与生成的 Homebrew Formula 的 GitHub Release；发布过程不运行测试。

Go Mobile 客户端 XCFramework 通过 `make client` 在 macOS 本地构建，不包含在 Linux CI 工作流中。构建出的框架会提交到 `dist/FoxEditorAgent.xcframework`，因此 SwiftPM 使用方可以直接使用该 package。

Release 任务会把生成的 Homebrew Formula 上传为 Release 资产；Tap 仓库随后从最新 Release 同步它。

### Homebrew Tap

Tap 位于 `foxterm/homebrew-tap`。它自己的 `.github/workflows/sync-formula.yml` 会从本仓库的最新 Release 下载 `foxeditor-agent.rb`，提交为 `Formula/foxeditor-agent.rb` 并推送更新。该工作流每 6 小时运行一次，也支持手动触发。Release 后可立即执行：

```bash
gh workflow run sync-formula.yml -R foxterm/homebrew-tap
```

不需要跨仓库 Token 或 Secret：Tap 工作流只使用自己仓库的 `GITHUB_TOKEN`，并且只读取本仓库的公开 Release 资产。前提是本仓库 Release 上传了生成的 `foxeditor-agent.rb` 资产，`make dist` 与 Release 任务已经会这样做。

生成的 Formula 覆盖四个 Release 归档（`darwin-arm64`、`darwin-amd64`、`linux-arm64`、`linux-amd64`）及其 SHA-256 校验和。Homebrew 6 及以上要求第三方 Tap 显式信任，用户应执行 `brew install foxterm/tap/foxeditor-agent`，或依次执行 `brew tap foxterm/tap`、`brew trust --formula foxterm/tap/foxeditor-agent`、`brew install foxeditor-agent`。

GitHub Actions 工作流当前会跳过测试；打 Tag 前请在本地运行 `make check` 与 `make test-race`。`bash -n scripts/install.sh` 与 `bash -n scripts/render-homebrew-formula.sh` 也是快速的本地检查。

推送版本 Tag 即可发布：

```bash
git tag v0.1.0
git push origin v0.1.0
```

Tag 去掉前导 `v` 后嵌入为二进制版本。一行安装脚本使用最新发布的 GitHub Release。

测试套件自包含，不依赖网络；使用 `TMPDIR` 下的临时目录。在受限环境中可以把 `TMPDIR` 设置到任意可写位置。测试覆盖：

- 配置生成、安全权限、回环校验、旧远程字段迁移、部分配置文件默认值和 Token 轮换。
- 错误码对照表的完整性、稳定排序与英文默认信息。
- LSP `Content-Length` 解析、非法头部、通过伪 LSP 测试二进制验证的进程池、解析优先级（配置 → 托管 → 登录 PATH）、归档安全解压与安装器元数据。
- PTY 输入输出、窗口缩放、关闭行为与退出码。
- 本机 TLS 身份生成、Token 双向握手、错误 Token 拒绝与 QUIC 流隔离。
- QUIC 鉴权、终端流、经 `/bin/cat` 往返的 LSP 帧、LSP 安装/列表动作、功能开关、已移除/未知通道与优雅关闭。
- 会话绑定/解绑/重放/回收、终端输入序号、有界事件队列丢弃统计与回调重入。
- Go Mobile 客户端集成：回环连接、类型化 system/LSP/terminal 方法、有序事件、意外断连、回调重入与请求超时。
- launchd plist XML（有 `plutil` 时运行 `plutil -lint`）、systemd 单元生成与服务状态辅助函数。

## 项目结构

```text
foxeditor-agent/
├── .github/workflows/ci.yml        # 交叉编译与构建产物上传
├── .github/workflows/release.yml   # Tag 触发的 Release 构建与发布
├── LICENSE
├── scripts/install.sh
├── scripts/build-client.sh         # macOS/iOS Go Mobile XCFramework 构建
├── agent/                          # Go Mobile 客户端 SDK（Client、Session、EventHandler、类型化通道与测试）
├── mobilebuild/                    # Go Mobile 绑定模块（go.mod、go.sum、tools.go）
├── docs/client.md                  # Go Mobile 客户端 SDK 指南
├── docs/client.zh-CN.md            # 中文客户端指南
├── docs/swift-package.md           # Swift Package 集成指南
├── docs/swift-package.zh-CN.md     # 中文 Swift Package 指南
├── cmd/agent/main.go               # CLI 入口
├── cmd/agent/main_test.go
├── internal/config/config.go       # 配置持久化、密钥生成、功能开关
├── internal/config/config_test.go
├── internal/protocol/message.go    # msgp 通道 payload 类型
├── internal/protocol/envelope.go   # msgp 线缆 envelope 与辅助类型
├── internal/protocol/errors.go     # 集中错误码、分类与英文默认信息
├── internal/protocol/message_gen.go
├── internal/protocol/envelope_test.go
├── internal/protocol/errors_test.go
├── internal/shellenv/shellenv.go   # 登录 Shell/PATH 发现与环境变量工具
├── internal/shellenv/shellenv_test.go
├── internal/lsp/pool.go            # LSP stdio 进程池、Content-Length 编解码、解析器
├── internal/lsp/installer.go       # 语言注册表、下载/解压/安装/卸载
├── internal/lsp/doctor.go          # 环境体检
├── internal/lsp/pool_test.go
├── internal/lsp/installer_test.go
├── internal/terminal/pty_mgr.go    # PTY 会话与窗口缩放
├── internal/terminal/pty_mgr_test.go
├── internal/service/daemon.go      # launchd/systemd 服务管理
├── internal/service/daemon_test.go
├── internal/server/server.go       # QUIC 服务、流生命周期、事件路由与连接资源
├── internal/server/handlers.go     # 通道处理器
├── internal/server/sessions.go     # 逻辑会话、恢复/重放与回收
├── internal/server/server_test.go
├── internal/server/sessions_test.go
├── internal/tlsidentity/identity.go # 本机自签 TLS 身份与指纹
├── internal/tlsidentity/identity_test.go
├── internal/transport/transport.go # QUIC/TLS/Token 与流帧
├── internal/auth/auth.go           # Token 派生、挑战应答证明与 TLS exporter 绑定
├── Makefile
├── Package.swift                   # Swift Package Manager manifest（已提交的 XCFramework binary target）
├── dist/FoxEditorAgent.xcframework  # 已提交的 SwiftPM binary target（用 make client 重新构建）
├── go.mod
├── go.sum
├── README.md
├── README.zh-CN.md
└── .gitignore
```


`internal/transport` 负责 QUIC/TLS/Token 与流帧，`internal/auth` 负责证明计算，`internal/tlsidentity` 管理本机证书，`internal/server` 负责连接资源、事件路由和通道处理；`agent/` 与 `mobilebuild/` 提供 Go Mobile 客户端。

## 故障排查

- **某语言返回 `server_not_found`**：运行 `foxeditor-agent doctor`，再执行 `foxeditor-agent lsp install <language>`。用 `lsp list` 确认来源为 `source=managed` 或 `source=path`。
- **作为服务启动后找不到 Go、Node 等工具**：先用 `doctor` 检查登录 Shell PATH。nvm、Homebrew、asdf、mise 等通常写在交互式启动文件中，Agent 通过 `-ilc` 加载；查询失败时查看 `Shell error` 字段。
- **语言服务器用错二进制**：用户 `lsp` 覆盖优先；查看启动结果里的 `source`。修改或删除覆盖，或提供明确的 `args`。
- **鉴权循环 / 被限流**：连续 5 次失败会锁定对端 IP 60 秒，期间新的 QUIC 连接会被拒绝。限流使用 QUIC 对端 IP，不读取代理头。
- **端口已被占用**：可能已有另一个 Agent 实例监听 58920。停止它，或使用 `--port` 启动并通过 App 更新本机端口。
- **旧 `agent.json` 仍包含 LAN/FS/task 字段**：这些字段会被忽略，并在下一次显式保存时移除；监听仍只使用回环地址。
- **macOS 服务启动失败**：不要加 `sudo`，确认已登录图形会话，并查看 `~/.foxeditor/logs/agent.err.log`。
- **Linux 服务启动失败**：运行 `sudo journalctl -u foxeditor-agent -n 100 --no-pager`，确认单元中的二进制路径仍然存在且调用用户有权限访问。
- **`sudo foxeditor-agent` 提示 command not found**：`sudo` 会重置 `PATH`。请直接运行 `foxeditor-agent service install`（程序会以绝对路径自动通过 sudo 重新执行），或执行 `sudo "$(command -v foxeditor-agent)" service install`。
- **Linux arm64 上的 clangd**：官方 Linux 归档目前只有 x86_64。请用系统包管理器安装 `clangd`，`lsp install cpp` 会检测并包装可用二进制。macOS arm64 直接使用官方通用归档。
- **运行中执行了 `token --rotate`**：Agent 会从 `agent.json` 重新加载新 Token，并用旧 Token 认证的会话会被关闭。现有客户端 Session 会收到 `OnClosed`（不会用失效 Token 自动重连）；请用新 Token 创建新的 Session。

## 许可证

MIT License，详见 [LICENSE](LICENSE)。
