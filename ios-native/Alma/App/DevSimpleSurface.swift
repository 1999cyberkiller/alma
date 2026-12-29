#if DEBUG
import SwiftUI
import UIKit

/// The computer behind the simple interface in a run with no pairing
/// (ALMA_DEV_SCREEN=threads ALMA_DEV_SIMPLE=1): DevThreadsSurface's chats
/// under Chinese titles, projects, the stand-in agents, models and
/// settings. ALMA_DEV_SIMPLE_AT=projects|code|artifacts|pictures|drawer|more
/// opens there.
enum DevSimpleFixture {
    private static let env = ProcessInfo.processInfo.environment
    static let enabled = env["ALMA_DEV_SIMPLE"] == "1" && env["ALMA_DEV_SCREEN"] == "threads"

    private static let titles = [
        "c1": "重做底部导航栏", "c2": "周末去哪里徒步", "c3": "首页文案", "c4": "早餐搭配建议", "c5": "图标线宽检查",
        "c6": "新年卡片文案", "c7": "数据表格整理", "c8": "朗读声音对比", "c9": "一周菜谱",
    ]

    static func retitled(_ threads: [JSONValue]) -> [JSONValue] {
        var result = threads.map { row in
            guard case .object(var o) = row, let id = o["id"]?.string, let title = titles[id] else { return row }
            o["title"] = .string(title)
            return .object(o)
        }
        let extra = [
            "移动端渐变虚化调试", "设置页面分组与图标整理", "阅读清单整理与摘要", "深色模式卡片对比度核查",
            "底栏滑动动效参数微调", "本周工作复盘草稿", "旅行行李清单核对", "字体粗细与字距检查",
            "咖啡冲煮水温记录", "英文论文摘要润色", "接口返回结构梳理", "家庭晚餐菜单规划",
        ]
        for (i, title) in extra.enumerated() {
            let date = ISO8601DateFormatter().string(from: Date().addingTimeInterval(Double(-86_400 * (i + 3))))
            result.append([
                "id": .string("extra-\(i)"),
                "title": .string(title),
                "createdAt": .string(date),
                "updatedAt": .string(date),
            ])
        }
        // The glass test needs rows above and below the viewport. Use only
        // the simulated computer's workspace links; never seed a user's cache.
        if env["ALMA_DEV_SIMPLE_AT"] == "creations-scroll" {
            return result.map { row in
                guard case .object(var o) = row else { return row }
                o["artifactWorkspaceId"] = .string("w1")
                return .object(o)
            }
        }
        return result
    }

    static let workspaces: [JSONValue] = [
        ["id": "w1", "name": "Astra", "path": "/Users/me/code/astra", "threadCount": 5],
        ["id": "w2", "name": "Astra-site", "path": "/Users/me/code/astra-site", "threadCount": 2],
        ["id": "w3", "name": "读书笔记", "path": "/Users/me/notes", "threadCount": 0],
        ["id": "w4", "name": "旅行计划", "path": "/Users/me/travel", "threadCount": 0],
        ["id": "w5", "name": "数据分析", "path": "/Users/me/data", "threadCount": 0],
    ]

    @MainActor
    static func seed(_ app: AppModel, chats: FakeFarBackend) {
        let link = PairingLink(target: URL(string: "https://here.local")!, e2e: false, code: "")
        app.devSeedPairings(Pairing(id: "dev-here", link: link, pairedAt: .now, name: "MacBook Pro"))
        UserDefaults.standard.set(["w1", "w2"], forKey: MacScope.key(SimplePins.key, "dev-here"))
        // Each run starts with nothing typed.
        ComposerDrafts.save(SimpleUI.newChatDraft, "", mac: "dev-here")
        app.useBackendForTesting(FakeSimpleBackend(chats: chats))
        app.devSeedSettings(FakeSimpleBackend.settings)
        let models: [JSONValue] = [
            ["providerId": "anthropic", "providerName": "Anthropic", "id": "claude-opus-5-6", "name": "Claude Opus 5.6",
             "capabilities": ["reasoning": true, "vision": true, "reasoningLevels": ["low", "medium", "high", "xhigh"]]],
            ["providerId": "openai", "providerName": "OpenAI", "id": "gpt-6.2", "name": "GPT-6.2", "capabilities": ["reasoning": true, "vision": true]],
            ["providerId": "anthropic", "providerName": "Anthropic", "id": "sonnet", "name": "Claude Sonnet 5.6", "capabilities": ["reasoning": true]],
            ["providerId": "anthropic", "providerName": "Anthropic", "id": "haiku", "name": "Claude Haiku 5.5"],
            ["providerId": "local", "providerName": "Local", "id": "local", "name": "Local"],
        ]
        app.devSeedModels(models.compactMap(ModelInfo.init), selected: "anthropic:claude-opus-5-6", effort: "xhigh")
        app.devUseAgents(AgentsModel(backend: FakeHerdrBackend(reachable: true)), snapshot: nil)
    }

    /// Short multilingual replies, with a second turn after a quiet interval.
    /// Only the two screenshot conversations use these rows.
    static func conversation(_ threadId: String) -> [ChatMessage]? {
        if env["ALMA_DEV_SIMPLE_AT"] == "worklog" { return nil }
        guard threadId == "c2" || threadId == "c5" else { return nil }
        let turns: [(String, String)] = threadId == "c2" ? [
            ("周末想去海边散步，你有什么建议？", "可以去东海岸公园。沿着海边慢慢走，累了找一棵大树坐一会儿。\n\n喜欢清静一点，还是想顺路吃点东西？"),
            ("想拍几张照片，傍晚出发，最好一路都能看到海。", "那就把路线留给傍晚的海风吧。\n\n**出发前**\n带一瓶水，手机充好电。想拍剪影的话，可以在天色暗下来以前先找好位置。\n\n**走到海边**\n- 先沿着步道往前走，让树影落在画面一侧。\n- 经过码头的时候，试试把地平线放低，给天空多留一点空间。\n\n**晚霞散去以后**\n天色刚暗下来的几分钟，远处的船灯和海面的倒影会慢慢亮起来。这时候先收起广角镜头，试试把一艘船放在画面边缘。\n\n最后在海边坐十分钟，看看天色从暖橙变成深蓝。")
        ] : [
            ("我在整理一组手机上的线框图标，想让它们看起来像同一套。底部有对话、项目、代码和作品四个入口，选中时的图标应该更醒目，但四个图标的视觉重量又不能差太大。尤其是两张叠起来的卡片，里面的线很容易挤在一起。能不能告诉我应该先检查哪里？请给一个具体的例子，再说说怎么在小屏幕上检查。", "先把四个图标放到同一条基线上，按手机里的实际大小看一遍。\n\n叠放的卡片最容易显得重。把后面一张卡片多露出一点，让两条边之间留出空隙，轮廓就清楚了。"),
            ("选中后需要放大吗？", "保持轮廓大小，换成实心图标就好。底下的浅灰色胶囊已经能标出当前页面了。")
        ]
        var rows: [ChatMessage] = []
        for (i, pair) in turns.enumerated() {
            for (role, words) in [("user", pair.0), ("assistant", pair.1)] {
                let date = Date().addingTimeInterval(i == 0 ? -3600 : -60)
                var parts: [JSONValue] = [["type": "text", "text": .string(words)]]
                if threadId == "c2", i == 1, role == "assistant" {
                    parts.insert(["type": "reasoning", "state": "done", "text": "步行的节奏要留出停下来拍照的时间。"], at: 0)
                } else if threadId == "c5", role == "assistant" {
                    let note = i == 0 ? "检查图标在手机上的实际间距。" : "比较选中前后的视觉重量。"
                    parts.insert(["type": "reasoning", "state": "done", "text": .string(note)], at: 0)
                }
                if env["ALMA_DEV_SIMPLE_AT"] == "commands", i == 0, role == "assistant" {
                    parts = [["type": "text", "text": .string(Array(repeating: pair.1, count: 5).joined(separator: "\n\n"))]]
                }
                if env["ALMA_DEV_SIMPLE_AT"] == "commands", i == 1, role == "assistant" {
                    parts = [
                        ["type": "tool-Bash", "state": "output-available", "toolCallId": "check",
                         "input": ["command": "printf 'ready'", "description": "检查本地构建状态"], "output": ["stdout": "ready", "exitCode": 0]],
                        ["type": "tool-Bash", "state": "output-available", "toolCallId": "list",
                         "input": ["command": "pwd", "description": "查看工作目录"], "output": "/workspace"],
                        ["type": "text", "text": "检查完成。使用 `swift test` 验证了 `LayoutSnapshotTests` 快照，接下来检查小屏幕上很长的一段路径 `Examples/Presentation/Conversation/LongFilename.swift` 的换行。"],
                        ["type": "tool-Read", "state": "output-available", "toolCallId": "a", "input": ["file_path": "/workspace/Guide.md"], "output": "说明文档"],
                        ["type": "tool-Read", "state": "output-available", "toolCallId": "b", "input": ["file_path": "/workspace/Layout.swift"], "output": "import SwiftUI"],
                        ["type": "text", "text": "已检查两个文件，布局正常。"]
                    ]
                }
                let json: JSONValue = [
                    "id": .string("\(threadId)-\(i)-\(role)"), "threadId": .string(threadId),
                    "createdAt": .string(ISO8601DateFormatter().string(from: date)),
                    "message": ["role": .string(role), "parts": .array(parts)],
                ]
                if let row = ChatMessage(json) { rows.append(row) }
            }
        }
        return rows
    }

    /// Deterministic examples for the sheet test. No command is run.
    static func workLog(_ threadId: String, at: JSONValue) -> [JSONValue] {
        guard enabled, env["ALMA_DEV_SIMPLE_AT"] == "worklog", threadId == "c5" else { return [] }
        let parts: [JSONValue] = [
            ["type": "tool-Bash", "toolCallId": "build", "state": "output-available",
             "input": ["command": "swift build", "description": "编译项目"], "output": ["stdout": "Build complete."]],
            ["type": "tool-Grep", "toolCallId": "search", "state": "output-available",
             "input": ["pattern": "test", "description": "搜索测试用例"], "output": "Tests.swift"],
            ["type": "text", "text": "编译和测试都通过了。"]
        ]
        return [
            ["id": "work-question", "threadId": .string(threadId), "createdAt": at,
             "message": ["role": "user", "parts": [["type": "text", "text": "检查刚才的修改。"]]]],
            ["id": "work-answer", "threadId": .string(threadId), "createdAt": at,
             "message": ["role": "assistant", "parts": .array(parts)]]
        ]
    }

    @MainActor
    static func open(_ nav: SimpleNav, _ app: AppModel) {
        switch env["ALMA_DEV_SIMPLE_AT"] {
        case "stream": nav.model(nav.home, app).devTurn = true
        case "chat", "commands": nav.open("c2")
        case "projects": nav.tab = .projects
        case "code": nav.tab = .code
        case "artifacts", "creations-scroll", "picture-link": nav.tab = .artifacts
        case "pictures": nav.show(SimpleRoute.pictures, in: .artifacts)
        case "drawer": nav.openList()
        case "more": nav.ask = .more
        case "settings": app.settingsOpen = true
        case "scrub:code": nav.devScrub = .code
        case "scrub:chat": nav.devScrub = .chat
        case "scrub:projects": nav.devScrub = .projects
        case "scrub:artifacts": nav.devScrub = .artifacts
        case "worklog": nav.open("c5")
        default: break
        }
    }
}

/// The chats' pages, the gallery, and the settings, which keep a change.
private final class FakeSimpleBackend: Backend, @unchecked Sendable {
    static let settings: JSONValue = ["memory": ["enabled": true], "security": ["autoApproveToolRequests": false]]

    private let chats: FakeFarBackend
    private let lock = NSLock()
    private var settings = FakeSimpleBackend.settings
    private var projects = DevSimpleFixture.workspaces

    var displayName: String { chats.displayName }
    var isEncrypted: Bool { true }

    init(chats: FakeFarBackend) { self.chats = chats }

    func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
        let route = String(path.split(separator: "?")[0])
        if route == "/api/fs/browse" {
            return Self.ok(["path": "/Users/me/Sketchbook", "home": "/Users/me", "entries": []])
        }
        if route == "/api/workspaces" {
            if method == "POST", let payload = body.flatMap({ JSONValue.parse($0) }),
               let name = payload["name"], let path = payload["path"] {
                let project: JSONValue = ["id": "w6", "name": name, "path": path, "threadCount": 0]
                lock.withLock { projects.append(project) }
                return Self.ok(project)
            }
            return Self.ok(.array(lock.withLock { projects }))
        }
        if route == "/api/settings" {
            if method == "PUT", let change = body.flatMap({ JSONValue.parse($0) }) {
                lock.withLock { settings = Self.merge(settings, change) }
            }
            return Self.ok(lock.withLock { settings })
        }
        if route == "/api/gallery/images" {
            let link = ProcessInfo.processInfo.environment["ALMA_DEV_SIMPLE_AT"] == "picture-link"
            let entry: JSONValue = ["id": "test-image", "threadId": "c6", "threadTitle": "新年卡片文案", "url": "/api/gallery/cache/test.png"]
            return Self.ok(["images": .array(link ? [entry] : []), "hasMore": false])
        }
        if route == "/api/gallery/cache/test.png" {
            return HTTPResponse(status: 200, headers: ["content-type": "image/png"], body: Data(base64Encoded: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")!)
        }
        return try await chats.request(method, path, headers: headers, body: body)
    }

    func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
        throw URLError(.unsupportedURL)
    }

    func socket(path: String) async throws -> any BackendSocket { throw URLError(.unsupportedURL) }

    func shutdown() async {}

    private static func ok(_ json: JSONValue) -> HTTPResponse {
        HTTPResponse(status: 200, headers: ["content-type": "application/json"], body: json.encoded())
    }

    private static func merge(_ a: JSONValue, _ b: JSONValue) -> JSONValue {
        guard case .object(let x) = a, case .object(let y) = b else { return b }
        return .object(x.merging(y) { merge($0, $1) })
    }

}
#endif
