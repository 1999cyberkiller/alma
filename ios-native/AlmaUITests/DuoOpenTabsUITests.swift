import XCTest

/// An iPhone Duo opened out (an iPad simulator stands in, ALMA_DEV_DUO).
/// On its side the Alma | herdr | Remote Desktop tabs are the rail down the
/// right edge, and the list's herdr button and the bar's Control Computer
/// are gone, which said each thing twice beside them (photo, 2026-12-23
/// 03:32). Upright the system lays the tabs across the bottom, over the
/// page's composer (03:33): hidden there, with the list's herdr button
/// back. Shots go to DESIGN_SHOTS_DIR when it is set.
final class DuoOpenTabsUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func shot(_ name: String) {
        let a = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        a.name = name
        a.lifetime = .keepAlways
        add(a)
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func launch(wide: Bool) -> XCUIApplication {
        XCUIDevice.shared.orientation = .portrait
        let app = XCUIApplication()
        var env = [
            "ALMA_DEV_SCREEN": "board", "ALMA_DEV_BOARD_REAL": "1", "ALMA_DEV_BOARD_HOME": "chats",
            "ALMA_DEV_DUO": "1", "ALMA_DEV_NO_SAFE_MODE": "1",
        ]
        if wide { env["ALMA_DEV_DUO_WIDE"] = "1" }
        app.launchEnvironment = env
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US", "-appearance", "dark"]
        app.launch()
        return app
    }

    private func hittable(_ app: XCUIApplication, _ label: String) -> XCUIElement? {
        app.buttons.matching(NSPredicate(format: "label == %@", label)).allElementsBoundByIndex.first { $0.exists && $0.isHittable }
    }

    private func tabShown(_ app: XCUIApplication, _ label: String) -> Bool {
        let tab = app.sideTab(label)
        return tab.exists && tab.isHittable
    }

    func testOnItsSideTheTabsAloneSwitch() throws {
        let app = launch(wide: true)
        XCTAssertTrue(app.sideTab("herdr").waitForExistence(timeout: 30), "no herdr tab on the rail")
        sleep(2)
        shot("duo-open-wide-alma")
        XCTAssertTrue(tabShown(app, "Remote Desktop"), "no Remote Desktop tab")
        XCTAssertNil(hittable(app, "Agents"), "the list's herdr button is still there beside the tab")
        XCTAssertNil(hittable(app, "Control Computer"), "Control Computer is still on the bar beside the tab")

        app.sideTab("herdr").tap()
        sleep(2)
        shot("duo-open-wide-herdr")
        XCTAssertNil(hittable(app, "Chats"), "herdr's list has a Chats button beside the Alma tab")
        app.sideTab("Astra").tap()
        sleep(2)
        XCTAssertTrue(tabShown(app, "herdr"), "the tabs went away")
    }

    func testUprightNoTabsOverThePage() throws {
        let app = launch(wide: false)
        let show = app.buttons["Show Sidebar"].firstMatch
        if show.waitForExistence(timeout: 30) {
            sleep(1)
            show.tap()
            sleep(1)
        }
        let herdr = try XCTUnwrap({ () -> XCUIElement? in
            for _ in 0..<10 { if let b = hittable(app, "Agents") { return b }; sleep(1) }
            return nil
        }(), "no herdr button in the list's bar")
        shot("duo-open-tall")
        XCTAssertFalse(tabShown(app, "Remote Desktop"), "the tab bar is up over the page")
        XCTAssertFalse(tabShown(app, "herdr"), "the tab bar is up over the page")
        herdr.tap()
        XCTAssertTrue(app.buttons["Chats"].firstMatch.waitForExistence(timeout: 10), "herdr's list didn't come in")
        sleep(1)
        shot("duo-open-tall-herdr")
        XCTAssertFalse(tabShown(app, "Remote Desktop"), "the tab bar came up on herdr's side")
    }
}
