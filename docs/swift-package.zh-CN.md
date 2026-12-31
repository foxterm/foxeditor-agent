# Swift Package

[English](swift-package.md) | **简体中文** | [项目 README](../README.zh-CN.md)

本仓库是一个 Swift Package，以预编译 XCFramework 的形式分发 FoxEditor Agent
Swift SDK。把 `FoxEditorAgent` 库产品加入 iOS 或 macOS target，即可通过
QUIC 连接本机或远程 Agent。这个 package 不编译 Go；只有维护者重新构建仓库中
提交的 XCFramework 时，才需要 Go、gomobile 和完整 Xcode。

生成的 Swift API 说明见
[Go Mobile 客户端 SDK 指南](client.zh-CN.md)。本文介绍如何添加 package、支持的平台、
最小连接示例、依赖更新方式与常见问题。

## Package 信息

| 项目 | 值 |
| --- | --- |
| Package 标识 | `foxeditor-agent` |
| 库产品 | `FoxEditorAgent` |
| Swift 模块 | `FoxEditorAgent` |
| Manifest | `Package.swift`（`swift-tools-version: 6.0`） |
| Binary target | `dist/FoxEditorAgent.xcframework`（已提交） |
| 最低部署目标 | iOS 14.0、macOS 14.0 |

使用本地路径依赖时，SwiftPM 使用检出目录名作为 package 标识；如果目录名不是
`foxeditor-agent`，请在 `.product(package:)` 中使用实际的目录名。Git URL 依赖使用仓库名。
下文示例假设目录名为 `foxeditor-agent`。

## 环境要求与支持的目标

- Xcode 16 或更新版本，`Package.swift` 使用的 Swift 6.0 工具链由它提供。
- App target 的最低部署目标为 iOS 14.0 或更高，或者 macOS 14.0 或更高。
- 使用方不需要 Go 工具链、gomobile，也不需要单独下载框架。XCFramework 已包含在仓库中；
  通过 Git 依赖添加时只会下载仓库本身。
- 框架是静态库，由 Swift Package Manager 负责链接，不需要手动嵌入，也不需要
  bridging header。

XCFramework 包含以下切片：

| 目标 | 架构 |
| --- | --- |
| iOS 真机 | arm64 |
| iOS 模拟器 | arm64、x86_64 |
| macOS | arm64、x86_64 |

预编译框架不包含 Mac Catalyst、tvOS、watchOS 与 visionOS 切片。不要在链接
package 产品的同时再手动链接 XCFramework，否则会重复符号并可能出现
`Multiple commands produce` 构建错误。

## 在 Xcode 中添加 package

1. 打开 App 工程，选择 **File > Add Package Dependencies...**。
2. 使用 Git 依赖时输入
   `https://github.com/foxterm/foxeditor-agent.git`，并选择依赖规则：
   - 仓库存在匹配的版本 Tag 时，可选择 **Up to Next Major Version** 等版本规则；
   - 需要最新源码或固定提交时，选择 **Branch**（`main`）或 **Commit**。没有匹配
     Tag 时，版本规则无法解析。

   使用本地源码时，点击 **Add Local...**，选择 `foxeditor-agent` 目录。
3. 添加 package，并为 App target 选择 **FoxEditorAgent** 库产品。它会出现在
   **Frameworks, Libraries, and Embedded Content** 中。Xcode 会自动链接这个静态框架，
   不需要手动把它加入 **Embed Frameworks**。
4. 导入模块：

   ```swift
   import FoxEditorAgent
   ```

## 在 Package.swift 中添加 package

使用本地源码时，加入 package 路径，并在 target 的依赖中选择 `FoxEditorAgent` 产品：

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

使用 Git 依赖时，把本地路径换成仓库地址：

```swift
dependencies: [
    // 跟踪 main；需要固定版本时改用带已有版本 Tag 的 `from:`，或用
    // `revision:` 指定提交哈希。
    .package(url: "https://github.com/foxterm/foxeditor-agent.git", branch: "main"),
],
```

SwiftPM 的版本约束（例如 `.package(url: "...", from: "1.2.3")`）只有在仓库存在匹配的
版本 Tag 时才能解析。分支依赖跟随该分支的最新提交；revision 依赖固定到某个提交。
使用方 target 的平台声明至少应为 iOS 14.0 或 macOS 14.0。

修改 manifest 后，可运行 `swift package resolve` 与 `swift build`（macOS package），
或让 Xcode 解析 package。

## 最小连接示例

```swift
import Foundation
import FoxEditorAgent

final class AgentEvents: NSObject, FoxEditorAgentEventHandlerProtocol {
    func onEvent(_ event: FoxEditorAgentEvent?) {
        // 文件系统、LSP、终端与任务事件在这里送达。
    }

    func onClosed(_ reason: String?) {
        // 意外断开；按需重新连接。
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

Client 与 Session 方法会阻塞调用线程，请放在后台队列调用，不要在主线程序列上调用。
事件回调在后台分发线程中按顺序执行，更新 UI 需要切回主线程。本示例连接本机回环监听
（`127.0.0.1:58920`，QUIC/TLS）。连接其他机器的 Agent 请见[远程开发](#远程开发)；该流程使用
mDNS 发现、QUIC/TLS 与 Token 双向握手。

发布 App 前还需要：

- 把访问 Token 保存在 Keychain 等安全存储中，并把它当作凭据对待：通过 terminal 与
  task 通道可以执行命令。
- Session 会在短暂传输中断后自动重连并重放缓冲事件。若 iOS 挂起时间超过 Agent 的
  `session_resume_seconds`，断开期间会话会过期，恢复后调用 `onClosed`；此时请创建新 Session。

发现、请求/响应 API、事件、回调规则与平台注意事项见
[Go Mobile 客户端 SDK 指南](client.zh-CN.md)。

## 远程开发

另一台机器上的 Agent 可以通过局域网端点提供相同的文件系统、语言服务器、终端与任务
能力。Swift API 不变：所有路径、语言服务器、Shell 与命令都作用于远程主机。本节介绍
Agent 准备、连接、打开远程目录、编辑文件与监听变更。

### 准备远程 Agent

局域网 QUIC 监听（`lan.port` 默认 0，随机端口）和 mDNS 发布（UDP 5353）默认开启。远程
机器上的最小 `agent.json`：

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

- 防火墙放行 UDP 5353（mDNS）与实际 QUIC UDP 端口。需要稳定防火墙/NAT 规则时，把 `lan.port` 配置为固定值。
- 在远程机器上执行 `foxeditor-agent token` 获取访问 Token。
- 修改 `agent.json` 后重启 Agent。
- 首次启动时会在 `~/.foxeditor/tls/` 下生成自签 TLS 身份，本机与局域网共用。客户端可以使用
  mDNS TXT 中的 SHA-256 指纹固定证书；真正的认证由 Token 双向握手完成。删除 `server.crt`
  与 `server.key` 会轮换身份，客户端需要重新发现。
- 把 `lan.enabled` 设为 `false` 并重启可关闭远程访问。本机回环监听仍可用，可通过 SSH
  隧道连接。

### 发现与连接

`discoverServers` 使用 mDNS 浏览服务，不需要 Token，也不把 Token 写入 mDNS。`connect`
使用发现的 QUIC 端点并执行 Token 双向握手；TXT 有指纹时固定证书。请在 Session 使用期间
保持事件处理器对象引用。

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
        // Session 已永久结束；如需要请创建新 Session。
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

多个 Agent 应答时，可按 `server.hostname` 或 `server.address` 选择。mDNS 无法跨子网或
VPN 时，使用已知端点与受信任指纹连接：

```swift
let session = try client.connectEndpoint(
    "192.168.1.20",
    port: 58921,
    fingerprint: "0123...cdef", // 64 hex characters; colons are accepted.
    handler: events
)
```

没有指纹的非回环端点会在任何网络 I/O 之前被拒绝。

### 打开远程目录

Agent 没有服务端的“打开项目”调用：打开远程目录是指选择远程主机上已存在的目录，并把它
作为文件系统、LSP、终端与任务请求的 `workspaceRoot`。文件系统通道会在该根目录内解析
相对路径，并以 `outside_workspace` 拒绝符号链接越界。

从远程用户主目录开始浏览时传入空 `workspaceRoot`；结果会返回解析后的根目录。用户打开
项目时，用目录条目的绝对路径作为新的根目录。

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

目录必须在远程主机上存在；无效路径返回 `invalid_request`。

### 浏览与编辑远程文件

以下片段假设已有连接的 `session` 与选定的 `workspace` 根目录。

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

- `listFiles` 只返回直接子项；对子目录再次调用即可展开目录树。`includeIgnored: false` 会
  隐藏 `.git`、`node_modules`、`build`、`dist` 等重型目录；传入 `true` 可显示。
- `readFile` 的 `encoding` 为空时默认 UTF-8。以 UTF-8 读取非 UTF-8 内容会以
  `invalid_encoding` 失败；任意字节请使用 `"base64"`。返回的 `content` 已是解码后的
  `Data`。
- `writeTextFile` 要求有效 UTF-8；`writeFile` 接受任意 `Data`。写入会创建缺失的父目录，
  保留已有文件权限，新文件使用 `0644`，并以原子方式替换目标。
- `mkdir` 递归创建目录。`rename` 默认不覆盖，且从不覆盖目录。`delete` 删除目录时需要
  `recursive: true`，且不能删除工作区根目录。
- 文件路径限制在 `workspaceRoot` 内；`outside_workspace` 表示越界尝试。

### 监听远程变更

`watch` 递归监听远程目录，并按 150 ms 合并变更。批次使用 `fs` 通道、`changed` 动作，
`sessionId` 为 watch ID。上面的 `RemoteEvents` 会打印合并后的变更。注册监听：

```swift
let watch = try session.watch(workspace, path: ".", watchID: "remote-files-1")
print("watching \(watch.path) as \(watch.watchID)")

// When the UI no longer needs updates:
try session.unwatch("remote-files-1")
```

- 以 `event.channel == "fs"` 与 `event.sessionID == watch.watchID` 过滤事件。每个
  `change(at:)` 条目包含 `path`、`relativePath` 与 `op`（`create`、`write`、`remove`、
  `rename`、`chmod`，可能以 `|` 连接）。
- 监听错误使用 `fs` 通道、`error` 动作，错误码为 `watch_error`。
- 被忽略的目录不会遍历，除非它本身就是显式指定的监听根目录。监听在传输断开后保留 `session_resume_seconds` 并由同一 Session 自动重新接入；Agent 重启后不保留。

### 远程语言服务器、终端、任务与安装器

其余客户端 API 原样运行在远程主机上，使用同一个 `session` 与 `workspace`：

| 能力 | Swift API | 运行位置 |
| --- | --- | --- |
| 语言服务器 | `startLSP`、`sendLSPMessage`、`listLSP`、`stopLSP` | 远程 Agent 主机；客户端仍负责 LSP 握手 |
| 终端 | `createTerminal`、`sendTerminalInput`、`sendTerminalText`、`resizeTerminal`、`listTerminals`、`closeTerminal` | 远程 PTY Shell |
| 任务 | `runTask`、`cancelTask`、`listTasks` | 远程进程（`stdin` 为 `/dev/null`；交互式程序请使用终端） |
| 安装器 | `listInstallerLanguages`、`installLanguage`、`uninstallLanguage` | 远程 `~/.foxeditor/lsp/` |

完整 API 见 [LSP](client.zh-CN.md#lsp)、[终端](client.zh-CN.md#终端)、
[任务](client.zh-CN.md#任务) 与 [安装器](client.zh-CN.md#安装器)。例如远程终端：

```swift
let terminalOptions = FoxEditorAgentTerminalOptions()
terminalOptions.workspaceRoot = workspace
terminalOptions.sessionID = "term-1"
let terminal = try session.createTerminal(terminalOptions)
print("remote shell pid \(terminal.pid) in \(terminal.cwd)")
try session.sendTerminalText("term-1", text: "git status\n")
```

终端输出以 `terminal`/`output` 事件送达。请把解码后的 `Data` 交给终端模拟器；Agent
不渲染转义序列。

### 网络权限与安全

- App 使用局域网发现或连接非回环 Agent 时，在 `Info.plist` 添加
  `NSLocalNetworkUsageDescription`。沙盒化的 macOS App 启用
  `com.apple.security.network.client` entitlement。
- mDNS 发现不会跨路由器、VPN 或启用客户端隔离的 Wi-Fi；这些环境请改用 `connectEndpoint`
  指定局域网地址、端口与受信任指纹。如果必须关闭 LAN 监听，可通过 SSH 转发远程回环
  端口，并用 `connectLocal` 连接转发端口。
- 证书为自签；客户端可用 mDNS TXT 指纹固定，但 Token 只以派生 HMAC 证明的形式出现，
  从不写入 mDNS。iOS 上 `discoverServers` 使用 Go 原始组播，需要
  `com.apple.developer.networking.multicast` entitlement；更推荐原生 Bonjour 浏览后调用
  `connectEndpoint`。轮换 TLS 身份后需要重新发现。
- iOS 需要 `NSLocalNetworkUsageDescription` 和本地网络用户授权；沙盒化 macOS App 需要网络权限。
- 访问 Token 可以读写 `workspaceRoot` 内的文件，并通过 `terminal`、`task`、`lsp` 执行
  命令、语言服务器与安装器。这些进程通道不受工作区沙箱限制。请像 SSH 私钥一样保管
  Token；用 `foxeditor-agent token --rotate` 轮换，重启 Agent 并更新客户端。
- Session 会自动重连，并在 `session_resume_seconds`（默认 300）内重新接入终端、LSP、任务
  与文件监听会话。服务端主动关闭（Token 轮换或 Agent 停止）不会重连，会调用 `onClosed`。
  传输断开时本机端口转发会被关闭，重连后需重新打开。逻辑会话不会在 Agent 重启后保留。

## API 指南

[Go Mobile 客户端 SDK 指南](client.zh-CN.md)详细说明生成的 API：

- [发现与 TLS](client.zh-CN.md#发现与-tls)
- [Session API](client.zh-CN.md#session-api) — 文件系统、LSP、安装器、终端、
  任务与端口转发
- [事件](client.zh-CN.md#事件)
- [错误处理](client.zh-CN.md#错误处理)
- [平台注意事项](client.zh-CN.md#平台注意事项)

## 更新 package

- **本地 package：** 拉取仓库更新，Xcode 会使用检出目录中的文件；重新构建 App 即可
  使用新的框架。
- **Git 依赖：** 在 Xcode 中选择 **File > Packages > Update to Latest Package Versions**，
  或在使用命令行构建时执行 `swift package update`。
- 分支依赖跟随分支最新提交；版本依赖只在切换到新版本时变化。App 应提交
  `Package.resolved`，让每次构建解析到同一 revision。
- XCFramework 已提交在 `dist/FoxEditorAgent.xcframework`。使用方不需要执行
  `make client`，也不需要下载 Release 资产；修改 Go 客户端后由维护者重新构建并提交。

## 重新构建 XCFramework

只有修改 Go 客户端的维护者需要执行这个仅限 macOS 的构建。它需要完整 Xcode 安装，
以及 `mobilebuild/` 模块所需的 Go 1.26 或更新版本。完整的工具链与环境说明见
[构建 XCFramework](client.zh-CN.md#构建-xcframework)。

```bash
make client-tools   # install gomobile/gobind matching mobilebuild/go.mod
make client         # 重新构建 dist/FoxEditorAgent.xcframework
```

随后把更新后的 `dist/FoxEditorAgent.xcframework` 与 Go 改动一起提交。

## 常见问题

- **`The package product 'FoxEditorAgent' requires minimum platform version 14.0...`**：
  把 App target 的最低部署目标提高到 iOS 14.0 或 macOS 14.0，或者用更低的最低版本
  重新构建 XCFramework。
- **`No versions of foxeditor-agent satisfy...`**：版本规则需要匹配的 Tag。改用
  `branch: "main"`、具体提交的 `revision:` 或本地路径。
- **`No such module 'FoxEditorAgent'`**：确认 target 已链接 `FoxEditorAgent` 产品，
  重新解析 package 并清理构建目录；同时确认 Xcode 使用的是 Swift 6.0 工具链。
- **`Multiple commands produce...` 或重复符号**：手动链接的 XCFramework 与 Swift
  package 产品同时存在，删除其中一个。
- **不支持的平台错误**：预编译框架不包含 Mac Catalyst、tvOS、watchOS 与 visionOS 切片。
- **Manifest 或 Swift tools 版本错误**：升级到 Xcode 16 或更新版本。
- **检出目录找不到 binary target**：确认检出内容包含
  `dist/FoxEditorAgent.xcframework`（尤其是使用 sparse checkout 时），或执行
  `make client` 重新生成。
- **iOS 或沙盒化 macOS App 的局域网连接失败**：添加
  `NSLocalNetworkUsageDescription`，沙盒化 macOS App 还需要
  `com.apple.security.network.client` entitlement。
- **无法发现远程 Agent**：确认 Agent 位于同一网络、mDNS 的 UDP 5353 与实际 QUIC UDP 端口
  已放行，且 Wi-Fi 客户端隔离未开启；发现不可用时，用 `connectEndpoint` 指定局域网地址、
  端口与受信任指纹。
- **TLS 指纹不匹配或远程连接失败**：Agent 的身份可能已轮换，或者地址、端口不正确。
  请重新发现 Agent，或先通过带外方式确认指纹后再重试。
- **打开远程文件时返回 `outside_workspace`**：请求解析到了所选 `workspaceRoot` 之外。
  请直接把目标项目目录作为工作区根目录，而不是从父目录逐级进入。
- **package 更新没有被采用**：在 Xcode 中选择
  **File > Packages > Reset Package Caches**，或删除构建目录后重新解析。
