# Swift Package

[English](swift-package.md) | **简体中文** | [项目 README](../README.zh-CN.md)

本仓库是一个 Swift Package，以预编译 XCFramework 的形式分发 FoxEditor Agent
Swift SDK。把 `FoxEditorAgent` 库产品加入 iOS 或 macOS target，即可通过
WebSocket 连接 Agent。这个 package 不编译 Go；只有维护者重新构建仓库中提交的
XCFramework 时，才需要 Go、gomobile 和完整 Xcode。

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
事件回调在后台分发线程中按顺序执行，更新 UI 需要切回主线程。连接局域网 Agent 时，
先用 `discoverServers` 发现，再用 `connect` 连接，以便应用 TLS 证书固定；回环连接
使用明文 `ws://`。

发布 App 前还需要：

- App 使用局域网发现或连接非回环 Agent 时，在 `Info.plist` 中添加
  `NSLocalNetworkUsageDescription`。
- 沙盒化的 macOS App 连接 Agent 时，启用 `com.apple.security.network.client` entitlement。
- 把访问 Token 保存在 Keychain 等安全存储中，并把它当作凭据对待：通过 terminal 与
  task 通道可以执行命令。
- SDK 不会自动重连。iOS 挂起 App 或网络断开后，应在 App 回到前台时创建新 Session。

发现、请求/响应 API、事件、回调规则与平台注意事项见
[Go Mobile 客户端 SDK 指南](client.zh-CN.md)。

## API 指南

[Go Mobile 客户端 SDK 指南](client.zh-CN.md)详细说明生成的 API：

- [发现与 TLS](client.zh-CN.md#发现与-tls)
- [Session API](client.zh-CN.md#session-api) — 文件系统、LSP、安装器、终端、
  任务与原始请求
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
- **package 更新没有被采用**：在 Xcode 中选择
  **File > Packages > Reset Package Caches**，或删除构建目录后重新解析。
