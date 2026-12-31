# Go Mobile 客户端 SDK

[English](client.md) | **简体中文** | [项目 README](../README.zh-CN.md)

仓库在 `github.com/foxterm/foxeditor-agent/agent` 提供一个 Go 客户端 SDK。该包面向 [Go Mobile](https://pkg.go.dev/golang.org/x/mobile) 编写，通过 `gomobile bind` 绑定为单个 XCFramework，支持 iOS、iOS 模拟器与 macOS。

SDK 负责以下协议细节，应用无需重复实现：

- mDNS/DNS-SD 局域网发现与 SRV/TXT 解析；
- QUIC/TLS 1.3 连接、Token 双向挑战应答和可选证书指纹固定；
- 每条连接一条 QUIC 会话，按会话流/RPC 流分发请求与事件；
- 请求/响应关联与可配置的请求超时；
- 在独立后台分发 goroutine 上按顺序投递服务端事件；
- 为 `system`、`fs`、`lsp`、`installer`、`terminal`、`task` 提供类型化方法。

Go API 的注释位于 `agent/` 中。本文档说明如何构建框架、生成的 Swift API，以及 macOS 与 iOS 集成时需要注意的细节。

如需把预编译框架加入 Xcode App 或其他 Swift Package，见 [Swift Package 指南](swift-package.zh-CN.md)。

## 环境要求

- macOS 与**完整安装的 Xcode**。需要 iPhoneOS、iPhoneSimulator 与 macOS SDK。当 `xcode-select` 指向 CommandLineTools 时，构建脚本可以自动改用 `/Applications/Xcode.app/Contents/Developer`。
- `mobilebuild/` 和仓库根模块都需要 Go **1.26 或更新版本**。
- `gomobile` 与 `gobind` 必须由 `mobilebuild/go.mod` 中固定的 `golang.org/x/mobile` 版本构建。构建脚本会拒绝版本不匹配的工具。
- 部署目标：默认 **iOS 14.0+** 与 **macOS 14.0+**。构建脚本会应用这些最低版本，`Package.swift` 也声明相同平台。

## 构建 XCFramework

每个 Go 环境只需安装一次匹配的 Go Mobile 工具：

```bash
make client-tools
```

然后构建默认的 macOS + iOS 真机 + iOS 模拟器框架：

```bash
make client
```

输出路径为：

```text
dist/FoxEditorAgent.xcframework
```

生成的框架会提交到 `dist/`，因此 SwiftPM 使用方无需运行这个仅限 macOS 的构建；修改 Go 客户端后请重新构建并提交。

`make` 会把配置的 Go 可执行文件和输出路径传给 `scripts/build-client.sh`。脚本会：

1. 选择 `mobilebuild` 所需的 Go 工具链。
2. 把 `GOBIN`（或 `GOPATH/bin`）加入 `PATH`，确保 `gomobile` 能找到 `gobind`。
3. 校验 `gomobile` 与 `gobind` 确实由固定的 `golang.org/x/mobile` 版本构建。
4. 选择完整 Xcode 的 developer 目录并检查三个 SDK。
5. 先构建到临时目录，成功后才替换输出，因此构建失败不会留下写了一半的框架。
   如果 gobind 报告导出的方法或字段被跳过，脚本也会失败。
6. 应用最低部署目标（默认 iOS 14.0 与 macOS 14.0）。

绑定步骤还会移除符号表和调试信息（`-s -w`）、裁剪构建路径，并移除生成的 cgo 对象中已弃用的嵌入 Bitcode，在不改变导出 API 的前提下把 XCFramework 体积约减半。

框架包含三个切片：

| 切片 | 架构 |
| --- | --- |
| `ios-arm64` | arm64（真机） |
| `ios-arm64_x86_64-simulator` | arm64 与 x86_64（模拟器） |
| `macos-arm64_x86_64` | arm64 与 x86_64（macOS） |

支持的环境变量：

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `GO` | `go` | 用于构建的 Go 可执行文件。 |
| `FOXEDITOR_CLIENT_TARGETS` | `ios,iossimulator,macos` | 传给 `gomobile -target` 的值。 |
| `FOXEDITOR_CLIENT_OUTPUT` | `dist/FoxEditorAgent.xcframework` | 输出路径；必须以 `.xcframework` 结尾。 |
| `FOXEDITOR_CLIENT_PREFIX` | `FoxEditor` | 传给 `gomobile -prefix` 的值；会改变生成的 Swift 名称。 |
| `FOXEDITOR_CLIENT_IOS_VERSION` | `14.0` | 传给 `gomobile -iosversion` 的最低部署目标。 |
| `FOXEDITOR_CLIENT_MACOS_VERSION` | `14.0` | 传给 `gomobile -macosversion` 的最低部署目标。 |
| `FOXEDITOR_CLIENT_VERBOSE` | 未设置 | 设为 `1` 时给 `gomobile bind` 传入 `-v`。 |

如果修改任一最低版本，请同步更新 `Package.swift` 中的平台声明。

示例：

```bash
# 只构建 macOS 切片
FOXEDITOR_CLIENT_TARGETS=macos make client

# 使用默认输出路径，但更换框架前缀
FOXEDITOR_CLIENT_PREFIX=MyEditor make client
```

修改前缀会改变所有生成的类名。本文档中的名称基于默认前缀 `FoxEditor` 与 Go 包名 `agent`。

生成的 XCFramework 是静态库。在 Xcode target 的 **Frameworks, Libraries, and Embedded Content** 中添加它，并选择 **Do Not Embed**。不需要桥接头文件，在 Swift 中这样导入：

```swift
import FoxEditorAgent
```

XCFramework 的构建仅在本地 macOS 上进行，不包含在 Linux CI 工作流中。

### Swift Package Manager

完整的集成指南（Xcode 操作、本地与 Git 依赖、支持的目标、版本固定、更新方式和常见问题）见 [Swift Package 指南](swift-package.zh-CN.md)。

仓库根目录包含 `Package.swift`，把框架暴露为 `FoxEditorAgent` 库产品。它的 binary target 指向已提交的 `dist/FoxEditorAgent.xcframework`，因此新克隆的仓库无需先构建框架即可解析该 package。

在使用方的 `Package.swift` 中加入本地包与产品：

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

请根据使用方仓库位置调整相对路径，也可以把本仓库作为 Git 依赖引用。包标识为 `foxeditor-agent`（仓库目录名），产品名为 `FoxEditorAgent`。之后照常 `import FoxEditorAgent`。

使用方 target 至少需要支持 iOS 14.0 或 macOS 14.0，以匹配 manifest。manifest 要求 Swift 6.0 工具链（Xcode 16 或更新版本）。在 Xcode 中，通过 **File > Add Package Dependencies...** 添加 Git URL，或通过 **Add Local...** 添加本地检出目录，然后链接 `FoxEditorAgent` 产品。预编译框架包含 iOS 真机、iOS 模拟器与 macOS 切片；不包含 Mac Catalyst、tvOS、watchOS 与 visionOS。不要同时手动添加 XCFramework。

XCFramework 已提交在 `dist/FoxEditorAgent.xcframework`。新克隆的仓库可直接解析该 package，不需要 Release asset，也不需要本地构建。修改 Go 客户端后，请运行 `make client` 并提交更新后的框架。

## Swift API 命名与签名

Go Mobile 会在前缀后加入 Go 包名。默认配置下：

| Go 符号 | Swift 符号 |
| --- | --- |
| 包 `agent` + 前缀 `FoxEditor` | 模块与类前缀 `FoxEditorAgent` |
| `Client` | `FoxEditorAgentClient` |
| `NewClient` | 顶层函数 `FoxEditorAgentNewClient` 与 `FoxEditorAgentClient` 构造器 |
| `Session` | `FoxEditorAgentSession` |
| `EventHandler` | 类 `FoxEditorAgentEventHandler` 与协议 `FoxEditorAgentEventHandlerProtocol` |
| `Event` | `FoxEditorAgentEvent` |
| `StringList` | `FoxEditorAgentStringList` |
| `Environment` | `FoxEditorAgentEnvironment` |
| `TaskOptions` | `FoxEditorAgentTaskOptions` |
| `TerminalOptions` | `FoxEditorAgentTerminalOptions` |

Swift 事件处理器类必须继承 `NSObject` 并遵循 `FoxEditorAgentEventHandlerProtocol`：

```swift
final class AgentEvents: NSObject, FoxEditorAgentEventHandlerProtocol {
    func onEvent(_ event: FoxEditorAgentEvent?) {
        // Server-initiated event.
    }

    func onClosed(_ reason: String?) {
        // Unexpected connection loss.
    }
}
```

根据生成接口确认的 Swift 细节：

- `FoxEditorAgentNewClient(token)` 与 `FoxEditorAgentClient(token)` 都是可选的，因为 Go 指针可为 nil。顶层函数与可失败构造器都受支持。
- 字符串、对象指针与 `Data` 参数在 Swift 中都是可选的；传入非可选值可以直接工作。
- 返回可空对象并带 Go error 的方法，会被导入为返回**非可选**结果的 `throws` 方法。例如 `try client.connectLocal(58920, handler: events)` 返回 `FoxEditorAgentSession`。
- `Session.Close` 对应 `try session.close()`；`Session.IsClosed` 在 Swift 中仍然是方法：`session.isClosed()`。
- `Event.ChangeAt` 被导入为 `event.change(at:)`；`Event.ChangeCount` 是 `event.changeCount()`。
- 环境体检方法为 `try session.doctor()`，返回类型化 `FoxEditorAgentDoctorReport`（包含 `generatedAt`、平台字段、Shell 信息，以及 `toolCount()`/`toolAt(_:)`、`lspCount()`/`lspAt(_:)` 集合）。
- Go 的 slice 与 map 不会导出。集合结果使用 `count()` 与 `at(_:)`；列表参数用 `FoxEditorAgentStringList` 构造。

## 快速开始

请从后台队列调用客户端与 Session 方法：请求进行期间这些调用会阻塞当前线程。事件回调运行在后台分发线程，因此更新 UI 必须切回主线程。

```swift
import Foundation
import FoxEditorAgent

final class AgentEvents: NSObject, FoxEditorAgentEventHandlerProtocol {
    private let lock = NSLock()
    private var output = Data()
    let taskFinished = DispatchSemaphore(value: 0)

    func onEvent(_ event: FoxEditorAgentEvent?) {
        guard let event = event else { return }
        guard event.channel == "task", event.sessionID == "build-1" else { return }

        if event.action == "output", let chunk = event.data {
            lock.lock()
            output.append(chunk)
            lock.unlock()
        } else if event.action == "exit" {
            taskFinished.signal()
        }
    }

    func onClosed(_ reason: String?) {
        // Unexpected disconnect; log or display the reason.
    }

    func text() -> String {
        lock.lock()
        defer { lock.unlock() }
        return String(data: output, encoding: .utf8) ?? ""
    }
}

func runBuild(token: String, workspace: String) throws {
    guard let client = FoxEditorAgentNewClient(token) else { return }
    let events = AgentEvents()
    let session = try client.connectLocal(58920, handler: events)
    defer { try? session.close() }

    print("agent \(session.host()?.agentVersion ?? "unknown")")

    let files = try session.listFiles(workspace, path: ".", includeIgnored: false)
    for index in 0..<files.count() {
        guard let entry = files.at(index) else { continue }
        print(entry.isDir ? "dir  \(entry.name)" : "file \(entry.name)")
    }

    // Supplying args selects direct execution. Leave args nil to run through
    // the shell with -lc.
    let args = FoxEditorAgentStringList()
    args.add("build")
    args.add("./...")

    let options = FoxEditorAgentTaskOptions()
    options.workspaceRoot = workspace
    options.sessionID = "build-1" // Correlates task events, including early output.
    options.command = "/usr/local/bin/go"
    options.args = args

    let task = try session.runTask(options)
    print("started pid \(task.pid)")

    if events.taskFinished.wait(timeout: .now() + 120) == .timedOut {
        throw NSError(
            domain: "FoxEditorAgentExample",
            code: 1,
            userInfo: [NSLocalizedDescriptionKey: "The task did not finish in time."]
        )
    }
    print(events.text())
}
```

初始的 `system/ready` 事件由 `connectLocal`/`connect` 消费，主机信息通过 `session.host()` 获取。连接就绪后，事件处理器才开始接收后续事件。

## 发现与 TLS

完整的远程开发流程（包括打开远程目录、读写文件与监听变更）见
[远程开发](swift-package.zh-CN.md#远程开发)。

本机回环监听使用 QUIC/TLS，固定端口 `127.0.0.1:58920`；没有明文 `ws://` 例外：

```swift
let session = try client.connectLocal(58920, handler: events)
```

连接其他机器时，使用 mDNS 发现 Agent，再通过 QUIC 连接：

```swift
let servers = try client.discoverServers(0, timeoutMilliseconds: 3000)
for index in 0..<servers.count() {
    guard let server = servers.at(index) else { continue }
    print("\(server.hostname) \(server.address):\(server.port)")

    // QUIC/TLS + Token 双向握手；有指纹时自动固定证书。
    let session = try client.connect(server, handler: events)
    // ...
}
```

只要 `Server.fingerprint` 非空，`Client.Connect` 就会在 QUIC TLS 握手时固定该 SHA-256 证书指纹；没有指纹时仍由 Token 双向握手完成认证。也可以手动指定端点：

```swift
let session = try client.connectEndpoint(
    "192.168.1.20",
    port: 58921,
    fingerprint: "0123...cdef", // 64 hex characters; colons are accepted.
    handler: events
)
```

`DiscoverServers` 使用 mDNS（默认 UDP 5353），不需要 Token，Token 也不会出现在 mDNS 报文中。连接建立后，客户端在控制流上执行 `AuthHello/AuthChallenge/AuthFinish`，Token 只以派生 HMAC 证明的形式出现。`DiscoverServers` 的端口参数传 0 或负数时使用 5353，超时默认 3 秒。

如果 Agent 的 TLS 身份发生轮换，旧指纹会失效；重新发现后会得到新的 `fp`。如果 mDNS 不可用，请手动调用 `connectEndpoint`。应用如果只使用原生 Bonjour 浏览服务，也可以把解析出的 host/port 传给 `connectEndpoint`。

## Session API

下面所有网络方法在 Swift 中都导入为 `throws` 方法。这里的签名使用经过生成框架验证的 Swift 参数标签。Go 字符串、对象指针与 `Data` 在 Swift 中都是可选的。

### 生命周期与主机信息

```swift
session.isClosed()                  // Bool
try session.close()                 // Also callable from an event callback.
session.setRequestTimeoutMilliseconds(0)
session.host()                      // FoxEditorAgentHostInfo? (cached from ready/info)
session.server()                    // FoxEditorAgentServer? (endpoint copy)
let info = try session.info()       // FoxEditorAgentHostInfo
let features = try session.features()
let ping = try session.ping()
let report = try session.doctor()   // typed DoctorReport
```

`Host()` 由初始 ready 事件填充，`Info()` 会刷新它。`SetRequestTimeoutMilliseconds(0)` 是默认值，表示单个请求不设超时。该设置作用于该 Session 的所有请求。安装/卸载语言服务器可能需要数分钟，因此安装或卸载时不要设置过短的全局请求超时。

Session 能在短暂的传输中断后恢复。客户端会自动重连、重新接入已知的终端、LSP、任务、文件监听和安装会话，并按每个会话最后收到的序号重放事件。恢复期间 `isClosed()` 保持 false；此时发起的请求可能返回传输错误，或等待终端输入重试。只有服务端主动关闭（例如 Token 轮换、Agent 停止）、显式 `close()` 或会话无法重新接入时才会调用 `OnClosed`。断开期间会话在 Agent 端保留 `session_resume_seconds`（Agent 配置，默认 300）秒。传输断开时本机端口转发监听会被关闭，重连后需要重新打开。

### 文件系统

```swift
let listing = try session.listFiles(workspace, path: ".", includeIgnored: false)
let read = try session.readFile(workspace, path: "README.md", encoding: "utf8")
try session.writeTextFile(workspace, path: "notes.txt", content: "hello")
let written = try session.writeFile(workspace, path: "image.bin", content: data)
try session.mkdir(workspace, path: "build/out")
try session.rename(workspace, from: "a.txt", to: "b.txt", overwrite: false)
try session.delete(workspace, path: "build", recursive: true)
let watch = try session.watch(workspace, path: ".", watchID: "files-1")
try session.unwatch("files-1")
```

- 路径被限制在传入的工作区根目录内。
- `readFile(..., encoding: "")` 默认使用 UTF-8。二进制文件使用 `"base64"`；`read.content` 始终是解码后的 `Data?`。
- `writeTextFile` 接受合法 UTF-8 文本；任意字节使用 `writeFile`。
- `listFiles` 只返回直接子项；子目录需要再次调用。
- 监听事件使用通道 `fs`、动作 `changed` 或 `error`。使用 `event.changeCount()` 与 `event.change(at:)`；每个 change 有 `path`、`relativePath` 与 `op`。
- 传入已知的 `watchID` 可用于关联事件与监听器。

### LSP

```swift
let started = try session.startLSP(workspace, language: "go", sessionID: "lsp-1")
try session.sendLSPMessage("lsp-1", messageJSON: "{\"jsonrpc\":\"2.0\",...}")
let lspSessions = try session.listLSP()
try session.stopLSP("lsp-1")
```

`messageJSON` 必须是一条完整的 JSON-RPC 消息，Agent 会负责添加 `Content-Length` 帧。LSP message 事件有意按原始 payload 投递：`event.payloadJSON` 就是 JSON-RPC 消息，而 `ok`、`errorCode`、`data` 等 Agent 事件字段对 `lsp`/`message` 事件没有意义。

### 安装器

```swift
let languages = try session.listInstallerLanguages()
let installed = try session.installLanguage("go", sessionID: "install-1")
let removed = try session.uninstallLanguage("go")
```

安装与卸载可能耗时较长。进度通过 `installer` 通道、`progress` 动作的事件推送；传入非空 `sessionID` 以关联这些事件。`InstallerList` 通过 `count()`/`at(index)` 访问。语言描述字段使用 `InstallerLanguage.summary`，命名为 `summary` 是为了避免与 `NSObject.description` 冲突。`defaultArgs` 与 `requirements` 是可选 `FoxEditorAgentStringList`。

### 终端

```swift
let terminalOptions = FoxEditorAgentTerminalOptions()
terminalOptions.workspaceRoot = workspace
terminalOptions.sessionID = "term-1"
terminalOptions.shell = "/bin/sh"

let terminal = try session.createTerminal(terminalOptions)
try session.sendTerminalText("term-1", text: "pwd\n")
try session.sendTerminalInput("term-1", data: Data("ls\n".utf8))
try session.resizeTerminal("term-1", cols: 120, rows: 40)
let terminals = try session.listTerminals()
try session.closeTerminal("term-1")
```

终端输出以 `terminal`/`output` 事件送达，`event.data` 直接是原始字节；退出码在随后的 `terminal`/`exit` 事件中给出。输出可能早于 `createTerminal` 返回，因此预选 `sessionID` 有利于关联早期事件。

`TerminalOptions.args` 为 nil 时使用 Agent 默认的登录 Shell 参数；非空但为空的列表表示不传参数；在 Swift 中用 `FoxEditorAgentStringList()` 创建空列表。

### 任务

```swift
let taskOptions = FoxEditorAgentTaskOptions()
taskOptions.workspaceRoot = workspace
taskOptions.sessionID = "build-1"
taskOptions.command = "go"
taskOptions.shell = "/bin/zsh" // Used when args is nil.
let task = try session.runTask(taskOptions)
try session.cancelTask(task.sessionID)
let tasks = try session.listTasks()
```

- `args` 为 nil 时，命令通过 Shell 以 `-lc` 执行。
- `args` 非 nil（包括空列表）时，命令直接以这些参数执行。
- `env` 为进程设置环境变量覆盖。
- 输出以 `task`/`output` 事件送达，`event.stream` 为 `"stdout"` 或 `"stderr"`，`event.data` 已解码。最终事件为 `task`/`exit`，带退出码。输出可能早于 `runTask` 返回。
- `cancelTask` 向整个进程组发信号，退出结果通过事件流报告。

### 端口转发

`ForwardTCP` 请求 Agent 打开隧道，并在本机启动 TCP 监听。目标必须通过 Agent 的转发白名单（默认只有回环地址）。

```swift
let forward = try session.forwardTCP(
    "127.0.0.1",
    remotePort: 8080,
    localHost: "127.0.0.1",
    localPort: 0
)
defer { try? forward.close() }
print(forward.localAddress() ?? "")
```

每个本地 TCP 连接都会新开一条到 Agent 的 QUIC 流，并桥接到目标。这些调用会阻塞，请放在后台线程。`Forward` 只在 Session 存活期间有效；关闭 Session 会关闭所有本机转发监听。

## 事件

`EventHandler` 有两个回调：

```swift
func onEvent(_ event: FoxEditorAgentEvent?)
func onClosed(_ reason: String?)
```

`FoxEditorAgentEvent` 暴露信封字段以及解码后的便利字段：

| Swift 属性/方法 | 含义 |
| --- | --- |
| `channel`、`action` | 事件通道与动作。 |
| `sessionID` | 关联 LSP、终端、任务、监听与安装事件。 |
| `seq` | 每会话事件序号，跨重连递增。 |
| `language`、`workspaceRoot` | Agent 提供的可选上下文。 |
| `payloadJSON` | `lsp`/`message` 事件的原始 JSON-RPC payload；类型化 msgp 事件为空。 |
| `ok`、`errorCode`、`errorMessage` | 已知 Agent 事件的协议状态。 |
| `data` | 终端与任务输出解码后的 `Data?`。 |
| `text` | 例如 `lsp/stderr` 等事件的解码文本。 |
| `stream` | 任务输出的 `stdout` 或 `stderr`。 |
| `exitCode`、`signal` | 进程事件的退出信息。 |
| `watchID`、`path`、`time` | 监听与文件系统事件上下文。 |
| `percent`、`status`、`done` | 安装进度字段。 |
| `changeCount()`、`change(at:)` | `fs/changed` 中的文件系统变更。 |

重要细节：

- 回调在独立后台分发 goroutine 上按顺序调用。不要直接更新 UI，应切回主线程。
- 回调中可以调用 Session 方法，包括 `close()`。慢速或阻塞的回调会推迟后续事件投递，但请求仍会处理，因为事件队列与响应读取是分开的。
- 事件队列有序且无界。请保持回调短小，避免快速生产的事件形成无界积压。
- 短暂断连会触发自动重连和事件重放，不会调用 `OnClosed`；已经投递过的事件会按 `seq` 去重。
- 服务端主动关闭（Token 轮换、服务停止）、不可恢复的连接失败或显式 `close()` 时，先投递已排队的事件，再调用 `OnClosed`；显式 `close()` 会丢弃尚未投递的事件。
- `OnClosed` 最多调用一次；之后 Session 释放事件处理器引用。
- 原始 LSP message 事件（`channel == "lsp"`、`action == "message"`）只暴露信封与 `payloadJSON`，类型化字段不会填充。

Swift 事件处理器在后台线程被调用时，应像快速开始示例那样使用锁或其他同步方式保护共享状态。

## 选项与辅助类型

- `FoxEditorAgentStringList`：`add(_:)`、`count()`、`at(_:)`（越界返回空字符串）、`clear()`。使用默认构造器 `FoxEditorAgentStringList()` 创建。
- `FoxEditorAgentEnvironment`：`set(_:value:)`、`remove(_:)`、`count()`、`clear()`。使用 `FoxEditorAgentEnvironment()` 创建。
- `FoxEditorAgentServer`：`address`、`port`、`fingerprint`、`hostname`、`version`。建立连接只需要 `address`、`port`、`fingerprint`。
- `FoxEditorAgentHostInfo`：主机与 Agent 元数据，包括 `agentVersion`、`protocolVersion`、`hostname`、`os`、`arch`、`pid`、`startedAt`、`uptimeSeconds` 与 `features`。
- `FoxEditorAgentDoctorReport`：`generatedAt`、`protocolVersion`、`agentVersion`、`os`、`arch`、`hostname`、Shell 字段（`shell`、`shellName`、`loginPath`、`shellError`）、`toolCount()`/`toolAt(_:)` 与 `lspCount()`/`lspAt(_:)`；`FoxEditorAgentDoctorToolInfo` 包含 `name`、`available`、`path`、`version`、`error`。
- `FoxEditorAgentFeatureSet`：`system`、`fs`、`lsp`、`installer`、`terminal`、`task`、`forward` 布尔开关。
- `FoxEditorAgentFSListResult`：`count()`、`at(_:)`、`workspaceRoot`、`path`。`FSEntry` 包含 `name`、`path`、`relativePath`、`isDir`、`isSymlink`、`size`、`modTime`、`mode`。
- `FoxEditorAgentFSReadResult`：`content`（`Data?`）、`encoding`、`size`、`modTime`、`mode`、`workspaceRoot`、`path`。
- `FoxEditorAgentFSWriteResult`：`workspaceRoot`、`path`、`encoding`、`size`、`modTime`。
- `FoxEditorAgentFSWatchResult`：`watchID`、`workspaceRoot`、`path`。
- `FoxEditorAgentServerList`：`count()`、`at(_:)`。
- `FoxEditorAgentInstallerList`、`FoxEditorAgentLSPListResult`、`FoxEditorAgentTaskList`、`FoxEditorAgentTerminalList`：`count()`、`at(_:)`。

公开 API 中没有 Go slice、map、`uint64` 或非指针嵌套结构体，因为 gobind 无法绑定它们。因此列表结果使用 `count()`/`at(_:)`，嵌套选项使用可选对象属性。

## 错误处理

失败的 Swift 方法抛出 `NSError`。对于协议错误，`localizedDescription` 由 Go 错误格式化为 `"<code>: <message>"`，例如：

```swift
do {
    _ = try session.listFiles(workspace, path: "../outside", includeIgnored: false)
} catch {
    print((error as NSError).localizedDescription)
    // outside_workspace: path is outside the workspace
}
```

传输类失败（连接被拒绝、超时、TLS 指纹不匹配）同样抛出 `NSError`，但其消息不是协议错误码。协议失败时，稳定错误码是 `NSError` 描述中第一个 `": "` 之前的前缀；需要精确错误码时请按此规则解析，不要依赖完整消息文本。

Go 的 `ProtocolError` 类型会被 gobind 导出为 `FoxEditorAgentProtocolError`，但 Go error 在 Swift 中桥接为 `NSError`；不要把捕获到的错误强制转换到该类。

## 平台注意事项

### iOS

- 应用执行局域网发现或连接局域网 Agent 时，在 `Info.plist` 中添加 `NSLocalNetworkUsageDescription`。缺少该字段时 iOS 可能拒绝局域网访问。
- `DiscoverServers` 使用 Go 原始组播 socket；iOS 需要 `com.apple.developer.networking.multicast` entitlement，否则请用原生 Bonjour 浏览，并把得到的 host/port 传给 `connectEndpoint`。
- iOS 在后台挂起应用时可能关闭连接。应用仍在运行时 SDK 会自动重连并重放缓冲事件；若挂起时间超过 Agent 的 `session_resume_seconds`，断开期间会话已过期，恢复后调用 `OnClosed`，需要重新创建会话级资源。
- XCFramework 为静态库，无需嵌入。
- App Transport Security 作用于 URL Loading System。SDK 使用 Go 网络栈并做证书固定，因此不需要 ATS 例外。

### macOS

- 如果应用启用 App Sandbox，需要开启网络权限（`com.apple.security.network.client`，必要时还包括 `com.apple.security.network.server`）以支持 QUIC 与发现流量。
- 较新的 macOS 版本会对局域网流量应用本地网络隐私控制。应用使用局域网发现或非回环连接时，添加 `NSLocalNetworkUsageDescription`。
- 回环 `127.0.0.1` 连接同样使用 QUIC/TLS 和 Token 认证；它通常不需要局域网权限。

访问 Token 可以通过 `terminal` 与 `task` 执行命令。请使用 Keychain（或应用对应的安全存储）保存它，并像凭据一样对待。SDK 从不把 Token 写入 mDNS，也不在网络上明文发送 Token；它只发送由 Token 派生的挑战应答证明。

## 测试与验证

Go 客户端包包含集成测试，覆盖回环 QUIC 连接、主机信息、类型化通道方法、文件监听、终端/任务事件流、LSP 转发、安装器列表、请求超时、回调重入、事件顺序、意外断连、mDNS 发现与 TLS 指纹固定。运行方式：

```bash
go test ./agent -count=1
go test -race ./agent -count=1
```

XCFramework 构建已通过三方面验证：针对生成框架做 Swift 类型检查；让一个 macOS Swift 客户端连接临时 Agent 实际运行；以及分别通过本地路径与 Git 分支构建依赖本包的 SwiftPM 使用方。本文档中的 Swift 名称与方法标签均为默认 `FoxEditor` 前缀下的生成名称。修改前缀或升级 Go Mobile 后，请对照生成的头文件确认。
