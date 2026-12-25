import XCTest

/// An open iPhone Duo held upright: the list slides in over the page.
/// With the list away, Settings, Devices and Control Computer are on the
/// page and work from there, the pairing sheet included. With the list
/// over the page they are in its gear menu: on the page under the list's
/// dimming a tap only closed the list (Discord: Axel Burks). An iPad
/// simulator held upright stands in for the Duo (ALMA_DEV_DUO). Shots go
/// to DESIGN_SHOTS_DIR when it is set.
final class DuoOverlaySidebarToolsUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func shot(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        let png = XCUIScreen.main.screenshot().pngRepresentation
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? png.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func launch() -> XCUIApplication {
        XCUIDevice.shared.orientation = .portrait
        let app = XCUIApplication()
        app.launchEnvironment = [
            "ALMA_DEV_SCREEN": "board", "ALMA_DEV_BOARD_REAL": "1", "ALMA_DEV_BOARD_HOME": "chats",
            "ALMA_DEV_DUO": "1", "ALMA_DEV_NO_SAFE_MODE": "1",
        ]
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US", "-appearance", "dark"]
        app.launch()
        XCTAssertTrue(app.buttons["Show Sidebar"].firstMatch.waitForExistence(timeout: 30), "no sidebar button on the page")
        sleep(1)
        return app
    }

    private func settingsShown(_ app: XCUIApplication) -> Bool {
        app.descendants(matching: .any)["settings.textSize"].waitForExistence(timeout: 10)
            || app.navigationBars["Settings"].waitForExistence(timeout: 2)
    }

    func testToolsOnThePageWithTheListAway() throws {
        let app = launch()
        shot("duo-overlay-closed")
        let gear = app.buttons["Settings"].firstMatch
        XCTAssertTrue(gear.exists && gear.isHittable, "no Settings on the page with the list away")
        XCTAssertGreaterThan(gear.frame.midX, 400, "Settings isn't on the page: \(gear.frame)")
        XCTAssertTrue(app.buttons["Control Computer"].exists, "no Control Computer on the page")

        // Devices → Add a Device: the pairing sheet, hung off the page now.
        let devices = app.buttons.matching(NSPredicate(format: "label CONTAINS 'Devices'")).firstMatch
        XCTAssertTrue(devices.exists, "no Devices on the page")
        devices.tap()
        let add = app.buttons["Add a Device"].firstMatch
        XCTAssertTrue(add.waitForExistence(timeout: 5), "no Add a Device in the menu")
        add.tap()
        let pairing = app.staticTexts["On your computer, open Astra → Settings → Remote Access."].firstMatch
        XCTAssertTrue(pairing.waitForExistence(timeout: 10), "the pairing sheet didn't open from the page")
        shot("duo-overlay-pairing")
    }

    func testSettingsFromThePage() throws {
        let app = launch()
        app.buttons["Settings"].firstMatch.tap()
        sleep(1)
        shot("duo-overlay-page-settings")
        XCTAssertTrue(settingsShown(app), "Settings didn't open from the page")
    }

    func testSettingsFromTheOverlaidList() throws {
        let app = launch()
        app.buttons["Show Sidebar"].firstMatch.tap()
        sleep(2)
        shot("duo-overlay-open")
        // The list's own gear, inside the list's frame; none left on the page.
        let gears = app.buttons.matching(identifier: "Settings").allElementsBoundByIndex.filter { $0.exists && $0.isHittable }
        let gear = gears.min { $0.frame.minX < $1.frame.minX }
        XCTAssertNotNil(gear, "no Settings button with the list open")
        guard let gear else { return }
        XCTAssertLessThan(gear.frame.midX, 400, "Settings is not in the list: \(gear.frame)")
        XCTAssertFalse(gears.contains { $0.frame.midX > 700 }, "Settings still on the dimmed page")
        gear.tap()
        // A narrow list's gear is a menu: its Settings row lines up with
        // its Control Computer row.
        let control = app.buttons["Control Computer"].firstMatch
        XCTAssertTrue(control.waitForExistence(timeout: 5), "the list's gear menu didn't open")
        sleep(1)
        let cc = control.frame
        let all = app.descendants(matching: .any).matching(NSPredicate(format: "label == 'Settings'")).allElementsBoundByIndex
        let row = all.filter { $0.exists && $0.frame != gear.frame && abs($0.frame.minX - cc.minX) < 40 && $0.frame.height > 0 }.first
        XCTAssertNotNil(row, "no Settings row in the menu: control \(cc), gear \(gear.frame), candidates \(all.map { "\($0.elementType.rawValue) \($0.frame)" })")
        guard let row else { return }
        if row.isHittable { row.tap() } else { row.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5)).tap() }
        sleep(1)
        shot("duo-overlay-settings")
        XCTAssertTrue(settingsShown(app), "Settings didn't open")
    }
}
