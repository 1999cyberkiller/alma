#if DEBUG
import SwiftUI
import UIKit

/// The computer behind the simple interface in a run with no pairing
/// (ALMA_DEV_SCREEN=threads ALMA_DEV_SIMPLE=1): DevThreadsSurface's chats
/// under Chinese titles, projects, the stand-in agents, pictures, models and
/// settings. ALMA_DEV_SIMPLE_AT=projects|code|artifacts|pictures|drawer|more|worklog
/// opens there.
enum DevSimpleFixture {
    private static let env = ProcessInfo.processInfo.environment
    static let enabled = env["ALMA_DEV_SIMPLE"] == "1" && env["ALMA_DEV_SCREEN"] == "threads"

    private static let titles = [
        "c1": "重做底部导航栏", "c2": "周末去哪里徒步", "c3": "首页文案", "c4": "早餐搭配建议", "c5": "图标线宽检查",
        "c6": "新年卡片文案", "c7": "数据表格整理", "c8": "朗读声音对比", "c9": "一周菜谱",
    ]

    static func retitled(_ threads: [JSONValue]) -> [JSONValue] {
        threads.map { row in
            guard case .object(var o) = row, let id = o["id"]?.string, let title = titles[id] else { return row }
            o["title"] = .string(title)
            return .object(o)
        }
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
             "capabilities": ["reasoning": true, "vision": true]],
            ["providerId": "openai", "providerName": "OpenAI", "id": "gpt-6.2", "name": "GPT-6.2", "capabilities": ["reasoning": true, "vision": true]],
        ]
        app.devSeedModels(models.compactMap(ModelInfo.init), selected: "anthropic:claude-opus-5-6", effort: "high")
        app.devUseAgents(AgentsModel(backend: FakeHerdrBackend(reachable: true)), snapshot: nil)
    }

    /// Deterministic examples for the sheet test. No command is run.
    static func workLog(_ threadId: String, at: JSONValue) -> [JSONValue] {
        guard enabled, env["ALMA_DEV_SIMPLE_AT"] == "worklog", threadId == "c5" else { return [] }
        let parts: [JSONValue] = [
            ["type": "tool-Bash", "toolCallId": "build", "state": "output-available",
             "input": ["command": "swift build", "description": "编译项目"], "output": ["stdout": "Build complete."]],
            ["type": "tool-Bash", "toolCallId": "test", "state": "output-available",
             "input": ["command": "swift test", "description": "运行测试"], "output": ["stdout": "Tests passed."]],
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
    static func open(_ nav: SimpleNav) {
        switch env["ALMA_DEV_SIMPLE_AT"] {
        case "projects": nav.tab = .projects
        case "code": nav.tab = .code
        case "artifacts": nav.tab = .artifacts
        case "pictures": nav.show(SimpleRoute.pictures, in: .artifacts)
        case "drawer": nav.openList()
        case "more": nav.ask = .more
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

    var displayName: String { chats.displayName }
    var isEncrypted: Bool { true }

    init(chats: FakeFarBackend) { self.chats = chats }

    func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
        let route = String(path.split(separator: "?")[0])
        if route == "/api/settings" {
            if method == "PUT", let change = body.flatMap({ JSONValue.parse($0) }) {
                lock.withLock { settings = Self.merge(settings, change) }
            }
            return Self.ok(lock.withLock { settings })
        }
        if route == "/api/gallery/images" { return Self.ok(Self.pictures) }
        if route.hasPrefix("/api/gallery/cache/"), let i = Int(route.dropFirst("/api/gallery/cache/".count).prefix(1)) {
            return HTTPResponse(status: 200, headers: ["content-type": "image/png"], body: Self.draw(i))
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

    private static var pictures: JSONValue {
        let titles = ["杜若花植物图", "月夜群山壁纸", "海边日落", "新年卡片", "九月封面", "书签图案"]
        let iso = ISO8601DateFormatter()
        let rows: [JSONValue] = titles.enumerated().map { i, title in
            ["id": .string("g\(i)"), "threadId": "c6", "threadTitle": .string(title), "url": .string("http://127.0.0.1:1/api/gallery/cache/\(i).png"),
             "createdAt": .string(iso.string(from: Date().addingTimeInterval(-Double(i * i * 20 + 1) * 2700)))]
        }
        return ["images": .array(rows), "total": .number(Double(rows.count)), "hasMore": false]
    }

    /// A sky, a disc and three hills, in one of six colours.
    private static func draw(_ i: Int) -> Data {
        let size = CGSize(width: 900, height: 620)
        let hue = [0.42, 0.62, 0.05, 0.98, 0.12, 0.75][i % 6]
        return UIGraphicsImageRenderer(size: size).pngData { c in
            UIColor(hue: hue, saturation: 0.16, brightness: 0.97, alpha: 1).setFill()
            c.fill(CGRect(origin: .zero, size: size))
            UIColor(hue: hue, saturation: 0.3, brightness: 1, alpha: 1).setFill()
            c.cgContext.fillEllipse(in: CGRect(x: 560, y: 90, width: 150, height: 150))
            for hill in 0..<3 {
                let y = 330 + CGFloat(hill) * 85
                let path = UIBezierPath()
                path.move(to: CGPoint(x: 0, y: y + 60))
                path.addCurve(to: CGPoint(x: size.width, y: y + 20), controlPoint1: CGPoint(x: 260, y: y - 170 + CGFloat(hill) * 60),
                              controlPoint2: CGPoint(x: 620, y: y + 150 - CGFloat(hill) * 40))
                path.addLine(to: CGPoint(x: size.width, y: size.height))
                path.addLine(to: CGPoint(x: 0, y: size.height))
                path.close()
                UIColor(hue: hue, saturation: 0.35 + 0.15 * CGFloat(hill), brightness: 0.82 - 0.17 * CGFloat(hill), alpha: 1).setFill()
                path.fill()
            }
        }
    }
}
#endif
