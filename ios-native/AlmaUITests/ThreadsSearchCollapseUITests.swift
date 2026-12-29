import XCTest

/// A phone's chat list with its search field pulled down to, then scrolled
/// away from with a slow, steady drag (X: @Alex540545947, "向上滑动搜索框会
/// 消失卡顿"): the field goes, and the rows under the finger must keep
/// following it, with no lurch as it goes. The drag is recorded and judged
/// frame by frame by scripts/search-collapse-video.swift
/// (scripts/search-collapse-check.sh); on its own the test checks the
/// field shows on the pull and is gone after the drag.
final class ThreadsSearchCollapseUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func mark(_ what: String) {
        let line = "COLLAPSEMARK \(what) \(String(format: "%.3f", Date().timeIntervalSince1970))"
        print(line)
        if let path = ProcessInfo.processInfo.environment["COLLAPSE_MARKS"],
           let h = FileHandle(forWritingAtPath: path) ?? (FileManager.default.createFile(atPath: path, contents: nil) ? FileHandle(forWritingAtPath: path) : nil) {
            h.seekToEndOfFile(); h.write((line + "\n").data(using: .utf8)!); try? h.close()
        }
    }

    private func launch(herdr: Bool = false) -> XCUIApplication {
        let app = XCUIApplication()
        var env = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_THREADS_MANY": "1"]
        if herdr { env["ALMA_DEV_THREADS_HERDR"] = "1" }
        app.launchEnvironment = env
        app.launch()
        XCTAssertTrue(app.tabBars.buttons["Astra"].firstMatch.waitForExistence(timeout: 30), "tab bar")
        return app
    }

    private func list(_ app: XCUIApplication) -> XCUIElement {
        app.collectionViews.firstMatch.exists ? app.collectionViews.firstMatch : app.scrollViews.firstMatch
    }

    func testSearchCollapsesWhileTheRowsFollowTheFinger() throws {
        let app = launch()
        let list = list(app)
        let frame = app.windows.firstMatch.frame
        mark("screen \(frame.width) \(frame.height)")
        sleep(1)
        list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.2))
            .press(forDuration: 0.05, thenDragTo: list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.32)))
        let field = app.textFields["threadsSearch"].firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 5), "search shown by a pull")
        sleep(2)
        let lf = list.frame
        mark("list \(lf.minX) \(lf.minY) \(lf.maxX) \(lf.maxY)")
        // A slow drag up, held still at its end: the rows should move with
        // the finger at its speed the whole way, the field going on the way.
        mark("drag")
        list.coordinate(withNormalizedOffset: CGVector(dx: 0.3, dy: 0.8))
            .press(forDuration: 0.3, thenDragTo: list.coordinate(withNormalizedOffset: CGVector(dx: 0.3, dy: 0.45)),
                   withVelocity: 160, thenHoldForDuration: 0.6)
        mark("lift")
        sleep(2)
        mark("end")
        XCTAssertFalse(field.exists && field.isHittable, "search gone once scrolled away from")
        app.terminate()
    }

    /// herdr's list on a phone, laid out as the chats': the same field,
    /// scrolled away from the same way.
    func testHerdrSearchCollapses() throws {
        let app = launch(herdr: true)
        app.tabBars.buttons["herdr"].firstMatch.tap()
        sleep(2)
        let list = list(app)
        let field = app.textFields["herdrSearch"].firstMatch
        XCTAssertFalse(field.exists, "hidden at first")
        list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.2))
            .press(forDuration: 0.05, thenDragTo: list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.32)))
        XCTAssertTrue(field.waitForExistence(timeout: 5), "search shown by a pull")
        sleep(2)
        XCTAssertTrue(field.isHittable, "whole once the list is at rest")
        mark("herdr drag")
        list.coordinate(withNormalizedOffset: CGVector(dx: 0.3, dy: 0.8))
            .press(forDuration: 0.3, thenDragTo: list.coordinate(withNormalizedOffset: CGVector(dx: 0.3, dy: 0.45)),
                   withVelocity: 160, thenHoldForDuration: 0.6)
        mark("herdr lift")
        sleep(2)
        XCTAssertFalse(field.exists && field.isHittable, "search gone once scrolled away from")
        app.terminate()
    }

    /// In use, the field stays put over the rows as they scroll, takes
    /// typing, and goes on Cancel; pulled down to again, it shows again.
    func testSearchFieldInUseStaysAndCancels() throws {
        let app = launch()
        let list = list(app)
        sleep(1)
        list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.2))
            .press(forDuration: 0.05, thenDragTo: list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.32)))
        let field = app.textFields["threadsSearch"].firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 5), "search shown by a pull")
        sleep(1)
        field.tap()
        field.typeText("Fix")
        XCTAssertEqual(field.value as? String, "Fix", "typed into the field")
        list.swipeUp()
        sleep(1)
        XCTAssertTrue(field.isHittable, "a field in use stays as the rows scroll")
        // "Cancel" in whatever language the simulator is in.
        app.buttons.matching(NSPredicate(format: "label IN %@", ["Cancel", "取消", "キャンセル"])).firstMatch.tap()
        sleep(1)
        XCTAssertFalse(field.exists && field.isHittable, "gone on Cancel")
        list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.2))
            .press(forDuration: 0.05, thenDragTo: list.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.32)))
        XCTAssertTrue(field.waitForExistence(timeout: 5), "shown by a pull again")
        sleep(1)
        XCTAssertTrue(field.isHittable, "whole once the list is at rest")
        app.terminate()
    }
}
