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

    func testShortModelListKeepsActiveAndDropsDuplicates() throws {
        let models = try (0..<6).map { i in
            try XCTUnwrap(ModelInfo(["id": .string("m\(i)"), "name": "Same", "providerId": "p"]))
        }
        let first = SimpleModelList.firstPage(models, favorites: ["p:m3", "gone", "p:m3"], selected: "p:m5")
        XCTAssertEqual(first.map(\.id), ["p:m3", "p:m0", "p:m1", "p:m5"])
        XCTAssertTrue(SimpleModelList.firstPage([], favorites: ["gone"], selected: "gone").isEmpty)
        XCTAssertEqual(SimpleModelList.shortName("Claude Opus 5.6"), "Opus 5.6")
        XCTAssertEqual(SimpleModelList.shortName("My Claude model"), "My Claude model")
        XCTAssertEqual(SimpleModelList.level("ultra", for: models[0]), "medium")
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

    func testCompactAttachmentsTrackTheVisibleColumn() {
        let rows = (0..<7).map { i in SimplePlusRow(title: "Item", icon: .file, disabled: i == 2) {} }
        let menu = SimplePlusMenu(rows: rows, foot: 170, across: true)
        XCTAssertLessThan(menu.height, menu.foot)
        XCTAssertLessThan(menu.width, 500)
        for i in rows.indices {
            let x = SimplePlusMenu.inset + (CGFloat(i) + 0.5) * menu.tile
            XCTAssertEqual(menu.row(at: 36, x: x)?.id, i == 2 ? nil : rows[i].id)
        }
        XCTAssertNil(menu.row(at: -1, x: 30))
        XCTAssertNil(menu.row(at: 30, x: menu.width))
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

    func testMidpointHoldsBothIconsAndLabelDriftsWithinACell() {
        let tabs = SimpleTab.allCases
        let step: CGFloat = 84
        for i in 0..<(tabs.count - 1) {
            let a = tabs[i], b = tabs[i + 1]
            let middle = SimpleTabPosition(CGFloat(i) + 0.5)
            XCTAssertEqual(middle.fill(a), 0.5, accuracy: 0.0001)
            XCTAssertEqual(middle.fill(b), 0.5, accuracy: 0.0001)
            XCTAssertEqual(middle.label(keeping: a), a)
            XCTAssertEqual(middle.label(keeping: b), b)
            let origin = SimpleTabPosition(CGFloat(i))
            let rest = origin.labelCenter(step: step)
            let quarter = SimpleTabPosition(CGFloat(i) + 0.25)
            XCTAssertLessThan(quarter.labelCenter(step: step) - rest, step * 0.25)
            XCTAssertEqual(middle.labelCenter(step: step) - rest, step / 2, accuracy: 0.001)
            XCTAssertEqual(middle.phase, CGFloat(i) + 0.5, accuracy: 0.001)
            var previous = rest
            XCTAssertEqual(rest, step * CGFloat(i + 1), accuracy: 0.001)
            var last: CGFloat = 0
            for sample in 0...100 {
                let p = SimpleTabPosition(CGFloat(i) + CGFloat(sample) / 100)
                XCTAssertGreaterThanOrEqual(p.fill(b), last)
                XCTAssertEqual(tabs.reduce(0) { $0 + p.fill($1) }, 1, accuracy: 0.0001)
                XCTAssertLessThanOrEqual(tabs.filter { p.markOpacity($0) > 0 }.count, 1)
                let center = p.labelCenter(step: step)
                XCTAssertGreaterThanOrEqual(center, previous)
                XCTAssertLessThan(center - previous, step * 0.015)
                previous = center
                last = p.fill(b)
            }
        }
        XCTAssertEqual(SimpleTabPosition(-1).nearest, .chat)
        XCTAssertEqual(SimpleTabPosition(8).nearest, .artifacts)
        XCTAssertEqual(SimpleTabPosition(2.9).label(keeping: .chat), .artifacts)
        XCTAssertEqual(SimpleTabPosition(0.1).label(keeping: .artifacts), .chat)
    }

    func testRecentsUseCalendarDaysAcrossDST() throws {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = try XCTUnwrap(TimeZone(identifier: "America/Los_Angeles"))
        let day = try XCTUnwrap(calendar.date(from: DateComponents(year: 2026, month: 3, day: 9, hour: 16)))
        let expected = try XCTUnwrap(calendar.date(from: DateComponents(year: 2026, month: 3, day: 8)))
        XCTAssertEqual(SimpleDrawer.cutoff(at: day, calendar: calendar), expected)
    }

    func testGlassRampHasSoftEndsAndMatchingMidpoint() {
        XCTAssertEqual(ProgressiveBlur.ease(-1), 0)
        XCTAssertEqual(ProgressiveBlur.ease(0.5), 0.5, accuracy: 0.0001)
        XCTAssertEqual(ProgressiveBlur.ease(2), 1)
        for n in 1...100 {
            let t = CGFloat(n) / 100
            XCTAssertGreaterThanOrEqual(ProgressiveBlur.ease(t), ProgressiveBlur.ease(t - 0.01))
            XCTAssertEqual(ProgressiveBlur.ease(t) + ProgressiveBlur.ease(1 - t), 1, accuracy: 0.0001)
        }
    }

    func testRecentSelectionFollowsTheVisibleChatOnly() {
        let nav = SimpleNav()
        nav.open("first")
        nav.openList()
        XCTAssertTrue(nav.isCurrentChat("first"))
        nav.open("next")
        nav.openList()
        XCTAssertFalse(nav.isCurrentChat("first"))
        XCTAssertTrue(nav.isCurrentChat("next"))
        nav.show(PersonalRoute.home, in: .chat)
        nav.openList()
        XCTAssertFalse(nav.isCurrentChat("next"))
        nav.show("session", in: .code)
        nav.openList()
        XCTAssertEqual(nav.drawerPage, "session")
        XCTAssertFalse(nav.isCurrentChat("next"))
    }

    func testAlloFacesAndWordmarkAreAvailable() throws {
        for (face, weight) in zip(Allo.faces, [UIFont.Weight.regular, .medium, .semibold, .bold]) {
            let font = Allo.ui(ofSize: 17, weight: weight)
            XCTAssertEqual(font.fontName, face)
            XCTAssertTrue("Astra 0123456789".unicodeScalars.allSatisfy((CTFontCopyCharacterSet(font) as CharacterSet).contains))
        }
        let mark = try XCTUnwrap(UIFont(name: "TimesNewRomanPSMT", size: 34))
        XCTAssertFalse(mark.fontDescriptor.symbolicTraits.contains(.traitBold))
    }

    func testChineseInterfaceKeepsBackendDetailsIntact() {
        XCTAssertEqual(Bundle.main.developmentLocalization, "zh-Hans")
        XCTAssertEqual(String(localized: "Appearance"), "外观")
        XCTAssertEqual(String(localized: "More models"), "更多模型")
        let missing = APIError(status: 404, message: "Not found")
        XCTAssertEqual(missing.localizedDescription, "未找到请求的内容")
        XCTAssertEqual(missing.message, "Not found")
        let detail = "Invalid option in foo.txt line 23"
        XCTAssertEqual(APIError(status: 400, message: detail).localizedDescription, detail)
    }

    func testTranslatedControlsDoNotChangeTheAnswerSentToTheAgent() {
        let options = PendingPrompt.agyApprovalOptions
        XCTAssertEqual(options.map { PendingPrompt.controlTitle($0.label) }, ["批准", "拒绝"])
        XCTAssertEqual(options.map(\.label), ["Yes, approve", "No, deny"])
        XCTAssertEqual(options[0].keys, [["ctrl+k"]])
        XCTAssertEqual(PendingPrompt.controlTitle("Next"), "下一步")
        XCTAssertEqual(PendingPrompt.controlTitle("Accessing workspace:"), "访问工作区")
        XCTAssertEqual(PendingPrompt.controlTitle("Security guide"), "安全指南")
        XCTAssertEqual(PendingPrompt.controlTitle("Yes, I trust this folder"), "是，我信任这个文件夹")
        XCTAssertEqual(PendingPrompt.controlTitle("Submit answers"), "提交回答")
        XCTAssertEqual(PendingPrompt.controlTitle("Astra 5.6"), "Astra 5.6")
        XCTAssertEqual(PendingPrompt.controlTitle("Custom command: echo 543"), "Custom command: echo 543")
    }

    func testQuoteMenuUsesTheAppLanguageAndKeepsSystemActions() throws {
        let original = "Astra 123 和中文"
        let selection = SelectableText(text: original, selection: .constant(QuotedSelection()), onQuote: { _ in })
        let coordinator = selection.makeCoordinator()
        let view = UITextView()
        view.text = original
        let range = NSRange(location: 0, length: 5)
        let copy = UIAction(title: "Copy") { _ in }
        let menu = try XCTUnwrap(coordinator.textView(view, editMenuForTextIn: range, suggestedActions: [copy]))
        XCTAssertEqual(menu.children.map(\.title), ["引用", "Copy"])
        XCTAssertEqual(view.text, original)
        XCTAssertNil(coordinator.textView(view, editMenuForTextIn: NSRange(), suggestedActions: [copy]))
        let noQuote = SelectableText(text: original, selection: .constant(QuotedSelection()), onQuote: nil)
        XCTAssertNil(noQuote.makeCoordinator().textView(view, editMenuForTextIn: range, suggestedActions: [copy]))
    }

    func testPermissionTextPreservesCommandsAndAuthorizationScope() {
        let title = PendingPrompt.controlTitle
        XCTAssertEqual(title("Bash command · from the general-purpose agent"), "Bash 命令 · 来自通用智能体")
        XCTAssertEqual(title("This command requires approval"), "这条命令需要批准")
        XCTAssertEqual(title("Do you want to make this edit to projects/我的 App.yml?"), "要对 projects/我的 App.yml 应用这项修改吗？")
        XCTAssertEqual(title("Yes, and don’t ask again for: printf *"), "是，执行“printf *”时不再询问")
        XCTAssertEqual(title("don't ask again for rm commands in ~/x"), "在“~/x”中执行“rm”命令时不再询问")
        let command = "python3 - and awk -F: '$1>11700'"
        let path = "/Volumes/My External Disk 2TB"
        XCTAssertEqual(title("Yes, and don't ask again for \(command) commands in \(path)"),
                       "是，以后在“\(path)”中执行“\(command)”命令时不再询问")
        let start = "date +%s > stamp.txt"
        XCTAssertEqual(title("Yes, and always allow in this conversation for commands that start with '\(start)'"),
                       "是，在本次对话中始终允许以“\(start)”开头的命令")
        XCTAssertEqual(title("Yes, and always allow for commands that start with '\(start)' (Persist to settings.json)"),
                       "是，始终允许以“\(start)”开头的命令，并将此设置保存到 settings.json")
        XCTAssertEqual(title("Yes, and switch to auto mode · auto mode handles these prompts for you"),
                       "是，切换到自动模式，由系统自动处理这类请求")
        for text in [command, path, start, "Run the cmd.txt script verbatim", "Bash command (custom)", "Proposed: Do you want to create a?"] {
            XCTAssertEqual(title(text), text)
        }
    }

    func testKnownFailuresAreChineseWithoutHidingDiagnostics() {
        let board = BoardError(status: 404, code: nil, message: "no boards")
        XCTAssertEqual(board.localizedDescription, "没有看板")
        XCTAssertTrue(board.unsupported)
        XCTAssertEqual(board.message, "no boards")
        let oldHost = AgentError(message: "Update Astra on your computer to send videos.")
        XCTAssertEqual(oldHost.localizedDescription, "请先更新电脑上的 Astra，再发送视频。")
        XCTAssertEqual(APIError.messageForDisplay("The computer has no simulators"), "电脑上没有可用的模拟器")
        XCTAssertEqual(String(localized: "No audio format"), "无法使用当前录音格式")
        let detail = "Unrecognized format in notes-12.txt"
        XCTAssertEqual(AgentError(message: detail).localizedDescription, detail)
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

    func testCreationExcludesUploadsPrivateAndUnrelatedMessages() throws {
        let t = try XCTUnwrap(ChatThread(["id": "t", "title": "Work"]))
        let delivery: JSONValue = ["type": "file", "path": "/tmp/result.pdf"]
        let reply = try XCTUnwrap(ChatMessage([
            "id": "m", "threadId": "t", "message": ["role": "assistant"],
            "metadata": ["endResources": .array([delivery])]
        ]))
        var upload = reply
        upload.role = .user
        XCTAssertNil(SimpleCreation(t, messages: [upload]))
        let other = try XCTUnwrap(ChatThread(["id": "other", "title": "Other"]))
        XCTAssertNil(SimpleCreation(other, messages: [reply]))
        let hidden = try XCTUnwrap(ChatThread(["id": "t", "title": "Private", "isIncognito": true]))
        XCTAssertNil(SimpleCreation(hidden, messages: [reply]))
        let result = try XCTUnwrap(SimpleCreation(t, messages: [upload, reply, reply]))
        XCTAssertEqual(result.resources.map(\.name), ["result.pdf"])
        XCTAssertTrue(result.matches("pdf"))
        var workspace = t
        workspace.artifactWorkspaceId = "real"
        XCTAssertEqual(SimpleCreation(workspace, messages: [])?.workspace, "real")
    }

    func testPersonalChatHasOnlyTheStarDestination() throws {
        let app = AppModel()
        let key = "personal.thread.\(app.pairing?.id ?? "none")"
        let before = UserDefaults.standard.object(forKey: key)
        defer { UserDefaults.standard.set(before, forKey: key) }
        PersonalThread.store("main", for: app.pairing?.id)
        app.seedThreadsForTesting([try XCTUnwrap(ChatThread(["id": "main", "title": "Astra", "isFavorited": true]))])
        XCTAssertTrue(SimpleChats.sections(app, search: "").kept.isEmpty)
        XCTAssertTrue(SimpleChats.sections(app, search: "Astra").recent.isEmpty)
        let nav = SimpleNav()
        nav.pick(.artifacts)
        nav.openChat("main", app)
        XCTAssertEqual(nav.tab, .chat)
        XCTAssertEqual(nav.path, [PersonalRoute.home])
        XCTAssertNotEqual(nav.home, "main")
        nav.openChat("other", app)
        XCTAssertEqual(nav.home, "other")
        XCTAssertTrue(nav.path.isEmpty)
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
        let later = SimpleDrawer.contents(app, search: "", filter: .later, later: ["plain": .distantFuture, "kept": .distantPast])
        XCTAssertEqual(later.recent.map(\.id), ["plain"])
        XCTAssertTrue(later.kept.isEmpty)
        XCTAssertEqual(SimpleChats.sections(app, search: "chat old").recent.map(\.id), ["old"])
    }
}
