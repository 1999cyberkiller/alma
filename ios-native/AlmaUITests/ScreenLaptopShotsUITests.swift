import XCTest

/// The full-screen computer page in the laptop layout (forced on, as a
/// half-folded iPhone Duo shows it): the screen above, keys and trackpad
/// below with nothing overlapping, ⇧ latching for one key. Shots go to
/// DESIGN_SHOTS_DIR when it is set.
@MainActor
final class ScreenLaptopShotsUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    func testLaptopLayout() throws {
        let env = ProcessInfo.processInfo.environment
        let app = XCUIApplication()
        app.launchEnvironment = [
            "ALMA_DEV_SCREEN_MOUSE": "cursor", "ALMA_DEV_SCREEN_FULL": "1",
            "ALMA_DEV_SCREEN_LAPTOP": "1", "ALMA_DEV_NO_SAFE_MODE": "1",
        ]
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()

        let save = { (name: String) in
            guard let dir = env["DESIGN_SHOTS_DIR"] else { return }
            try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
            try? XCUIScreen.main.screenshot().pngRepresentation
                .write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name)\(env["DESIGN_SHOTS_SUFFIX"] ?? "").png"))
        }

        let one = app.buttons["laptop.key.1"]
        XCTAssertTrue(one.waitForExistence(timeout: 30), "no laptop keyboard")
        sleep(3)
        save("laptop-1")
        // The page under the cover has a stage too: the laptop's is the top one.
        let stages = app.otherElements.matching(identifier: "screen.stage").allElementsBoundByIndex
        let stage = try XCTUnwrap(stages.min { $0.frame.minY < $1.frame.minY }, "no stage")

        // The screen stays above the keys, and the keys above the trackpad.
        let esc = app.buttons["laptop.key.esc"]
        XCTAssertLessThanOrEqual(stage.frame.maxY, app.buttons["laptop.key.`"].frame.minY + 1,
                                 "the screen runs into the keys (\(stage.frame))")
        XCTAssertTrue(esc.exists)
        // The deck: the strip above the keys, the dock below them.
        let settings = app.buttons["laptop.settings"]
        let modeSwitch = app.buttons["laptop.modeSwitch"]
        let window = app.windows.firstMatch.frame
        if modeSwitch.exists {
            XCTAssertLessThanOrEqual(settings.frame.maxY, app.buttons["laptop.key.`"].frame.minY + 1, "the strip \(settings.frame) is not above the keys")
            XCTAssertGreaterThanOrEqual(modeSwitch.frame.minY, app.buttons["laptop.key.space"].frame.maxY - 1, "the dock is not under the keys")
            XCTAssertLessThanOrEqual(modeSwitch.frame.maxY, window.maxY)
            let deckMid = (settings.frame.minX + app.buttons["laptop.look"].frame.maxX) / 2
            XCTAssertEqual(modeSwitch.frame.midX, deckMid, accuracy: 2, "Trackpad is not in the dock's middle")
            XCTAssertEqual(modeSwitch.label, "Trackpad")
        }

        // ⇧ latches for one key, as the bar's does.
        XCTAssertEqual(one.label, "1")
        app.buttons["laptop.key.shift"].tap()
        XCTAssertEqual(one.label, "!")
        save("laptop-2-shift")
        one.tap()
        XCTAssertEqual(one.label, "1")

        // fn turns the number row into F-keys.
        app.buttons["laptop.key.fn"].tap()
        XCTAssertEqual(one.label, "F1")
        save("laptop-3-fn")
        one.tap()
        XCTAssertEqual(one.label, "1")

        guard modeSwitch.exists else { return }
        // Trackpad: it takes the keys' place, and the pill says Keyboard.
        let keysFrame = app.buttons["laptop.key.q"].frame
        modeSwitch.tap()
        sleep(1)
        save("laptop-4-trackpad-tapped")
        let pad = app.descendants(matching: .any)["screen.trackpad"]
        XCTAssertTrue(pad.waitForExistence(timeout: 5), "no trackpad: \(modeSwitch.label) \(modeSwitch.frame) \(app.debugDescription.split(separator: "\n").filter { $0.contains("trackpad") || $0.contains("Trackpad") || $0.contains("Keyboard") }.joined(separator: " | "))")
        sleep(1)
        XCTAssertFalse(app.buttons["laptop.key.q"].isHittable, "the keys stayed under the trackpad")
        XCTAssertLessThanOrEqual(pad.frame.minY, keysFrame.minY, "the trackpad \(pad.frame) is not where the keys were")
        XCTAssertEqual(modeSwitch.label, "Keyboard")
        save("laptop-4-trackpad")
        // Zoom: its own pad; tapped again, back to the trackpad.
        app.buttons["laptop.zoom"].tap()
        sleep(1)
        XCTAssertTrue(pad.exists, "no zoom pad")
        save("laptop-5-zoom")
        app.buttons["laptop.zoom"].tap()
        // The deck's own look.
        app.buttons["laptop.look"].tap()
        sleep(1)
        save("laptop-6-look")
        let volume = app.buttons["laptop.volume"]
        if volume.exists {
            volume.tap()
            XCTAssertTrue(app.buttons["laptop.volume.up"].waitForExistence(timeout: 3), "volume did not open")
            save("laptop-7-volume")
        }
        app.buttons["laptop.look"].tap()
        modeSwitch.tap()
        XCTAssertTrue(app.buttons["laptop.key.q"].waitForExistence(timeout: 5), "the keys did not come back")
    }

    /// Folded while the Screen tab shows in the sheet (not the full page):
    /// the full page opens by itself, in the laptop layout.
    func testFoldOnTheScreenTabOpensTheLaptop() throws {
        let env = ProcessInfo.processInfo.environment
        let app = XCUIApplication()
        app.launchEnvironment = [
            "ALMA_DEV_SCREEN_MOUSE": "cursor", "ALMA_DEV_SCREEN_LAPTOP": "1", "ALMA_DEV_NO_SAFE_MODE": "1",
        ]
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        XCTAssertTrue(app.buttons["laptop.key.1"].waitForExistence(timeout: 30), "folding on the tab did not open the laptop")
        sleep(2)
        if let dir = env["DESIGN_SHOTS_DIR"] {
            try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
            try? XCUIScreen.main.screenshot().pngRepresentation
                .write(to: URL(fileURLWithPath: dir).appendingPathComponent("laptop-4-from-tab\(env["DESIGN_SHOTS_SUFFIX"] ?? "").png"))
        }
    }

    /// The dock's apps: a finger slid along them and let go opens the app
    /// it ended on; a tap opens the one tapped. Held, they are magnified
    /// (the shot).
    func testDockSlidesToAnApp() throws {
        let env = ProcessInfo.processInfo.environment
        let app = XCUIApplication()
        app.launchEnvironment = [
            "ALMA_DEV_SCREEN_MOUSE": "cursor", "ALMA_DEV_SCREEN_FULL": "1", "ALMA_DEV_SCREEN_WINDOWS": "desktop",
            "ALMA_DEV_SCREEN_LAPTOP": "1", "ALMA_DEV_NO_SAFE_MODE": "1",
        ]
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        let dock = app.otherElements["laptop.apps"]
        XCTAssertTrue(dock.waitForExistence(timeout: 30), "no apps in the dock")
        sleep(2)
        let icons = dock.buttons.allElementsBoundByIndex
        let names = icons.map(\.label)
        XCTAssertGreaterThanOrEqual(names.count, 2, "the dock shows \(names)")
        guard names.count >= 2 else { return }
        let last = names.count - 1
        // Pressed on the first, slid to the last, let go.
        let row = dock.frame
        let from = dock.coordinate(withNormalizedOffset: CGVector(dx: (icons[0].frame.midX - row.minX) / row.width, dy: 0.5))
        let to = dock.coordinate(withNormalizedOffset: CGVector(dx: (icons[last].frame.midX - row.minX) / row.width, dy: 0.5))
        from.press(forDuration: 0.3, thenDragTo: to, withVelocity: 120, thenHoldForDuration: 0.3)
        XCTAssertEqual(dock.value as? String, names[last], "slid to \(names[last]), opened \(dock.value ?? "nothing")")
        // A tap on the first.
        icons[0].tap()
        XCTAssertEqual(dock.value as? String, names[0], "tapped \(names[0]), opened \(dock.value ?? "nothing")")
        // Laid out as before: nothing moved for the touches.
        XCTAssertEqual(dock.frame, row)
        if let dir = env["DESIGN_SHOTS_DIR"] {
            try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
            try? XCUIScreen.main.screenshot().pngRepresentation
                .write(to: URL(fileURLWithPath: dir).appendingPathComponent("dock-1-rest.png"))
        }
    }

    /// A Mac whose Alma can't bring the app where the phone looks: the dock
    /// says so over itself, rather than the tap seeming to do nothing.
    func testDockSaysWhenTheMacCantOpen() throws {
        let env = ProcessInfo.processInfo.environment
        let app = XCUIApplication()
        app.launchEnvironment = [
            "ALMA_DEV_SCREEN_MOUSE": "cursor", "ALMA_DEV_SCREEN_FULL": "1", "ALMA_DEV_SCREEN_WINDOWS": "desktop",
            "ALMA_DEV_SCREEN_LAPTOP": "1", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_DOCK_FAIL": "1",
        ]
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        let dock = app.otherElements["laptop.apps"]
        XCTAssertTrue(dock.waitForExistence(timeout: 30), "no apps in the dock")
        sleep(2)
        dock.buttons.firstMatch.tap()
        let notice = app.staticTexts["laptop.apps.notice"]
        XCTAssertTrue(notice.waitForExistence(timeout: 3), "no word on why the app didn't open")
        XCTAssertTrue(notice.label.contains("Update Astra"), notice.label)
        XCTAssertLessThan(notice.frame.maxY, dock.frame.minY, "the notice sits over the dock")
        if let dir = env["DESIGN_SHOTS_DIR"] {
            try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
            try? XCUIScreen.main.screenshot().pngRepresentation
                .write(to: URL(fileURLWithPath: dir).appendingPathComponent("dock-3-notice.png"))
        }
        // Gone again a few seconds on.
        sleep(5)
        XCTAssertFalse(notice.exists, "the notice stayed")
    }

    /// A finger held on the dock's second app: the shot of it magnified.
    func testDockHeldShot() throws {
        let env = ProcessInfo.processInfo.environment
        let app = XCUIApplication()
        app.launchEnvironment = [
            "ALMA_DEV_SCREEN_MOUSE": "cursor", "ALMA_DEV_SCREEN_FULL": "1", "ALMA_DEV_SCREEN_WINDOWS": "desktop",
            "ALMA_DEV_SCREEN_LAPTOP": "1", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_DOCK_HOLD": "1",
        ]
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        XCTAssertTrue(app.otherElements["laptop.apps"].waitForExistence(timeout: 30), "no apps in the dock")
        sleep(3)
        if let dir = env["DESIGN_SHOTS_DIR"] {
            try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
            try? XCUIScreen.main.screenshot().pngRepresentation
                .write(to: URL(fileURLWithPath: dir).appendingPathComponent("dock-2-held.png"))
        }
    }
}
