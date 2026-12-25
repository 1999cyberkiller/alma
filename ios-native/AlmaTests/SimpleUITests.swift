import XCTest
@testable import Alma

/// The simple interface's own state (Alma/Simple): the switch, and where a
/// phone is in it.
@MainActor
final class SimpleUITests: XCTestCase {
    private func suite() throws -> UserDefaults {
        let name = "simple-ui-\(UUID().uuidString)"
        addTeardownBlock { UserDefaults.standard.removePersistentDomain(forName: name) }
        return try XCTUnwrap(UserDefaults(suiteName: name))
    }

    func testOnUntilTurnedOff() throws {
        let d = try suite()
        let prefs = SimplePrefs(defaults: d, environment: [:])
        XCTAssertTrue(prefs.on)
        prefs.on = false
        XCTAssertFalse(SimplePrefs(defaults: d, environment: [:]).on)
    }

    /// Runs written for the full interface keep it unless they ask.
    func testTestRunsGetTheFullInterface() throws {
        let d = try suite()
        XCTAssertFalse(SimplePrefs(defaults: d, environment: ["ALMA_DEV_SCREEN": "threads"]).on)
        XCTAssertTrue(SimplePrefs(defaults: d, environment: ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_SIMPLE": "1"]).on)
    }

    func testPickingAChatMakesItHomeAndClosesTheList() {
        let nav = SimpleNav()
        nav.openList()
        XCTAssertTrue(nav.listOpen)
        nav.open("c1")
        XCTAssertEqual(nav.home, "c1")
        XCTAssertEqual(nav.path, [])
    }

    /// Tapped again with nothing written yet, New Chat stays on the same
    /// page: its composer keeps the words being typed.
    func testNewChatKeepsABlankOne() {
        let app = AppModel()
        let nav = SimpleNav()
        let blank = nav.home
        _ = nav.model(blank, app)
        nav.openList()
        nav.newChat(app)
        XCTAssertEqual(nav.home, blank)
        XCTAssertFalse(nav.listOpen)
        nav.open("c1")
        nav.newChat(app)
        XCTAssertTrue(nav.home.hasPrefix("draft-"))
        XCTAssertNotEqual(nav.home, blank)
    }

    /// A new chat's row on the computer is made by its first message.
    func testANewChatMakesNoRowByItself() {
        let app = AppModel()
        let nav = SimpleNav()
        let m = nav.model(nav.home, app)
        XCTAssertNil(m.thread)
        XCTAssertEqual(m.draftId, nav.home)
        XCTAssertTrue(nav.model(nav.home, app) === m)
    }

    func testADeletedHomeChatGivesWayToANewOne() {
        let nav = SimpleNav()
        nav.open("c1")
        nav.left("c2")
        XCTAssertEqual(nav.home, "c1")
        nav.left("c1")
        XCTAssertTrue(nav.home.hasPrefix("draft-"))
    }

    func testListLeavesOutArchivedAndBackgroundChatsUntilSearched() throws {
        let app = AppModel()
        func chat(_ id: String, _ extra: [String: JSONValue] = [:]) throws -> ChatThread {
            var fields: [String: JSONValue] = ["id": .string(id), "title": .string("Chat \(id)"),
                                               "createdAt": "2026-12-01T00:00:00Z", "updatedAt": "2026-12-01T00:00:00Z"]
            fields.merge(extra) { $1 }
            return try XCTUnwrap(ChatThread(.object(fields)))
        }
        app.seedThreadsForTesting([
            try chat("plain"),
            try chat("kept", ["isFavorited": true]),
            try chat("old", ["metadata": ["gtdStatus": "archived"]]),
        ])
        let all = SimpleListView.sections(app, search: "")
        XCTAssertEqual(all.kept.map(\.id), ["kept"])
        XCTAssertEqual(all.recent.map(\.id), ["plain"])
        XCTAssertEqual(all.archived, 1)
        XCTAssertEqual(SimpleListView.sections(app, search: "chat old").recent.map(\.id), ["old"])
    }
}
