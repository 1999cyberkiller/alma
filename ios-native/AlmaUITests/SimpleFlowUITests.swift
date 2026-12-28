import XCTest

/// A walk through the simple interface against its stand-in computer
/// (DevSimpleSurface): the four tabs, the + menu, More, the drawer and a
/// chat. With DESIGN_SHOTS_DIR (pass it as TEST_RUNNER_DESIGN_SHOTS_DIR) each
/// stop is written there as a PNG, light and dark.
final class SimpleFlowUITests: XCTestCase {
    override func setUp() { continueAfterFailure = true }

    private var dir: String? { ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] }

    func testWalkLight() { walk("light") }
    func testWalkDark() { walk("dark") }

    private func launch(_ look: String, at place: String? = nil) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchArguments += ["-AppleLanguages", "(zh-Hans)", "-AppleLocale", "zh_CN", "-ui.simple.name", "九歌"]
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_SIMPLE": "1", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_APPEARANCE": look]
        if let place { app.launchEnvironment["ALMA_DEV_SIMPLE_AT"] = place }
        app.launch()
        return app
    }

    func testWorkLogOpensWithoutExpandingTheConversation() {
        let app = launch("light", at: "worklog")
        let summary = app.buttons["simpleWorkLog"].firstMatch
        guard summary.waitForExistence(timeout: 15), settles({ summary.isHittable }) else {
            XCTFail("No settled work log in the fixture")
            return
        }
        let y = summary.frame.midY
        summary.tap()
        let step = app.buttons["simpleWorkStep"].firstMatch
        XCTAssertTrue(step.waitForExistence(timeout: 5))
        XCTAssertFalse(app.buttons["simpleWorkCopy"].firstMatch.exists)
        step.tap()
        XCTAssertTrue(app.buttons["simpleWorkCopy"].firstMatch.waitForExistence(timeout: 5))
        shot("worklog")
        app.navigationBars.buttons["关闭"].firstMatch.tap()
        XCTAssertTrue(step.waitForNonExistence(timeout: 5))
        XCTAssertTrue(settles { summary.isHittable && abs(summary.frame.midY - y) < 4 })
    }

    func testProjectDiscussionsAndSearch() {
        let app = launch("light", at: "projects")
        let project = app.staticTexts["Astra-site"].firstMatch
        XCTAssertTrue(project.waitForExistence(timeout: 15))
        project.tap()
        let list = app.buttons["simpleDiscussions"].firstMatch
        XCTAssertTrue(list.waitForExistence(timeout: 10))
        list.tap()
        let group = app.buttons["simpleGroup.todo"].firstMatch
        XCTAssertTrue(group.waitForExistence(timeout: 5))
        group.tap()
        app.buttons["simpleSearch"].firstMatch.tap()
        let field = app.textFields["simpleSearchField"].firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 5))
        field.typeText("首页")
        let result = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "首页文案")).firstMatch
        XCTAssertTrue(result.waitForExistence(timeout: 5))
        app.buttons["simpleSearchClear"].firstMatch.tap()
        XCTAssertTrue(field.exists)
        app.buttons["simpleSearchClose"].firstMatch.tap()
        XCTAssertTrue(field.waitForNonExistence(timeout: 5))
        XCTAssertTrue(settles { !result.exists })
        group.tap()
        XCTAssertTrue(result.waitForExistence(timeout: 5))
        shot("project-chats")
    }

    func testCreationsOpenTheirSourceChat() {
        let app = launch("dark", at: "artifacts")
        let chat = app.buttons["simplePictureChat"].firstMatch
        XCTAssertTrue(chat.waitForExistence(timeout: 15))
        chat.tap()
        XCTAssertTrue(settles { app.buttons["simpleTab.chat"].firstMatch.isSelected })
        XCTAssertTrue(app.textViews["composerField"].firstMatch.waitForExistence(timeout: 10))
    }

    private func walk(_ look: String) {
        let app = launch(look)
        let tabs = ["chat", "projects", "code", "artifacts"].map { app.buttons["simpleTab.\($0)"].firstMatch }
        XCTAssertTrue(tabs[0].waitForExistence(timeout: 30))
        XCTAssertTrue(app.descendants(matching: .any)["simpleGreeting"].firstMatch.exists)
        noTitle(app)
        shot("1-home-\(look)")

        // The + menu reads from the top down, and a tap beside it puts it away.
        let plus = app.buttons["simplePlus"].firstMatch
        let menu = app.descendants(matching: .any)["simplePlusMenu"].firstMatch
        plus.tap()
        XCTAssertTrue(menu.waitForExistence(timeout: 5))
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.2)).tap()
        XCTAssertTrue(menu.waitForNonExistence(timeout: 5))
        plus.tap()
        let rows = ["相机", "照片", "文件", "插件", "更多"].map { menu.buttons[$0].firstMatch }
        XCTAssertTrue(rows[0].waitForExistence(timeout: 5))
        for (a, b) in zip(rows, rows.dropFirst()) { XCTAssertLessThan(a.frame.midY, b.frame.midY) }
        shot("2-plus-\(look)")
        rows[4].tap()
        XCTAssertTrue(app.buttons["simpleMore.model"].firstMatch.waitForExistence(timeout: 5))
        shot("3-more-\(look)")
        app.navigationBars["更多"].buttons["关闭"].firstMatch.tap()

        for (i, name) in [(1, "projects"), (2, "code"), (3, "artifacts")] {
            tabs[i].tap()
            sleep(2)
            XCTAssertTrue(tabs[i].isSelected, name)
            noTitle(app)
            shot("\(i + 3)-\(name)-\(look)")
        }

        // A finger along the tabs turns the pages; held, a tab shows what
        // was last open in it.
        tabs[3].press(forDuration: 0.05, thenDragTo: tabs[1], withVelocity: .slow, thenHoldForDuration: 0.1)
        XCTAssertTrue(settles { tabs[1].isSelected })
        tabs[0].press(forDuration: 1)
        XCTAssertTrue(menu.waitForExistence(timeout: 5))
        shot("6b-held-\(look)")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.9, dy: 0.2)).tap()
        XCTAssertTrue(menu.waitForNonExistence(timeout: 5))

        // The drawer: a finger to the right anywhere on a page pulls it out,
        // and is no tap on the row it began on; a tap on the page beside it
        // puts it back.
        let compose = app.buttons["simpleCompose"].firstMatch
        let row = app.staticTexts["Astra-site"].firstMatch
        XCTAssertTrue(row.waitForExistence(timeout: 5))
        row.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5))
            .press(forDuration: 0.05, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.9, dy: 0.45)))
        XCTAssertTrue(settles { compose.isHittable })
        shot("7-drawer-\(look)")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.95, dy: 0.5)).tap()
        XCTAssertTrue(settles { !compose.isHittable && tabs[1].isHittable })
        XCTAssertTrue(app.buttons["simpleNewProject"].firstMatch.isHittable, "a row was opened")
        tabs[0].tap()
        app.buttons["simpleList"].firstMatch.tap()
        XCTAssertTrue(settles { compose.isHittable })
        app.buttons["图标线宽检查"].firstMatch.tap()

        // A chat keeps the tabs.
        let field = app.textViews["composerField"].firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 10))
        sleep(1)
        XCTAssertTrue(tabs[1].isHittable)
        shot("8-chat-\(look)")
        // From the middle of the chat too.
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.3, dy: 0.45))
            .press(forDuration: 0.05, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.9, dy: 0.45)))
        XCTAssertTrue(settles { compose.isHittable })
        app.buttons["simpleSettings"].firstMatch.tap()
        XCTAssertTrue(app.buttons["settings.all"].firstMatch.waitForExistence(timeout: 5))
        shot("8b-settings-\(look)")
        app.navigationBars["设置"].buttons["关闭"].firstMatch.tap()
        XCTAssertTrue(settles { compose.isHittable })
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.95, dy: 0.5)).tap()
        XCTAssertTrue(settles { !compose.isHittable })

        app.buttons["simpleNewChat"].firstMatch.tap()
        XCTAssertTrue(tabs[1].waitForExistence(timeout: 5))
        field.tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5))
        sleep(1)
        shot("9-keyboard-\(look)")
        // The first word leaves the bar as tall as it was.
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5))
        var still = plus.frame
        XCTAssertTrue(settles {
            usleep(500_000)
            let was = still
            still = plus.frame
            return abs(still.midY - was.midY) < 0.6
        })
        field.typeText("帮我看看")
        // `typeText` sends the keyboard away for a second and a half.
        sleep(2)
        XCTAssertTrue(settles { abs(plus.frame.midY - still.midY) < 0.6 }, "\(still) \(plus.frame)")
        shot("10-typed-\(look)")

        // Searching: the field rests on the keyboard.
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.3)).tap()
        XCTAssertTrue(settles { tabs[3].isHittable })
        tabs[3].tap()
        app.buttons["simpleSearch"].firstMatch.tap()
        XCTAssertTrue(app.textFields["simpleSearchField"].firstMatch.waitForExistence(timeout: 5))
        sleep(1)
        shot("11-search-\(look)")
        app.terminate()
    }

    /// What five trips of the drawer cost, to compare one build with another.
    func testDrawerCost() {
        let app = launch("dark")
        let list = app.buttons["simpleList"].firstMatch, compose = app.buttons["simpleCompose"].firstMatch
        XCTAssertTrue(list.waitForExistence(timeout: 30))
        sleep(3)
        measure(metrics: [XCTCPUMetric(application: app)]) {
            for _ in 0..<5 {
                list.tap()
                _ = settles { compose.isHittable }
                app.coordinate(withNormalizedOffset: CGVector(dx: 0.95, dy: 0.5)).tap()
                _ = settles { !compose.isHittable }
            }
        }
    }

    /// Every tab's own page names itself on the page, never in the bar too.
    private func noTitle(_ app: XCUIApplication) {
        XCTAssertEqual(app.navigationBars.staticTexts.allElementsBoundByIndex.filter { $0.exists && !$0.label.isEmpty && $0.isHittable && $0.frame.width > 2 }.map { $0.label }, [])
    }

    /// The page comes to be so within a few seconds.
    private func settles(_ so: () -> Bool) -> Bool {
        let end = Date().addingTimeInterval(5)
        while !so() {
            if Date() > end { return false }
            usleep(200_000)
        }
        return true
    }

    private func shot(_ name: String) {
        guard let dir else { return }
        usleep(700_000)
        let url = URL(fileURLWithPath: dir).appendingPathComponent("\(name).png")
        try? FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        XCTAssertNoThrow(try XCUIScreen.main.screenshot().pngRepresentation.write(to: url))
    }
}
