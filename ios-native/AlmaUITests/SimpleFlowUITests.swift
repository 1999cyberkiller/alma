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

        // The drawer: the page slides aside, and a tap on it brings it back.
        tabs[0].tap()
        app.buttons["simpleList"].firstMatch.tap()
        XCTAssertTrue(app.buttons["simpleCompose"].firstMatch.waitForExistence(timeout: 5))
        shot("7-drawer-\(look)")
        app.buttons["图标线宽检查"].firstMatch.tap()

        // In a chat the tabs give way, and one bar is left at the foot.
        let field = app.textViews["composerField"].firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 10))
        sleep(1)
        XCTAssertFalse(tabs[1].isHittable)
        shot("8-chat-\(look)")

        app.buttons["simpleNewChat"].firstMatch.tap()
        XCTAssertTrue(tabs[1].waitForExistence(timeout: 5))
        field.tap()
        XCTAssertTrue(settles { !tabs[1].isHittable })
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
        app.terminate()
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
