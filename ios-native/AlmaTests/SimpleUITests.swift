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
        XCTAssertTrue(nav.drawer)
        nav.open("c1")
        XCTAssertEqual(nav.home, "c1")
        XCTAssertEqual(nav.path, [])
        XCTAssertFalse(nav.drawer)
    }

    /// A held tab's menu: a finger still down picks the row it lifts on, and
    /// leaves the menu open where there is none.
    func testAHeldTabsMenu() {
        let nav = SimpleNav()
        var picked: [String] = []
        let rows = [
            SimplePlusRow(title: "a", icon: .message) { picked.append("a") },
            SimplePlusRow(title: "b", icon: .message, disabled: true) { picked.append("b") },
            SimplePlusRow(title: "c", icon: .plus, startsGroup: true) { picked.append("c") },
        ]
        let menu = SimplePlusMenu(rows: rows, tab: .chat)
        XCTAssertEqual([4, 30, 62, 80, 140, 180].map { menu.row(at: $0)?.id }, [nil, rows[2].id, nil, nil, rows[0].id, nil])
        nav.plus = menu
        nav.point(at: 4)
        nav.pickPointed()
        XCTAssertNotNil(nav.plus)
        nav.point(at: 30)
        XCTAssertEqual(nav.pointed, rows[2].id)
        nav.pickPointed()
        XCTAssertNil(nav.plus)
        XCTAssertNil(nav.pointed)
        XCTAssertEqual(picked, ["c"])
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
        XCTAssertFalse(nav.drawer)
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

    /// Each tab is found again as it was left; tapped on itself, it goes back
    /// to its own page.
    func testTabsKeepTheirPages() {
        let nav = SimpleNav()
        nav.show(SimpleRoute.project("w1"), in: .projects)
        XCTAssertEqual(nav.tab, .projects)
        nav.pick(.code)
        XCTAssertEqual(nav.path, [])
        nav.pick(.projects)
        XCTAssertEqual(nav.path, [SimpleRoute.project("w1")])
        nav.pick(.projects)
        XCTAssertEqual(nav.path, [])
    }

    /// A button on another page that stands for the composer's: a new chat
    /// in that project, with the ask waiting for its composer.
    func testANewChatInAProject() {
        let app = AppModel()
        let nav = SimpleNav()
        nav.pick(.projects)
        nav.newChat(app, in: "w1", ask: .write)
        XCTAssertEqual(nav.tab, .chat)
        XCTAssertEqual(nav.ask, .write)
        XCTAssertEqual(nav.model(nav.home, app).workspaceId, "w1")
        // Still blank, asked for again from the bar: in no project.
        let blank = nav.home
        nav.newChat(app)
        XCTAssertEqual(nav.home, blank)
        XCTAssertNil(nav.model(nav.home, app).workspaceId)
        XCTAssertNil(nav.ask)
    }

    func testProjectDraftDoesNotFollowANewProject() {
        let app = AppModel()
        let nav = SimpleNav()
        let first = UUID().uuidString, next = UUID().uuidString
        nav.newChat(app, in: first)
        let before = nav.home
        let model = nav.model(before, app)
        let key = SimpleUI.draftKey(in: first)
        ComposerDrafts.save(key, "keep these words here", mac: model.mac)
        defer { ComposerDrafts.save(key, "", mac: model.mac) }
        nav.newChat(app, in: next)
        XCTAssertNotEqual(nav.home, before)
        XCTAssertEqual(nav.model(nav.home, app).workspaceId, next)
        XCTAssertEqual(ComposerDrafts.load(key, mac: model.mac), "keep these words here")
        XCTAssertNil(ComposerDrafts.load(SimpleUI.draftKey(in: next), mac: model.mac))
    }

    func testProjectOpensOrdinaryChatAcrossWorktreesWithoutRevealingPrivateChats() throws {
        let app = AppModel()
        let nav = SimpleNav()
        let root = try XCTUnwrap(Workspace(["id": "root", "name": "Project"]))
        let child = try XCTUnwrap(Workspace(["id": "child", "parentWorkspaceId": "root", "isWorktree": true]))
        let hidden = try XCTUnwrap(ChatThread(["id": "private", "workspaceId": "root", "isIncognito": true]))
        let archived = try XCTUnwrap(ChatThread(["id": "old", "workspaceId": "root", "metadata": ["gtdStatus": "archived"]]))
        let recent = try XCTUnwrap(ChatThread(["id": "recent", "workspaceId": "child"]))
        app.devSeedThreads([hidden, archived, recent], workspaces: [root, child])
        nav.openProject(root.id, app)
        XCTAssertEqual(nav.tab, .projects)
        XCTAssertEqual(nav.path, [recent.id])
        app.devSeedThreads([hidden, archived], workspaces: [root, child])
        nav.openProject(root.id, app)
        XCTAssertEqual(nav.path, [SimpleRoute.project(root.id)])
    }

    func testSessionFiltersFollowLiveMarks() {
        typealias Filter = SimpleCodeView.Filter
        XCTAssertTrue(Filter.all.includes(.none))
        XCTAssertTrue(Filter.waiting.includes(.waiting))
        XCTAssertTrue(Filter.merged.includes(.merged))
        XCTAssertFalse(Filter.merged.includes(.working))
        XCTAssertTrue(Filter.working.includes(.working))
        XCTAssertFalse(Filter.working.includes(.waiting))
    }

    func testPinsAreEachComputersOwn() throws {
        let d = try suite()
        let pins = SimplePins(defaults: d)
        pins.toggle("w1", "mac-a")
        pins.toggle("w2", "mac-a")
        XCTAssertEqual(pins.ids("mac-a"), ["w1", "w2"])
        XCTAssertEqual(pins.ids("mac-b"), [])
        pins.toggle("w1", "mac-a")
        XCTAssertEqual(SimplePins(defaults: d).ids("mac-a"), ["w2"])
    }

    /// A project keeps its icon and colour from one launch to the next.
    func testAProjectsMarkComesFromItsId() throws {
        XCTAssertEqual(SimpleProjectMark.hash("w1"), 0x1047_3805 >> 1)
        let d = try suite()
        let icons = SimpleProjectIcons(defaults: d)
        let ids = SimpleProjectMark.icons.indices.map { "project-\($0)" }
        let first = ids.map { icons.icon($0) }
        // No two alike while there are icons left, then still one for each.
        XCTAssertEqual(Set(first).count, ids.count)
        XCTAssertTrue(SimpleProjectMark.icons.contains(icons.icon("one more")))
        XCTAssertEqual(ids.map { SimpleProjectIcons(defaults: d).icon($0) }, first)
    }

    /// The gallery's addresses name the host the request went through.
    func testAPicturesAddressIsItsPath() throws {
        let row: JSONValue = ["id": "g1", "threadId": "t1", "threadTitle": "A", "url": "http://127.0.0.1:23001/api/gallery/cache/ab.png"]
        XCTAssertEqual(try XCTUnwrap(GalleryImage(row)).url, "/api/gallery/cache/ab.png")
        XCTAssertNil(GalleryImage(["id": "g2"]))
    }

    func testGreetingTakesTheNameOnlyWhenThereIsOne() {
        let plain = SimpleGreeting.words(hour: 9, name: "  ")
        XCTAssertFalse(plain.contains(","))
        XCTAssertTrue(SimpleGreeting.words(hour: 9, name: "Ada").contains("Ada"))
        XCTAssertNotEqual(plain, SimpleGreeting.words(hour: 20, name: ""))
    }

    func testTimeGetsCoarserWithAge() {
        let now = Date(timeIntervalSince1970: 1_798_000_000)
        let words = [30.0, 60 * 5, 3600 * 30, 3600 * 24 * 40].map { SimpleTime.words(now.addingTimeInterval(-$0), now: now) }
        XCTAssertEqual(Set(words).count, 4)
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
        let all = SimpleChats.sections(app, search: "")
        XCTAssertEqual(all.kept.map(\.id), ["kept"])
        XCTAssertEqual(all.recent.map(\.id), ["plain"])
        XCTAssertEqual(all.archived, 1)
        XCTAssertEqual(SimpleChats.sections(app, search: "chat old").recent.map(\.id), ["old"])
    }
}
