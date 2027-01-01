# Go Mobile 客户端 SDK

[English](client.md) | **简体中文** | [项目 README](../README.zh-CN.md)

仓库在 `github.com/foxterm/foxeditor-agent/agent` 提供一个 Go 客户端 SDK。该包面向 [Go Mobile](https://pkg.go.dev/golang.org/x/mobile) 编写，通过 `gomobile bind` 绑定为单个 XCFramework，支持 iOS、iOS 模拟器与 macOS。

SDK 负责以下协议细节，应用无需重复实现：

- 回环 QUIC/TLS 1.3 连接与 Token 双向挑战应答；
- 每条连接一条 QUIC 会话，按会话流/RPC 流分发请求与事件；
- 请求/响应关联与可配置的请求超时；
- 在独立后台分发 goroutine 上按顺序投递服务端事件；
- 自动重连与会话重放，以及有界事件队列；
- 为 `system`、`lsp`（包括语言服务器安装）与 `terminal` 提供类型化方法。

Agent 是仅本机的伴随进程。文件系统、搜索与 Git 功能由 FoxEditor 自身实现。本 SDK 不提供发现、LAN 连接、隧道、task 通道或独立 installer 通道。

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
- 环境体检方法为 `try session.doctor()`，返回类型化 `FoxEditorAgentDoctorReport`（包含 `generatedAt`、平台字段、Shell 信息，以及 `toolCount()`/`toolAt(_:)`、`lspCount()`/`lspAt(_:)` 集合）。
- 进程负载方法为 `try session.runtime()`，返回类型化 `FoxEditorAgentRuntimeInfo`，包含 Go 运行时堆/系统字节数、峰值 RSS、累计 CPU 秒数、goroutine 数量、活动连接数与子会话数量。
- Go 的 slice 与 map 不会导出。集合结果使用 `count()` 与 `at(_:)`；列表参数用 `FoxEditorAgentStringList` 构造。

## 快速开始

请从后台队列调用客户端与 Session 方法：请求进行期间这些调用会阻塞当前线程。事件回调运行在后台分发线程，因此更新 UI 必须切回主线程。

```swift
import Foundation
import FoxEditorAgent

final class AgentEvents: NSObject, FoxEditorAgentEventHandlerProtocol {
    private let lock = NSLock()
    private var output = Data()
    let terminalFinished = DispatchSemaphore(value: 0)

    func onEvent(_ event: FoxEditorAgentEvent?) {
        guard let event = event else { return }
        guard event.channel == "terminal", event.sessionID == "term-1" else { return }

        if event.action == "output", let chunk = event.data {
            lock.lock()
            output.append(chunk)
            lock.unlock()
        } else if event.action == "exit" {
            terminalFinished.signal()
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

func runTerminal(token: String, workspace: String) throws {
    guard let client = FoxEditorAgentNewClient(token) else { return }
    let events = AgentEvents()
    let session = try client.connectLocal(58920, handler: events)
    defer { try? session.close() }

    print("agent \(session.host()?.agentVersion ?? "unknown")")

    let args = FoxEditorAgentStringList()
    args.add("-c")
    args.add("printf 'hello from the agent'; exit 7")

    let options = FoxEditorAgentTerminalOptions()
    options.workspaceRoot = workspace
    options.sessionID = "term-1"
    options.shell = "/bin/sh"
    options.args = args

    _ = try session.createTerminal(options)
    if events.terminalFinished.wait(timeout: .now() + 30) == .timedOut {
        throw NSError(
            domain: "FoxEditorAgentExample",
            code: 1,
            userInfo: [NSLocalizedDescriptionKey: "The terminal did not finish in time."]
        )
    }
    print(events.text())
}
```

初始的 `system/ready` 事件由 `connectLocal` 消费，主机信息通过 `session.host()` 获取。连接就绪后，事件处理器才开始接收后续事件。

## 回环连接与 TLS

Agent 默认只监听 `127.0.0.1:58920`。监听始终使用 QUIC/TLS 1.3 与 Token 双向握手，没有明文例外：

```swift
let session = try client.connectLocal(58920, handler: events)
```

`ConnectLocal` 是唯一的连接方法。不存在发现 API、远程端点 API 或证书指纹参数；Token 证明就是信任锚。Agent 的本机 TLS 身份位于 `~/.foxeditor/tls/`，升级后会保留。轮换该身份不需要通过发现重新连接，因为客户端从不获取远程端点。

## Session API

下面所有网络方法在 Swift 中都导入为 `throws` 方法。这里的签名使用经过生成框架验证的 Swift 参数标签。Go 字符串、对象指针与 `Data` 在 Swift 中都是可选的。

### 生命周期与主机信息

```swift
session.isClosed()                  // Bool
try session.close()                 // Also callable from an event callback.
session.setRequestTimeoutMilliseconds(0)
session.host()                      // FoxEditorAgentHostInfo? (cached from ready/info)
let info = try session.info()       // FoxEditorAgentHostInfo
let features = try session.features()
let ping = try session.ping()
let report = try session.doctor()   // typed DoctorReport
let runtime = try session.runtime() // typed RuntimeInfo: memory, CPU, goroutines and sessions
```

`Host()` 由初始 ready 事件填充，`Info()` 会刷新它。`SetRequestTimeoutMilliseconds(0)` 是默认值，表示单个请求不设超时。该设置作用于该 Session 的所有请求。安装/卸载语言服务器可能需要数分钟，因此安装或卸载时不要设置过短的全局请求超时。

Session 能在短暂的传输中断后恢复。客户端会自动重连、重新接入已知的终端、LSP 与 LSP 安装会话，并按每个会话最后收到的序号重放事件。恢复期间 `isClosed()` 保持 false；此时发起的请求可能返回传输错误，或等待终端输入重试。只有服务端主动关闭（例如 Token 轮换、Agent 停止）、显式 `close()` 或会话无法重新接入时才会调用 `OnClosed`。断开期间会话在 Agent 端保留 `session_resume_seconds`（Agent 配置，默认 300）秒。

### LSP

```swift
let started = try session.startLSP(workspace, language: "go", sessionID: "lsp-1")
try session.sendLSPMessage("lsp-1", messageJSON: "{\"jsonrpc\":\"2.0\",...}")
let lspSessions = try session.listLSP()
try session.stopLSP("lsp-1")
```

`messageJSON` 必须是一条完整的 JSON-RPC 消息，Agent 会负责添加 `Content-Length` 帧。LSP message 事件有意按原始 payload 投递：`event.payloadJSON` 就是 JSON-RPC 消息，而 `ok`、`errorCode`、`data` 等 Agent 事件字段对 `lsp`/`message` 事件没有意义。

#### 语言服务器安装

```swift
let languages = try session.listInstallerLanguages()
let installed = try session.installLanguage("go", sessionID: "install-1")
let removed = try session.uninstallLanguage("go")
```

安装属于 LSP 服务。上面的公开方法名保持不变，但会通过 LSP 通道动作 `install`、`uninstall`、`languages` 路由；原先独立的 installer 通道已不存在。`listLSP()` 仍用于查询正在运行的 LSP 会话。

安装与卸载可能耗时较长。进度通过 `lsp` 通道、`progress` 动作的事件推送；传入非空 `sessionID` 以关联这些事件。`InstallerList` 通过 `count()`/`at(index)` 访问。语言描述字段使用 `InstallerLanguage.summary`，命名为 `summary` 是为了避免与 `NSObject.description` 冲突。`defaultArgs` 与 `requirements` 是可选 `FoxEditorAgentStringList`。`aliases` 同样是可选的 `FoxEditorAgentStringList`，列出 Agent 为该语言接受的其他标识；App 应通过这份目录映射编辑器语言，而不是把语言表编译进 App。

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
| `sessionID` | 关联 LSP、终端与 LSP 安装事件。 |
| `seq` | 每会话事件序号，跨重连递增。 |
| `language`、`workspaceRoot` | Agent 提供的可选上下文。 |
| `payloadJSON` | `lsp`/`message` 事件的原始 JSON-RPC payload；类型化 msgp 事件为空。 |
| `ok`、`errorCode`、`errorMessage` | 已知 Agent 事件的协议状态。 |
| `data` | 终端输出解码后的 `Data?`。 |
| `text` | 例如 `lsp/stderr` 等事件的解码文本。 |
| `exitCode`、`signal` | 进程事件的退出信息。 |
| `percent`、`status`、`done` | LSP 安装进度字段。 |
| `droppedEvents`、`droppedBytes` | SDK 本地缺口元数据：当前事件之前，同一会话/通道被丢弃的事件数量与近似 payload 字节数；没有丢失时为 0。 |

重要细节：

- 回调在独立后台分发 goroutine 上按顺序调用。不要直接更新 UI，应切回主线程。
- 回调中可以调用 Session 方法，包括 `close()`。慢速或阻塞的回调会推迟后续事件投递，但请求仍会处理，因为事件队列与响应读取是分开的。
- 事件队列有序且有界（默认 4,096 条 / 16 MiB）。终端输出与 `lsp/stderr` 属于高吞吐事件：它们会先于控制事件被丢弃，控制事件也可能驱逐已排队的高吞吐事件以腾出空间。丢弃数量/字节数会附加到同一会话/通道的下一条事件上。极端情况下若控制事件也占满队列，会驱逐最旧事件以保持内存有界；关闭通知会绕过限制并保持在已排队事件之后。请保持回调短小，避免输出丢失。
- 短暂断连会触发自动重连和事件重放，不会调用 `OnClosed`；已经投递过的事件会按 `seq` 去重。
- 服务端主动关闭（Token 轮换、服务停止）、不可恢复的连接失败或显式 `close()` 时，先投递已排队的事件，再调用 `OnClosed`；显式 `close()` 会丢弃尚未投递的事件。
- `OnClosed` 最多调用一次；之后 Session 释放事件处理器引用。
- 原始 LSP message 事件（`channel == "lsp"`、`action == "message"`）只暴露信封与 `payloadJSON`，类型化字段不会填充。

Swift 事件处理器在后台线程被调用时，应像快速开始示例那样使用锁或其他同步方式保护共享状态。

## 选项与辅助类型

- `FoxEditorAgentStringList`：`add(_:)`、`count()`、`at(_:)`（越界返回空字符串）、`clear()`。使用默认构造器 `FoxEditorAgentStringList()` 创建。
- `FoxEditorAgentEnvironment`：`set(_:value:)`、`remove(_:)`、`count()`、`clear()`。使用 `FoxEditorAgentEnvironment()` 创建。
- `FoxEditorAgentHostInfo`：主机与 Agent 元数据，包括 `agentVersion`、`protocolVersion`、`hostname`、`os`、`arch`、`pid`、`startedAt`、`uptimeSeconds` 与 `features`。
- `FoxEditorAgentDoctorReport`：`generatedAt`、`protocolVersion`、`agentVersion`、`os`、`arch`、`hostname`、Shell 字段（`shell`、`shellName`、`loginPath`、`shellError`）、`toolCount()`/`toolAt(_:)` 与 `lspCount()`/`lspAt(_:)`；`FoxEditorAgentDoctorToolInfo` 包含 `name`、`available`、`path`、`version`、`error`。
- `FoxEditorAgentFeatureSet`：`system`、`lsp`、`terminal` 布尔开关。
- `FoxEditorAgentInstallerList`、`FoxEditorAgentLSPListResult`、`FoxEditorAgentTerminalList`：`count()`、`at(_:)`。

发现（`FoxEditorAgentServer`、`FoxEditorAgentServerList`）、FS、task 与 forward 结果类型不再导出。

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

- iOS 在后台挂起应用时可能关闭连接。应用仍在运行时 SDK 会自动重连并重放缓冲事件；若挂起时间超过 Agent 的 `session_resume_seconds`，断开期间会话已过期，恢复后调用 `OnClosed`，需要重新创建会话级资源。
- XCFramework 为静态库，无需嵌入。
- App Transport Security 作用于 URL Loading System。SDK 使用 Go 网络栈，因此不需要 ATS 例外。

### macOS

- 如果应用启用 App Sandbox，需要开启 `com.apple.security.network.client` 以支持回环 QUIC 连接。
- 回环 `127.0.0.1` 连接使用 QUIC/TLS 和 Token 认证；它不需要 macOS 的本地网络隐私权限。

访问 Token 可以通过 `terminal` 执行命令。请使用 Keychain（或应用对应的安全存储）保存它，并像凭据一样对待。SDK 不在网络上明文发送 Token；它只发送由 Token 派生的挑战应答证明。

## 测试与验证

Go 客户端包包含集成测试，覆盖回环 QUIC 连接、主机信息、类型化 system/LSP/terminal 方法、终端事件流、LSP 转发、LSP 安装/列表动作、请求超时、回调重入、事件顺序与意外断连。运行方式：

```bash
go test ./agent -count=1
go test -race ./agent -count=1
```

XCFramework 构建已通过三方面验证：针对生成框架做 Swift 类型检查；让一个 macOS Swift 客户端连接临时 Agent 实际运行；以及分别通过本地路径与 Git 分支构建依赖本包的 SwiftPM 使用方。本文档中的 Swift 名称与方法标签均为默认 `FoxEditor` 前缀下的生成名称。修改前缀或升级 Go Mobile 后，请对照生成的头文件确认。
