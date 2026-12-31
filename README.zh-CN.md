# FoxEditor Agent

[English](README.md) | **简体中文**

仓库地址：[github.com/foxterm/foxeditor-agent](https://github.com/foxterm/foxeditor-agent)

[![CI](https://github.com/foxterm/foxeditor-agent/actions/workflows/ci.yml/badge.svg)](https://github.com/foxterm/foxeditor-agent/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/foxterm/foxeditor-agent)](https://github.com/foxterm/foxeditor-agent/releases)

FoxEditor Agent 是 FoxEditor 原生代码编辑器的单二进制远程开发守护进程。它通过一条经过鉴权的 WebSocket 连接多路复用六项核心能力：

1. `system` —— 鉴权握手、主机信息、功能开关与环境体检。
2. `fs` —— 受工作区约束的远程文件操作与递归变更监听。
3. `lsp` —— 多工作区、多语言的 LSP 3.17 `stdio` 进程池，精确处理 `Content-Length` 帧。
4. `installer` —— 一键把主流语言服务器安装到 `~/.foxeditor/lsp/`。
5. `terminal` —— 完整的交互式 PTY 会话，支持 `TIOCSWINSZ` 动态调整窗口。
6. `task` —— 流式构建/测试/Git 命令执行器，支持按进程组取消。

支持 **macOS（`darwin`）与 Linux 的 `amd64`、`arm64`**，以纯 Go 静态二进制交付（`CGO_ENABLED=0`），只直接依赖 `gorilla/websocket`、`fsnotify` 与 `creack/pty`。

## 目录

- [环境要求](#环境要求)
- [快速开始](#快速开始)
- [安全模型](#安全模型)
- [局域网发现](#局域网发现)
- [CLI 参考](#cli-参考)
- [配置](#配置)
- [环境变量](#环境变量)
- [WebSocket 协议](#websocket-协议)
  - [连接与信封](#连接与信封)
  - [system 通道](#system-通道)
  - [fs 通道](#fs-通道)
  - [lsp 通道](#lsp-通道)
  - [installer 通道](#installer-通道)
  - [terminal 通道](#terminal-通道)
  - [task 通道](#task-通道)
- [Go Mobile 客户端 SDK](#go-mobile-客户端-sdk)
- [错误码对照](#错误码对照)
- [语言服务器注册表](#语言服务器注册表)
- [系统服务](#系统服务)
- [安装脚本](#安装脚本)
- [构建与测试](#构建与测试)
- [项目结构](#项目结构)
- [故障排查](#故障排查)
- [许可证](#许可证)

## 环境要求

- 从源码构建或使用 `--from-source` 需要 Go **1.23 或更新版本**；Release 与预编译二进制安装不需要 Go。
- Go Mobile 客户端 SDK 还需要 macOS、完整 Xcode，以及其 `mobilebuild/` 模块所需的 Go **1.26 或更新版本**；守护进程本身仍兼容 Go 1.23。
- macOS 或 Linux，`amd64` 或 `arm64`。
- 运行时依赖取决于所用功能：
  - `go` 工具链：安装 `gopls`。
  - Node.js 与 npm：安装 TypeScript、PHP、Python 语言服务器。
  - 网络访问：下载 GitHub Releases（Rust、Lua、clangd）与 npm 包。
  - `fsnotify` 已编译进二进制，不需要额外的系统 inotify 服务。

守护进程本身运行时不依赖 Go 或 Node；这些工具链只用于安装器或运行语言服务器本身。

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

`start` 在前台运行守护进程，默认同时提供本机 `ws://127.0.0.1:58920` 和局域网 `wss://0.0.0.0:58921`（强制 TLS），UDP 发现监听 `58920`。本机 `host` 必须保持回环地址；如需调整 LAN 监听或关闭它，请修改 `agent.json` 的 `lan` 部分。

```bash
# 发现局域网 Agent，输出已验证的 wss 端点和证书指纹
./bin/foxeditor-agent discover

# 环境体检
./bin/foxeditor-agent doctor

# 管理语言服务器
./bin/foxeditor-agent lsp list
./bin/foxeditor-agent lsp install typescript
./bin/foxeditor-agent lsp install go
```

如需通过安装器把本地构建安装到 `~/.foxeditor/bin`，请运行 `./scripts/install.sh --from-source [--service]`（需要 Go 1.23+）。已编译好的二进制可通过 `./scripts/install.sh --binary <路径|URL>` 安装。

## 安全模型

- **升级阶段校验 Bearer Token**：`GET /ws` 必须且只能携带一个 `Authorization: Bearer <token>` 请求头。查询字符串中的 token 永远不会被接受。
- **随机密钥**：自动生成的 Token 由 `fxe_` 加 32 字节密码学随机数的小写十六进制组成（共 64 个十六进制字符，256 位）。
- **文件权限**：每次加载与保存都会把 `agent.json` 收紧到 `0600`，配置目录收紧到 `0700`。
- **防爆破**：同一源 IP 连续 5 次鉴权失败会锁定 60 秒。锁定期间即使 Token 正确也返回 HTTP `429` 与 `Retry-After`。实现故意不信任 `X-Forwarded-For`，只使用 TCP 对端地址。
- **回环明文，局域网强制 TLS**：本机监听只接受回环地址并使用明文 `ws://`。局域网监听使用 `wss://`、TLS 1.2+ 和保存在 `~/.foxeditor/tls/` 下的自签 ECDSA 证书；非回环明文监听会被拒绝。客户端通过经认证的发现响应固定 SHA-256 指纹。请保持局域网防火墙关闭，不要将服务暴露到公网。
- **发现层使用 Token 认证**：UDP 发现使用由访问 Token 派生的 HMAC-SHA256 密钥，Token 本身不会传输。客户端只接受响应 MAC 有效的回复，并在发送 Bearer Token 前固定证书指纹。详见[局域网发现](#局域网发现)。
- **Token 权限很高**：持有 Token 即可通过 `terminal`、`task` 以 Agent 用户身份执行任意命令。`fs` 被限制在请求给出的 `workspaceRoot` 内，但终端/任务进程没有沙箱。请像对待 SSH 私钥一样对待 Token。
- **轮换密钥**：`foxeditor-agent token --rotate` 会立即写入新 Token，但正在运行的 Agent 需要重启后才会生效。
- **功能开关**：`enable_fs`、`enable_lsp`、`enable_terminal`、`enable_task`、`enable_installer` 可分别关闭对应通道，关闭后请求会收到 `feature_disabled`。`system` 始终可用。
- **心跳**：服务端每 25 秒发送 ping，要求 60 秒内收到 pong；标准 WebSocket 客户端会自动回复。

## 局域网发现

Agent 提供两个 WebSocket 端点和一个发现应答器：

- 本机：`ws://127.0.0.1:58920/ws` —— 明文，只允许回环地址。
- 局域网：`wss://<LAN IP>:58921/ws` —— 强制 TLS；`lan.enabled` 默认为 `true`。
- 发现：UDP `58920` —— 广播查询，单播返回经认证的应答。

发现流程：

1. 持有访问 Token 的客户端派生发现密钥，并向每个活动 IPv4 网卡的 UDP 58920 发送查询。内置 CLI 还会查询回环地址。
2. Agent 校验查询报文 MAC，按来源 IP 限速，然后单播返回 Agent 版本、主机名、TLS 端口、证书指纹和响应 MAC。
3. 客户端校验响应 MAC 与回显的 nonce，把 UDP 来源地址作为服务器地址，固定证书指纹，然后连接 `wss://<IP>:<port>/ws`。Bearer Token 只在 TLS 内发送。

由于查询和响应都由 Token 派生密钥保护，发现不是无需认证的扫描：客户端必须已经持有访问 Token。Token 本身不会出现在 UDP 报文中。

报文格式：

```text
查询：FEDA | ver=1 | type=1 | flags=0 | reserved=0 | nonce[16] | MAC[32]
应答：FEDA | ver=1 | type=2 | flags=0 | reserved=0 | nonce[16] |
      tls_port[2] | cert_fp[32] | version_len[1] | version |
      hostname_len[1] | hostname | MAC[32]
```

- `tls_port` 为大端序。MAC 是对前面所有字节计算的 HMAC-SHA256。
- 密钥：`master = HMAC-SHA256(token, "foxeditor-discovery-v1")`、`query_key = HMAC-SHA256(master, "query")`、`response_key = HMAC-SHA256(master, "response")`。
- 版本字符串最长 64 字节，主机名最长 128 字节，应答保持较小。

CLI：

```bash
foxeditor-agent discover
foxeditor-agent discover --json --timeout 2s --token fxe_...
```

默认从 `agent.json` 读取 Token 与发现端口；在没有 Agent 配置的客户端机器上请传入 `--token`。

TLS 身份：

- 首次启动 LAN 时，Agent 写入 `~/.foxeditor/tls/server.crt` 与 `server.key`（ECDSA P-256、自签、有效期 10 年、私钥权限 `0600`）。
- 证书 SAN 包含机器主机名、`localhost`、`127.0.0.1` 和 `::1`。客户端固定经认证发现响应中的 SHA-256 指纹，不需要公共 CA。
- 同时删除这两个文件即可轮换身份；客户端必须重新发现新指纹。
- 防火墙需要放行 TCP 58921 与 UDP 58920。

编辑器客户端必须校验发现报文的 MAC、固定 TLS 指纹，并只在 `wss://` 内发送访问 Token。`foxeditor-agent discover` 是发现侧的参考客户端。

`agent/` 中的 Go Mobile 客户端通过 `Client.DiscoverServers` 与 `Client.Connect` 实现了该流程。详见 [Go Mobile 客户端 SDK 指南](docs/client.zh-CN.md)。客户端侧远程开发流程（打开远程目录、浏览与编辑文件、监听变更，以及远程 LSP、终端与任务）见 [远程开发](docs/swift-package.zh-CN.md#远程开发)。

## CLI 参考

```text
foxeditor-agent start [--host HOST] [--port PORT]
foxeditor-agent token [--rotate]
foxeditor-agent discover [--timeout DURATION] [--json] [--token TOKEN] [--port PORT]
foxeditor-agent lsp list
foxeditor-agent lsp install <language>
foxeditor-agent lsp uninstall <language>
foxeditor-agent doctor [--json]
foxeditor-agent service install|uninstall|status
foxeditor-agent version
foxeditor-agent help
```

| 命令 | 行为 |
| --- | --- |
| `start` | 在前台运行本机 WebSocket 服务与 LAN TLS 监听，并优雅处理 `SIGINT`/`SIGTERM`。`--host` 必须是回环地址；LAN TLS 与发现由 `agent.json` 的 `lan` 部分配置。显式传入的 `--host` / `--port` 会持久化到 `agent.json`，确保之后的 `token` 输出匹配。 |
| `token` | 输出回环 `Host`、`Port`、`Token` 和导入 `URI`。首次运行会自动创建配置文件。LAN 端点请使用 `discover`。 |
| `discover` | 发送使用 Token 认证的 UDP 发现查询，输出已验证的 `wss://` 端点和 TLS 指纹。`--json` 输出 JSON 数组，`--timeout` 默认 3s，`--token` 默认读取 `agent.json`，`--port` 默认使用配置的发现端口。 |
| `token --rotate` | 生成并持久化新 Token。关于重启运行中 Agent 的提示会写入 stderr。 |
| `lsp list` | 列出每个语言的服务器二进制、托管安装状态、最终可用性、来源（`config`、`managed`、`path`）与解析后的路径。 |
| `lsp install <language>` | 安装或更新语言服务器。进度写到 stderr，最终路径写到 stdout。 |
| `lsp uninstall <language>` | 只删除 `~/.foxeditor/lsp` 下的托管文件，不影响全局 PATH 中的安装。 |
| `doctor` | 收集操作系统、架构、主机名、Shell、登录 PATH、工具链版本以及全部语言服务器状态。`--json` 以 JSON 输出同一份报告。 |
| `service` | 安装、卸载或查询 launchd/systemd 服务。 |
| `version` | 输出由 `-ldflags -X main.version=...` 注入的版本、提交和构建时间。 |

语言与接受的别名：

```text
go, typescript, php, python, rust, cpp, lua
golang → go；ts、js、javascript → typescript；py、python3 → python；
rs → rust；c、c++、cc、cxx → cpp
```

## 配置

默认位置：`~/.foxeditor/agent.json`。设置 `FOXEDITOR_HOME` 可以重定向整个配置目录（测试与多实例场景使用）。

```json
{
  "host": "127.0.0.1",
  "port": 58920,
  "lan": {
    "enabled": true,
    "host": "0.0.0.0",
    "port": 58921,
    "discovery_enabled": true,
    "discovery_port": 58920
  },
  "token": "fxe_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
  "enable_fs": true,
  "enable_lsp": true,
  "enable_terminal": true,
  "enable_task": true,
  "enable_installer": true,
  "lsp": {
    "go": {
      "command": "/opt/homebrew/bin/gopls",
      "args": ["-rpc.trace"],
      "env": {"GOFLAGS": "-mod=mod"}
    },
    "python": {
      "command": "/usr/local/bin/pyright-langserver",
      "args": ["--stdio"]
    }
  }
}
```

字段说明：

| 字段 | 说明 |
| --- | --- |
| `host`、`port` | 本机监听地址。`host` 必须是回环地址（`127.0.0.1`、`::1` 或 `localhost`），缺省值分别为 `127.0.0.1` 和 `58920`。 |
| `lan.enabled` | 启用带 TLS 的局域网监听与发现应答器。默认 `true`。 |
| `lan.host` | LAN TLS 绑定地址，默认 `0.0.0.0`（所有网卡）。 |
| `lan.port` | LAN TLS WebSocket 端口，默认 `58921`；必须与 `port` 不同。 |
| `lan.discovery_enabled` | 在 `lan.enabled` 为 true 时启用 UDP 发现。默认 `true`。 |
| `lan.discovery_port` | UDP 发现端口，默认 `58920`。TCP 与 UDP 端口空间独立，因此可以与 `port` 相同。 |
| `token` | 访问密钥。缺失时会自动生成并写回。 |
| `enable_fs`、`enable_lsp`、`enable_terminal`、`enable_task`、`enable_installer` | 各通道开关，默认均为 `true`。旧版或部分配置中缺失的字段仍默认为 `true`。 |
| `lsp` | 可选的按语言覆盖配置，键可以是规范语言 ID 或别名。 |

LSP 覆盖语义：

- `command` 可以是绝对路径、`~/...`、相对于用户主目录的路径，或登录 PATH 中的裸命令名。如果该命令不可用，会继续回退到托管二进制，再回退到登录 PATH，而不是直接失败。
- 省略 `args` 会使用内置默认参数（例如 TypeScript/PHP/Python 的 `--stdio`）；显式写 `"args": []` 表示不添加任何参数。
- `env` 会合并进继承的环境变量。如果包含 `env.PATH`，它会替换服务器进程的 PATH；否则使用登录 Shell 的 PATH 加托管 `bin` 目录。
- `lsp` 在启动时读取，修改后请重启 Agent。

启动与持久化：

- 配置文件不存在时，写入带新 Token 的默认配置。
- JSON 非法时返回错误并保留原文件。
- 缺少 Token 时自动生成并保存。
- 每次加载都会重新把文件权限设置为 `0600`。
- 配置写入是原子的（临时文件、`fsync`、rename）。
- 缺失或不完整的 `lan` 对象会继承其余默认值；旧配置升级后也会自动启用 `lan.enabled = true`。

## 环境变量

| 变量 | 使用者 | 用途 |
| --- | --- | --- |
| `FOXEDITOR_HOME` | Agent、CLI | 覆盖 `~/.foxeditor`，用于配置、LAN TLS 身份与语言服务器安装（服务日志仍位于服务账户的主目录下）。 |
| `SHELL` | Shell 发现 | 优先使用的登录 Shell；不可用时回退到账户数据库，再回退到 `/bin/sh`。 |
| `GITHUB_TOKEN` | 安装器 | 查询 GitHub Releases API 获取最新 Tag 时的可选 Token。下载地址本身是公开的。 |
| `FOXEDITOR_AGENT_PREFIX` | 安装脚本 | 安装目录。 |
| `FOXEDITOR_AGENT_BINARY` | 安装脚本 | 预编译二进制路径或 HTTP(S) URL。 |
| `FOXEDITOR_AGENT_REPO` | 安装脚本 | `--from-source` 不在源码目录运行时克隆的源码仓库 URL。 |
| `FOXEDITOR_AGENT_SOURCE_REF` | 安装脚本 | `--from-source` 可选克隆的分支或 Tag。 |
| `FOXEDITOR_AGENT_RELEASE_URL` | 安装脚本 | 发布归档所在目录，例如 `https://github.com/foxterm/foxeditor-agent/releases/latest/download`。 |
| `FOXEDITOR_AGENT_VERSION` | 安装脚本 | 从源码构建时注入的版本号。 |
| `FOXEDITOR_AGENT_SHA256` | 安装脚本 | 下载二进制或归档的可选期望 SHA-256。 |

Shell PATH 发现会加载用户交互式登录 Shell（`-ilc`），因此即使守护进程由 launchd/systemd 启动，也能看到 nvm、Homebrew、asdf、mise 等环境。每个连接会缓存查询结果；查询失败时回退到进程自身的 PATH。

## WebSocket 协议

### 连接与信封

- 本机端点：`ws://<host>:<port>/ws`（`host` 必须为回环地址）。
- 局域网端点：`wss://<lan-host>:<lan-port>/ws`（强制 TLS）。
- 鉴权：在 HTTP 升级请求上携带 `Authorization: Bearer <token>`。
- 健康检查（无需鉴权）：`GET /healthz`。
- 传输：JSON 文本帧（也接受携带 JSON 的二进制帧）。
- 所有消息使用同一个信封：

```json
{
  "id": "请求 UUID",
  "channel": "system | fs | lsp | installer | terminal | task",
  "action": "动作名",
  "sessionId": "会话 ID",
  "language": "语言 ID",
  "workspaceRoot": "工作区路径",
  "payload": {}
}
```

规则：

- 请客户端生成 UUID v4 作为请求 `id`。响应会复用请求的 `id`、`channel` 和 `action`。
- 成功时结果直接放在 `payload` 中，并带 `"ok": true`；失败格式为：
  ```json
  {"ok": false, "error": {"code": "稳定错误码", "message": "English detail"}}
  ```
- 服务端主动事件没有 `id`，通过 `channel`、`action`、`sessionId` 关联。
- 启动类请求的响应之后可能很快就有事件；客户端应按 `sessionId` 缓冲事件，不要假设启动响应一定是第一条消息。特别是终端和任务可能在创建/启动确认之前就输出内容。
- 信封顶层的 `sessionId`、`language`、`workspaceRoot` 是规范字段；部分 payload 也接受同名字段作为回退。
- 在信封中提供 `sessionId`（推荐）时，同一 LSP、终端或任务会话相关的动作会按到达顺序执行。文件系统操作是并发的；有先后依赖的操作（例如先 `write` 再 `rename`）请等待前一个响应。
- 连接建立后服务端立即发送 `system` / `ready` 事件，包含 `authenticated: true`、功能开关与主机信息。升级时的 Token 校验才是真正的鉴权；`system` / `auth` 只是带内确认握手，不会再次校验 Token。
- 限制：WebSocket 单条消息 160 MiB；文件读写 64 MiB；LSP 负载 128 MiB；LSP 头部 64 KiB；终端宽高上限 1000 × 1000。
- 优雅关闭时会关闭所有 WebSocket 并回收子进程。

### system 通道

| 动作 | payload | 结果 |
| --- | --- | --- |
| `auth`、`hello` | `{}` | 主机信息，另带 `authenticated: true`。 |
| `info` | `{}` | 同上。 |
| `features` | `{}` | `{"ok": true, "features": {"system": true, "fs": true, ...}}`。 |
| `ping` | `{}` | `{"ok": true, "time": "<RFC3339>"}`。 |
| `doctor` | `{}` | 把体检报告字段直接展开到 payload 顶层，并带 `ok: true`。 |

主机信息字段：`agentVersion`、`protocolVersion`（`"1.0"`）、`hostname`、`os`、`arch`、`pid`、`startedAt`、`uptimeSeconds`、`features`。不包含 Token。

`system` / `ready` 每个连接只发送一次，字段与 `auth` 相同。

### fs 通道

路径被限制在请求的 `workspaceRoot`（信封顶层，或 `payload.workspaceRoot`）内；两者都未提供时使用用户主目录。相对路径相对于该根目录解析，支持 `~` 展开。符号链接会被解析并再次校验，真实目标位于工作区外时返回 `outside_workspace`。删除/重命名源路径时，操作对象是最后一级符号链接本身，不会跟随目标。

| 动作 | payload | 结果/说明 |
| --- | --- | --- |
| `list` | `{"path": ".", "includeIgnored": false}` | 只返回直接子项。`includeIgnored` 可显示重型目录；前端可对子目录再次 `list` 实现按需展开。 |
| `read` | `{"path": "src/main.go", "encoding": "utf8"}` | `encoding` 为 `utf8`（默认）或 `base64`。用 UTF-8 读取非 UTF-8 字节会返回 `invalid_encoding`，此时请使用 `base64`。 |
| `write` | `{"path": "src/main.go", "content": "...", "encoding": "utf8"}` | 自动创建父目录。已有文件保留原权限位，新文件使用 `0644`。通过临时文件 + rename 原子替换。 |
| `mkdir` | `{"path": "a/b"}` | 等价于递归创建目录。 |
| `rename` | `{"from": "a.txt", "to": "b.txt", "overwrite": false}` | `overwrite` 默认 `false`；即使为 `true` 也拒绝覆盖目录。 |
| `delete` | `{"path": "dir", "recursive": true}` | 文件与符号链接不需要标志；目录必须传 `recursive: true`。删除符号链接只删除链接本身。工作区根目录不能删除。 |
| `watch` | `{"path": ".", "id": "可选监听 ID"}` | 递归监听目录。返回 `{"ok": true, "watchId", "root", "path"}`。监听 ID 依次取自 `payload.id`、`payload.watchId`、信封 `sessionId`、payload `sessionId`，都没有时自动生成。 |
| `unwatch` | `{"id": "watch-id"}`（或上述任意 ID 来源） | 停止监听。 |

`list` 结果：

```json
{
  "ok": true,
  "workspaceRoot": "/abs/workspace",
  "path": "/abs/workspace",
  "entries": [
    {
      "name": "src",
      "path": "/abs/workspace/src",
      "relativePath": "src",
      "isDir": true,
      "isSymlink": false,
      "size": 96,
      "modTime": "2026-01-02T03:04:05Z",
      "mode": "drwxr-xr-x"
    }
  ]
}
```

`read` 返回 `path`、`workspaceRoot`、`encoding`、`content`、`size`、`modTime`、`mode`。`write` 返回 `path`、`workspaceRoot`、`encoding`、`size`、`modTime`。

默认忽略的目录（`includeIgnored` 为 true 时除外）：`.git`、`node_modules`、`vendor`、`dist`、`build`、`target`、`.next`、`.nuxt`、`.venv`、`venv`、`__pycache__`、`.idea`、`.cache`、`.turbo`、`coverage`、`.gradle`、`.mypy_cache`、`.pytest_cache`、`Pods`、`.dart_tool`。目录监听同样不会进入这些目录。如果监听路径本身就是被忽略名称的目录，该根目录仍会被监听，只跳过被忽略的后代。

变更事件在 150ms 内防抖合并，格式示例：

```json
{
  "channel": "fs",
  "action": "changed",
  "sessionId": "watch-id",
  "workspaceRoot": "/abs/workspace",
  "payload": {
    "ok": true,
    "watchId": "watch-id",
    "workspaceRoot": "/abs/workspace",
    "path": "/abs/workspace",
    "changes": [
      {"path": "/abs/workspace/a.txt", "relativePath": "a.txt", "op": "create"}
    ],
    "time": "2026-01-02T03:04:05Z"
  }
}
```

`op` 是 `create`、`write`、`remove`、`rename`、`chmod` 中的一项或多项，多项用 `|` 连接；同一路径在一个窗口内的多次操作会合并。监听器自身错误使用通道 `fs`、动作 `error`、错误码 `watch_error`。

### lsp 通道

每个 LSP 会话都是独立的 `stdio` 进程。一条连接可以同时运行多个工作区、多种语言；会话不会在客户端之间共享。客户端负责 LSP 的 `initialize` / `initialized` 握手以及全部 LSP 3.17 语义。

| 动作 | 信封/payload | 结果 |
| --- | --- | --- |
| `start`、`open`、`spawn` | 顶层 `language`（必填）、`workspaceRoot`（默认主目录）、可选或自动生成的 `sessionId`；payload 也可提供回退的 `language`/`workspaceRoot`/`sessionId`。 | `{"ok": true, "sessionId", "language", "workspaceRoot", "command", "args", "source", "pid"}`。 |
| `message`、`send`、`request`、`notify` | 信封 `sessionId`；`payload` 必须是**完整的 LSP JSON 消息**（不带 `Content-Length` 头，也不加包装对象）。 | 写入 stdin 后返回 `{"ok": true, "bytes": N}`。 |
| `stop`、`close` | 信封 `sessionId`。 | 向进程组发送 `SIGTERM`、关闭 stdin，等待最多 2 秒后发送 `SIGKILL`。返回 `{"ok": true, "sessionId", "stopped": true}`。 |
| `list` | — | `{"ok": true, "sessions": [...]}`，包含 `sessionId`、`language`、`workspaceRoot`、`command`、`pid`、`source`、`startedAt`。 |

语言服务器查找优先级：

1. `agent.json` 中的用户配置（`lsp.<language>`）。
2. `~/.foxeditor/lsp/bin/<binary>`。
3. 登录 Shell 的完整 `PATH`。

同一条 WebSocket 连接最多同时运行 16 个 LSP 进程。

默认参数：

| 语言 | 二进制 | 默认参数 |
| --- | --- | --- |
| `go` | `gopls` | 无 |
| `typescript` | `typescript-language-server` | `--stdio` |
| `php` | `intelephense` | `--stdio` |
| `python` | `pyright-langserver` | `--stdio` |
| `rust` | `rust-analyzer` | 无 |
| `cpp` | `clangd` | 无 |
| `lua` | `lua-language-server` | 无 |

事件：

- `lsp` / `message`：`payload` 是服务端 stdout 中读出的**逐字节原始 JSON 消息体**，不重新发送头部，附带 `language` 与 `workspaceRoot`。
- `lsp` / `stderr`：`{"ok": true, "text": "..."}`，用于查看日志，不参与 JSON-RPC 帧。
- `lsp` / `exit`：`{"ok": true, "exitCode": 0, "signal": ""}`。被信号终止时报告 `128 + signal`（例如 `SIGTERM` 为 143），并设置 `signal`。
- `lsp` / `error`：LSP 帧解析错误使用 `{"ok": false, "error": {"code": "lsp_error", ...}}`。stdout 流已失步时进程组会被终止。

帧保证：

- 发送帧严格为 `Content-Length: <字节数>\r\n\r\n` + payload。
- 入站头部上限 64 KiB，负载上限 128 MiB。只解析 `Content-Length`，忽略其他头。长度非法或消息截断会以 `error` 事件终止该会话。
- 同一会话写入 stdin 的操作是串行的。信封中提供 `sessionId` 时，同一会话的动作按到达顺序处理，因此通常可以连续发送 `start` → `message` → `stop`；仍建议等 `start` 响应后再发送 `initialize`。

示例：

```json
{"id":"4fe3...","channel":"lsp","action":"start","sessionId":"go-1","language":"go","workspaceRoot":"/Users/me/project","payload":{}}
{"id":"1a77...","channel":"lsp","action":"message","sessionId":"go-1","payload":{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"processId":null,"rootUri":"file:///Users/me/project","capabilities":{}}}}
```

### installer 通道

| 动作 | 信封/payload | 结果 |
| --- | --- | --- |
| `install` | 顶层 `language`（必填）。可选 `sessionId` 会回显到进度事件中。 | 阻塞直到安装结束，同时持续推送进度。最终响应 `{"ok": true, "language", "binary", "path", "binaries"}`。 |
| `uninstall` | 顶层 `language`（必填）。 | `{"ok": true, "language", "removed": true, "removedPaths": [...]}`。只删除托管文件。 |
| `list`、`status` | — | `{"ok": true, "languages": [...]}`。每项包含 `language`、`name`、`description`、`binary`、`method`、`installed`（托管安装是否存在）、`available`（按正常查找顺序是否可用）、`source`、`path`、`defaultArgs`、`requirements`、`repo`。 |

进度事件使用通道 `installer`、动作 `progress`，payload：

```json
{"language":"typescript","percent":50,"status":"npm: added 3 packages", "done":false}
```

最终成功或失败事件带 `done: true`。失败事件还包含 `error`；请求本身最终仍返回 `ok: false` 的错误负载。百分比单调递增；日志类状态可能重复同一百分比。有 `Content-Length` 时下载报告真实字节进度。同一语言的安装在守护进程内串行化，不同语言可以并行。

安装细节：

- **Go（`gopls`）**：以 `GOBIN=~/.foxeditor/lsp/bin` 执行 `go install golang.org/x/tools/gopls@latest`。
- **TypeScript**：`npm install --prefix <staging> --no-audit --no-fund --save-exact typescript-language-server typescript`，隔离安装到 `lsp/npm/typescript`，成功后原子移动到位；包装脚本为 `lsp/bin/typescript-language-server`。
- **PHP**：隔离 npm 安装 `intelephense`。
- **Python**：隔离 npm 安装 `pyright`；同时暴露 `pyright` 与真正的语言服务器命令 `pyright-langserver`。
- **Rust**：从最新 GitHub Release 下载对应 `darwin/arm64`、`darwin/amd64`、`linux/amd64` 或 `linux/arm64` 的官方 `rust-analyzer-<triple>.gz`（或 `.zip`）；`.gz` 直接解压到 `lsp/bin`。
- **Lua**：解析最新 LuaLS 版本，下载平台归档（`darwin-arm64`、`darwin-x64`、`linux-x64`、`linux-arm64`），完整解压到 `lsp/servers/lua`，再为真实二进制创建包装脚本，保留相邻的运行时文件。
- **C/C++**：`amd64` 下载官方 clangd 归档到 `lsp/servers/cpp`（保留资源目录），并生成 `lsp/bin/clangd`。`arm64` 没有官方发布归档：macOS 先用 `xcrun --find clangd`（Xcode Command Line Tools），再回退到 `brew install llvm`；Linux 先使用现有 `clangd`，再尝试 `apt-get`、`dnf`、`yum` 或 `pacman`（非 root 时使用 `sudo -n`）。错误信息会说明缺少的工具或软件包。

托管目录：

```text
~/.foxeditor/lsp/
├── bin/       # 生成的包装脚本与直接安装的二进制
├── npm/       # 按语言隔离的 npm 前缀
├── servers/   # 解压后的完整发行包（LuaLS、clangd、rust zip）
└── tmp/       # 下载与暂存目录
```

单个资产下载上限 1 GiB；解压上限 2 GiB 与 100,000 个条目。归档路径防护覆盖 zip-slip/tar-slip 以及符号链接/硬链接越界。npm 安装先进入暂存目录，失败的更新不会破坏已有前缀。

### terminal 通道

| 动作 | payload | 结果 |
| --- | --- | --- |
| `create`、`open`、`start` | `{"shell": "/bin/zsh", "args": [...], "cwd": "...", "env": {...}, "cols": 80, "rows": 24}`，均可选。 | 创建 PTY 并启动 Shell。响应 `{"ok": true, "sessionId", "shell", "cwd", "cols", "rows", "pid"}`。 |
| `input` | `{"sessionId": "term-1", "data": "<base64>"}`；也可用 `{"text": "原始 Unicode"}` 或 `{"data": "...", "encoding": "utf8"}`。 | `{"ok": true, "bytes": N}`。 |
| `resize` | `{"sessionId": "term-1", "cols": 120, "rows": 40}`。 | 通过 `pty.Setsize` 调用 `TIOCSWINSZ`。响应 `{"ok": true, "cols", "rows"}`。 |
| `close` | `{"sessionId": "term-1"}`。 | 向进程组发送 `SIGHUP`，关闭 PTY；2 秒后仍未退出则 `SIGKILL`。 |
| `list` | — | `{"ok": true, "sessions": [...]}`。 |

细节：

- 省略 `shell` 时使用用户登录 Shell。省略 `args` 时以 `-l` 启动；传 `"args": []` 则不添加参数。
- 省略 `cwd` 且提供 `workspaceRoot` 时使用工作区；否则使用主目录。允许绝对路径的 `cwd`。
- 默认尺寸 80 × 24。resize 允许 1–1000；create 时 0 表示使用默认值。
- 环境继承登录 Shell PATH，设置 `TERM=xterm-256color` 与 `COLORTERM=truecolor`，并合入 `env` 覆盖。
- `sessionId` 依次取自信封、payload 回退、自动生成。如果希望不等创建响应就发送 `input`/`resize`/`close`，请显式提供它。
- 输出为原始字节的标准 Base64，因为 PTY 输出可能包含任意字节或非法 UTF-8。事件使用通道 `terminal`：
  - `output`：`{"ok": true, "data": "<base64>", "encoding": "base64"}`；
  - `exit`：`{"ok": true, "exitCode": 130, "signal": "interrupt"}`。
- 同一会话的终端动作按到达顺序处理。
- 关闭 WebSocket 会关闭全部 PTY 会话并回收进程组。

### task 通道

| 动作 | payload | 结果 |
| --- | --- | --- |
| `run`、`start` | `{"command": "go test ./...", "cwd": "...", "env": {...}, "shell": "/bin/zsh"}`。省略 `args` 时由登录 Shell 以 `-lc` 执行 `command`；存在 `args`（包括 `[]`）时直接 exec `command` + 参数。 | 立即确认：`{"ok": true, "sessionId", "pid", "command", "mode", "cwd"}`。 |
| `exec` | `{"command": "go", "args": ["test", "./..."], "cwd": "..."}`。 | 始终直接 exec；`args` 可选。 |
| `cancel` | `{"sessionId": "task-1"}`。 | 向整个进程组发送 `SIGTERM`，2 秒后仍存活则 `SIGKILL`。立即返回，随后推送 `exit` 事件。 |
| `list` | — | `{"ok": true, "tasks": [...]}`，包含 `sessionId`、`command`、`mode`、`cwd`、`pid`、`startedAt`。 |

细节：

- 任务在独立进程组中启动。`cancel`、连接关闭与 Agent 关闭都会向整个进程组发信号，因此构建工具与 Shell 子进程都会被包含。
- `stdin` 为 `/dev/null`；交互式程序请使用 `terminal`。
- 提供 `workspaceRoot` 时 `cwd` 默认为工作区，否则默认为主目录。允许工作区外的绝对 `cwd`，因为任务/终端命令本身没有沙箱。
- 直接模式下不带斜杠的可执行文件通过登录 Shell PATH 解析。`env` 在 PATH 设置之后合并覆盖。
- 输出事件使用通道 `task`、动作 `output`，包含 `stream`（`stdout` 或 `stderr`）、`data`（Base64）和 `encoding: "base64"`。
- 最终事件为 `task` / `exit`，payload 为 `{"ok": true, "exitCode": N, "signal": "..."}`。被信号终止的进程报告 `128 + signal` 并设置 `signal`。两个输出流会在 `exit` 之前尽量排空（有界等待，之后关闭管道）。
- `run` / `exec` 立即确认启动；最终退出码必须通过事件获取。
- 同一会话的任务动作按到达顺序处理，因此 `run` 后立刻 `cancel` 的顺序会得到保留。

## Go Mobile 客户端 SDK

公开的 `agent/` 包是守护进程的 Go 客户端，面向 Go Mobile 绑定设计。`make client` 会把它构建为 `dist/FoxEditorAgent.xcframework`，包含 iOS 真机、iOS 模拟器与 macOS 切片。SDK 实现了经认证的发现、证书固定、Token 鉴权、请求/响应关联与有序事件分发，并为六个通道提供类型化方法。

构建客户端需要 macOS、完整 Xcode，以及 `mobilebuild/` 模块所需的 Go 1.26 或更新版本；守护进程与根模块仍使用 Go 1.23 构建。先安装一次匹配的 Go Mobile 工具，然后构建：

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

远程开发（Agent 局域网配置、发现/TLS、打开远程目录、目录与文件读写、变更监听、LSP、终端与任务）见 [远程开发](docs/swift-package.zh-CN.md#远程开发)。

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

- 连接其他机器时使用 `try client.discoverServers(0, timeoutMilliseconds: 3000)` 与 `try client.connect(server, handler: events)`。发现需要 Token，且 Token 从不通过 UDP 发送；`connect` 使用 `wss://` 并固定发现的证书指纹。没有指纹的非回环端点会被拒绝。
- 网络调用会阻塞调用线程，请在主线程之外调用。事件回调在后台 goroutine 上串行执行，UI 更新应切回主队列。回调中可以调用 Session 方法，包括 `close()`。
- `OnClosed` 只用于意外断连；显式调用 `session.close()` 不会触发它。Session 只能使用一次；`Client` 可以创建多个 Session。
- 类型化方法会把协议失败桥接为 `NSError`，消息格式为 `"<code>: <message>"`。应用需要直接读取 `Response.errorCode` 时，使用 `session.request(_:)`。
- iOS 以及 macOS 的局域网使用需要 `NSLocalNetworkUsageDescription`；启用沙盒的 macOS 应用还需开启 `com.apple.security.network.client` 权限。

完整的 Swift API、发现/TLS 流程、错误处理、回调规则与平台说明见 [Go Mobile 客户端 SDK 指南](docs/client.zh-CN.md)。Package 接入见 [Swift Package 指南](docs/swift-package.zh-CN.md)。

## 错误码对照

所有协议失败都以错误对象返回：`error.code` 是稳定、机器可读的错误码，`error.message` 是英文的人类可读信息。具体操作可以在保持错误码不变的前提下附带更详细的英文描述。错误码的唯一来源是 `internal/protocol/errors.go`，默认对照表如下。

```json
{"ok": false, "error": {"code": "invalid_request", "message": "The request is invalid."}}
```

| 错误码 | 分类 | 默认英文信息 |
| --- | --- | --- |
| `already_exists` | filesystem | The target already exists. |
| `canceled` | protocol | The request was canceled. |
| `closed` | session | The relevant manager or pool is closed. |
| `command_not_found` | task | The command was not found or is not executable. |
| `download_failed` | installer | The download failed. |
| `feature_disabled` | protocol | This feature is disabled in the agent configuration. |
| `file_too_large` | filesystem | The file exceeds the configured size limit. |
| `install_failed` | installer | The language server installation failed. |
| `internal` | protocol | The agent encountered an internal error. |
| `invalid_encoding` | filesystem | The requested encoding is invalid or the content cannot be decoded. |
| `invalid_language` | lsp | The requested language is not supported. |
| `invalid_path` | filesystem | The supplied path is invalid. |
| `invalid_request` | protocol | The request is invalid. |
| `io_error` | filesystem | A filesystem operation failed. |
| `is_directory` | filesystem | The path is a directory. |
| `lsp_error` | lsp | The language server reported an error. |
| `missing_toolchain` | installer | A required build or package tool is not installed. |
| `not_directory` | filesystem | The path is not a directory. |
| `not_found` | filesystem | The requested resource was not found. |
| `not_installed` | installer | The language server is not installed in the managed directory. |
| `outside_workspace` | filesystem | The resolved path is outside the workspace root. |
| `permission_denied` | filesystem | Permission to access the path was denied. |
| `pool_limit_reached` | lsp | The maximum number of LSP processes for this connection has been reached. |
| `rate_limited` | auth | Too many failed authentication attempts. Try again later. |
| `resize_failed` | terminal | The terminal could not be resized. |
| `server_not_found` | lsp | The language server executable was not found. |
| `session_exists` | session | A session with this id already exists. |
| `session_not_found` | session | No session exists with this id. |
| `start_failed` | session | The process could not be started. |
| `unauthorized` | auth | Missing or invalid Bearer token. |
| `unsafe_archive` | installer | The archive contains an unsafe path or link. |
| `unsupported_action` | protocol | The requested action is not supported by this channel. |
| `unsupported_channel` | protocol | The requested channel is not supported. |
| `unsupported_target` | installer | The current OS/architecture is not supported by this operation. |
| `watch_error` | filesystem | The filesystem watcher reported an error. |
| `watch_exists` | filesystem | A filesystem watch with this id already exists. |
| `watch_not_found` | filesystem | No filesystem watch exists with this id. |
| `write_failed` | session | Data could not be written to the process. |

HTTP 升级失败同样使用这些错误码（`unauthorized`、`rate_limited`），通道错误事件也使用它们（`watch_error`、`lsp_error`）。在 Go 中，`protocol.ErrorCodeSpecs()` 返回完整对照表，`protocol.DefaultErrorMessage(code)` 解析默认信息；未知错误码回退为 `An unknown error occurred.`。

## 语言服务器注册表

| 语言 | 服务器 | 安装方式 | 说明 |
| --- | --- | --- | --- |
| `go` | `gopls` | `go install` | 需要 Go。`GOBIN` 指向 `~/.foxeditor/lsp/bin`。 |
| `typescript` | `typescript-language-server` | npm 隔离前缀 | 同一前缀中安装 `typescript` 依赖。默认参数 `--stdio`。 |
| `php` | `intelephense` | npm 隔离前缀 | 默认参数 `--stdio`。 |
| `python` | `pyright-langserver`（Pyright） | npm 隔离前缀 | npm 包为 `pyright`；同时暴露 `pyright` 与 `pyright-langserver` 包装脚本。默认参数 `--stdio`。 |
| `rust` | `rust-analyzer` | GitHub Releases | 各系统架构的官方归档。 |
| `cpp` | `clangd` | GitHub Releases（amd64）；Xcode CLT/Homebrew/系统包（arm64） | clangd 官方当前只发布 x86_64 归档。 |
| `lua` | `lua-language-server` | GitHub Releases | 保留完整 LuaLS 发行包。 |

安装器是自包含的：发行版解析、下载、安全解压、包装脚本与托管状态列表。发行包完整性依赖到配置的 GitHub 仓库的 HTTPS；安装脚本为归档额外提供可选 SHA-256 校验。`doctor` 会报告每个服务器的最终来源与路径。

## 系统服务

### macOS

```bash
foxeditor-agent service install
foxeditor-agent service status
foxeditor-agent service uninstall
```

- 安装路径：`~/Library/LaunchAgents/app.foxterm.foxeditor.agent.plist`。
- Label：`app.foxterm.foxeditor.agent`。
- ProgramArguments：`<Agent 绝对路径> start`。
- 开启 `RunAtLoad` 与 `KeepAlive`，`ProcessType` 为 `Background`。
- 日志：`~/.foxeditor/logs/agent.out.log` 与 `~/.foxeditor/logs/agent.err.log`。
- 请以桌面登录用户执行，不要使用 root/sudo；root 所有的 LaunchAgent 与配置目录会破坏用户级服务。
- 安装会写入 plist，执行 `launchctl bootout`（忽略“未加载”错误），再执行 `launchctl bootstrap gui/<uid> <plist>`（失败时重试一次）。
- 卸载会 bootout 并删除 plist，日志保留。
- 安装或卸载时还会卸载预发布阶段的 `app.foxterm.agent` 标签并删除其 plist，避免升级后的机器同时运行两个 Agent。
- 状态查询检查 plist 与 `launchctl print gui/<uid>/app.foxterm.foxeditor.agent`。

### Linux

```bash
sudo foxeditor-agent service install
foxeditor-agent service status
sudo foxeditor-agent service uninstall
```

- 单元路径：`/etc/systemd/system/foxeditor-agent.service`。
- Documentation：`https://github.com/foxterm/foxeditor-agent`。
- 通过 `sudo` 调用时，服务以 `SUDO_USER` 身份、该用户的主目录和主组运行；直接以 root 调用则以 root 运行——除非确有必要，否则不要这样做。
- `Environment="HOME=<目标用户主目录>"` 保证读取正确的 `~/.foxeditor/agent.json`。
- ExecStart：`<Agent 绝对路径> start`；`Restart=on-failure`；`RestartSec=3`；`LimitNOFILE=65536`。
- 安装写入单元后执行 `systemctl daemon-reload` 与 `systemctl enable --now foxeditor-agent.service`；失败时会回滚单元文件。
- 卸载执行 `systemctl disable --now`、删除单元、reload systemd 并 reset failed，可重复执行。
- 状态查询检查单元文件与 `systemctl is-active`。

生成的 systemd 单元会转义路径中的空格、引号、`%` 说明符与 `$` 展开。两种服务都依赖安装时记录的 Agent 绝对路径；安装服务前请把二进制放到稳定位置。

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
- 源码编译在含 `go.mod` 的本地源码目录直接构建；否则克隆 `FOXEDITOR_AGENT_REPO`（可选 `FOXEDITOR_AGENT_SOURCE_REF`）。需要 Go 1.23+，克隆时需要 git。

选项：`--lang <en|zh>`、`--binary <路径|URL>`、`--prefix <dir>`、`--service`、`--no-service`、`--from-source`、`--release`、`--force`（Release 方式）、`-h/--help`。

环境变量：`FOXEDITOR_LANG`（脚本语言）、`FOXEDITOR_AGENT_PREFIX`、`FOXEDITOR_AGENT_BINARY`、`FOXEDITOR_AGENT_REPO`、`FOXEDITOR_AGENT_SOURCE_REF`、`FOXEDITOR_AGENT_RELEASE_URL`、`FOXEDITOR_AGENT_VERSION`、`FOXEDITOR_AGENT_SHA256`。

安装方式明细：

1. 本地 dist 二进制：在包含 `dist/foxeditor-agent-<platform>` 的源码目录中运行时（例如执行 `make dist` 后），非交互运行会自动使用该二进制，交互式安装方式提示也把它作为默认值；传入 `--release` 可强制改用最新 Release。
2. `--binary <路径|URL>`：安装提供的预编译二进制（始终替换当前版本）。URL 会被下载；gzip tar 归档会被解压并安装其中的根目录 `foxeditor-agent`。可用 `FOXEDITOR_AGENT_SHA256` 校验下载文件。
3. `--from-source`：本地源码目录含 `go.mod` 时直接构建；否则克隆 `FOXEDITOR_AGENT_REPO`（可选 `FOXEDITOR_AGENT_SOURCE_REF`）。需要 Go 1.23+，克隆需要 git；版本来自 `FOXEDITOR_AGENT_VERSION`（默认 `0.1.0`）。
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

`make dist` 还会为每个目标生成 `foxeditor-agent-<os>-<arch>.tar.gz`、对应的 `.sha256`、`VERSION` 与 `SHA256SUMS`。可以设置 `VERSION`、`COMMIT`、`BUILD_DATE` 覆盖嵌入元数据。所有构建均使用 `CGO_ENABLED=0`；Go 版本与依赖固定在 `go.mod`/`go.sum`。

### CI 与发布

GitHub Actions 工作流位于 `.github/workflows/`：

- `ci.yml` 在 Ubuntu 上构建并上传四平台发布归档；为加快构建，CI 中有意跳过测试。
- `release.yml` 在推送 `v*` Tag 时运行：用 Tag 元数据构建全部发布归档，并创建包含归档、校验文件、`VERSION` 与 `SHA256SUMS` 的 GitHub Release；发布过程不运行测试。

Go Mobile 客户端 XCFramework 通过 `make client` 在 macOS 本地构建，不包含在 Linux CI 工作流中。构建出的框架会提交到 `dist/FoxEditorAgent.xcframework`，因此 SwiftPM 使用方可以直接使用该 package。

GitHub Actions 工作流当前会跳过测试；打 Tag 前请在本地运行 `make check` 与 `make test-race`。`bash -n scripts/install.sh` 也是一个快速本地检查。

推送版本 Tag 即可发布：

```bash
git tag v0.1.0
git push origin v0.1.0
```

Tag 去掉前导 `v` 后嵌入为二进制版本。一行安装脚本使用最新发布的 GitHub Release。

测试套件自包含，不依赖网络；使用 `TMPDIR` 下的临时目录。在受限环境中可以把 `TMPDIR` 设置到任意可写位置。测试覆盖：

- 配置生成、安全权限、LAN 默认值/校验、部分配置文件默认值和 Token 轮换。
- 错误码对照表的完整性、稳定排序与英文默认信息。
- 文件系统越界约束（含符号链接逃逸）、编码、原子写入、权限保持、重命名/删除语义与防抖监听。
- LSP `Content-Length` 解析、非法头部、通过伪 LSP 测试二进制验证的进程池、解析优先级（配置 → 托管 → 登录 PATH）、归档安全解压与安装器元数据。
- PTY 输入输出、窗口缩放、关闭行为与退出码。
- 任务流式输出、环境变量、直连/Shell 模式与进程组取消。
- LAN TLS 身份生成/固定、发现报文 MAC/篡改校验、UDP 发现客户端/服务端行为与 TLS LAN 监听集成。
- WebSocket 鉴权锁定、握手、fs 监听事件、任务/终端流、经 `/bin/cat` 往返的 LSP 帧、功能开关、未知通道与优雅关闭。
- Go Mobile 客户端集成：回环与发现的 LAN 连接、证书固定、类型化通道方法、有序事件、意外断连、回调重入与请求超时。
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
├── internal/protocol/envelope.go   # 统一 JSON 信封与辅助类型
├── internal/protocol/errors.go     # 集中错误码、分类与英文默认信息
├── internal/protocol/envelope_test.go
├── internal/protocol/errors_test.go
├── internal/shellenv/shellenv.go   # 登录 Shell/PATH 发现与环境变量工具
├── internal/shellenv/shellenv_test.go
├── internal/fs/fs_manager.go       # 工作区文件操作 + fsnotify 监听
├── internal/fs/fs_manager_test.go
├── internal/lsp/pool.go            # LSP stdio 进程池、Content-Length 编解码、解析器
├── internal/lsp/installer.go       # 语言注册表、下载/解压/安装/卸载
├── internal/lsp/doctor.go          # 环境体检
├── internal/lsp/pool_test.go
├── internal/lsp/installer_test.go
├── internal/terminal/pty_mgr.go    # PTY 会话与窗口缩放
├── internal/terminal/pty_mgr_test.go
├── internal/task/runner.go         # 流式命令与进程组取消
├── internal/task/runner_test.go
├── internal/service/daemon.go      # launchd/systemd 服务管理
├── internal/service/daemon_test.go
├── internal/server/ws_server.go    # HTTP/WS、鉴权限流、连接生命周期、路由
├── internal/server/handlers.go     # 通道处理器
├── internal/server/server_test.go
├── internal/lan/identity.go        # 自签 LAN TLS 身份、证书生成与指纹
├── internal/lan/identity_test.go
├── internal/discovery/protocol.go  # UDP 发现报文格式与 HMAC 密钥
├── internal/discovery/server.go    # 认证 UDP 发现应答器
├── internal/discovery/client.go    # 发现查询客户端与验证结果
├── internal/discovery/discovery_test.go
├── Makefile
├── Package.swift                   # Swift Package Manager manifest（已提交的 XCFramework binary target）
├── dist/FoxEditorAgent.xcframework  # 已提交的 SwiftPM binary target（用 make client 重新构建）
├── go.mod
├── go.sum
├── README.md
├── README.zh-CN.md
└── .gitignore
```

在原始十文件结构之外追加的模块（`shellenv`、`server/handlers.go`、`lsp/doctor.go`、`lan`、`discovery`、测试）把连接生命周期与通道请求解析、LAN TLS 和 UDP 发现分离，并让安装器、任务和诊断共享同一套 Shell 发现逻辑。`agent/` 包与 `mobilebuild/` 模块在不改变守护进程 Go 1.23 根模块的前提下增加了 Go Mobile 客户端。

## 故障排查

- **某语言返回 `server_not_found`**：运行 `foxeditor-agent doctor`，再执行 `foxeditor-agent lsp install <language>`。用 `lsp list` 确认来源为 `source=managed` 或 `source=path`。
- **作为服务启动后找不到 Go、npm 等工具**：先用 `doctor` 检查登录 Shell PATH。nvm/Homebrew 等通常写在交互式启动文件中，Agent 通过 `-ilc` 加载；查询失败时查看 `Shell error` 字段。
- **语言服务器用错二进制**：用户 `lsp` 覆盖优先；查看启动结果里的 `source`。修改或删除覆盖，或提供明确的 `args`。
- **鉴权循环 / 429**：连续 5 次失败会锁定对端 IP 60 秒，请按 `Retry-After` 等待。限流使用 TCP 对端 IP，不读取代理头。
- **无法远程连接**：本机监听只接受回环连接。请使用 `foxeditor-agent discover` 并连接已验证的 `wss://` 端点，或使用 SSH 隧道（例如 `ssh -L 58920:127.0.0.1:58920 user@host`）。
- **局域网发现不到服务**：确认 `lan.enabled` 与 `lan.discovery_enabled` 为 `true`，防火墙放行 UDP 58920 与 TCP 58921，并在同一网段执行 `discover`。没有 `agent.json` 的客户端需要传 `--token`。
- **局域网 TLS 证书错误**：LAN 证书为自签，不受系统根证书信任；客户端必须固定经认证发现返回的 SHA-256 指纹。
- **macOS 服务启动失败**：不要加 `sudo`，确认已登录图形会话，并查看 `~/.foxeditor/logs/agent.err.log`。
- **Linux 服务启动失败**：运行 `sudo journalctl -u foxeditor-agent -n 100 --no-pager`，确认单元中的二进制路径仍然存在且调用用户有权限访问。
- **arm64 上的 clangd**：官方归档只有 x86_64。macOS 安装 Xcode Command Line Tools 或 `brew install llvm`；Linux 用系统包管理器安装 `clangd`。`lsp install cpp` 会检测并包装可用二进制。
- **运行中执行了 `token --rotate`**：需要重启 Agent；进程仍使用启动时加载的 Token。
- **文件系统操作返回 `outside_workspace`**：符号链接或 `..` 组件解析后位于工作区外。请选择正确的工作区根目录，或改用工作区内路径。

## 许可证

MIT License，详见 [LICENSE](LICENSE)。
