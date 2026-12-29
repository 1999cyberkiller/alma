import XCTest

/// Alma | herdr | Remote Desktop on a phone is the system's tab bar
/// (SideTabs): each tab whole and named for VoiceOver, in Chinese and
/// English; herdr's tab swaps the list; Remote Desktop opens the computer
/// and leaves the tab picked before still picked. Shots are attached.
final class SideTabsUITests: XCTestCase {
    override func setUp() { continueAfterFailure = true }

    private func shot(_ name: String) {
        let a = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        a.name = name
        a.lifetime = .keepAlways
        add(a)
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private let languages: [(code: String, locale: String, remote: String)] = [
        ("zh-Hans", "zh_CN", "远程桌面"), ("en", "en_US", "Remote Desktop"),
    ]

    func testPhoneTabs() throws {
        for lang in languages {
            let app = XCUIApplication()
            app.launchArguments = ["-AppleLanguages", "(\(lang.code))", "-AppleLocale", lang.locale]
            app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_THREADS_HERDR": "1"]
            app.launch()
            try XCTSkipIf(app.windows.firstMatch.frame.width > 440, "a phone's list, not one beside a page")
            let bar = app.tabBars.firstMatch
            let remote = bar.buttons[lang.remote].firstMatch
            XCTAssertTrue(remote.waitForExistence(timeout: 20), "no tab bar (\(lang.code))")
            sleep(1)
            let window = app.windows.firstMatch.frame
            let tabs = ["Astra", "herdr", lang.remote].map { bar.buttons[$0].firstMatch }.filter { $0.exists }
            XCTAssertGreaterThanOrEqual(tabs.count, 2, "tabs missing (\(lang.code))")
            for t in tabs {
                XCTAssertTrue(t.isHittable, "\(t.label) can't be tapped (\(lang.code))")
                XCTAssertTrue(window.contains(t.frame), "\(t.label) runs off the window (\(lang.code)): \(t.frame)")
            }
            shot("tabs-\(lang.code)-alma")
            let herdr = bar.buttons["herdr"].firstMatch
            if herdr.exists {
                herdr.tap()
                XCTAssertTrue(app.buttons["herdrNewTab"].firstMatch.waitForExistence(timeout: 5), "herdr's list didn't come in (\(lang.code))")
                XCTAssertTrue(herdr.isSelected, "herdr's tab not picked (\(lang.code))")
                sleep(1)
                shot("tabs-\(lang.code)-herdr")
            }
            remote.tap()
            sleep(2)
            shot("tabs-\(lang.code)-remote")
            XCTAssertFalse(remote.isHittable, "the computer didn't open over the tabs (\(lang.code))")
            let close = app.buttons["screen.rail.close"].firstMatch
            if close.exists, close.isHittable { close.tap() } else {
                app.windows.firstMatch.coordinate(withNormalizedOffset: CGVector(dx: 0.077, dy: 0.095)).tap()
            }
            XCTAssertTrue(remote.waitForExistence(timeout: 5) && remote.isHittable, "the tabs didn't come back (\(lang.code))")
            sleep(1)
            XCTAssertFalse(remote.isSelected, "Remote Desktop stayed picked (\(lang.code))")
            if herdr.exists { XCTAssertTrue(herdr.isSelected, "herdr's tab not picked again (\(lang.code))") }
            shot("tabs-\(lang.code)-back")
            app.terminate()
        }
    }

    /// Alma's home has its composer at the foot, no tabs, for as long as it
    /// is open: herdr's page, made out of sight a few seconds in, brought
    /// them up over it (postmortem/473). The list over the home has them.
    func testTheHomeHasNoTabsAndItsListHas() throws {
        let app = XCUIApplication()
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_THREADS_PERSONAL": "1",
                                 "ALMA_DEV_THREADS_HERDR": "1"]
        app.launch()
        try XCTSkipIf(app.windows.firstMatch.frame.width > 440, "a phone's home, not one beside a page")
        let chats = app.buttons["Chats and search"].firstMatch
        XCTAssertTrue(chats.waitForExistence(timeout: 20), "no home")
        let herdr = app.tabBars.buttons["herdr"].firstMatch, alma = app.tabBars.buttons["Astra"].firstMatch
        XCTAssertFalse(herdr.waitForExistence(timeout: 12) && herdr.isHittable, "tabs over the home's foot")
        shot("home-foot")
        for round in 0..<2 {
            chats.tap()
            XCTAssertTrue(herdr.waitForExistence(timeout: 5) && herdr.isHittable, "no tabs over the list (\(round))")
            herdr.tap()
            XCTAssertTrue(app.buttons["herdrNewTab"].firstMatch.waitForExistence(timeout: 5), "herdr's list didn't come in (\(round))")
            sleep(1)
            XCTAssertTrue(alma.isHittable, "no way back from herdr's list (\(round))")
            shot("home-herdr-\(round)")
            alma.tap()
            sleep(1)
            XCTAssertTrue(herdr.isHittable, "the tabs left the list (\(round))")
            app.buttons.matching(NSPredicate(format: "label == 'Back' OR identifier == 'BackButton'")).firstMatch.tap()
            XCTAssertTrue(chats.waitForExistence(timeout: 5), "not back on the home (\(round))")
            sleep(1)
            XCTAssertFalse(herdr.exists && herdr.isHittable, "the tabs stayed over the home (\(round))")
            shot("home-again-\(round)")
        }
    }
}

extension XCUIApplication {
    /// One of the Alma | herdr | Remote Desktop tabs. A phone's floating bar
    /// is a tab bar; a Duo's rail down the right edge isn't one to
    /// accessibility, its tabs plain buttons there (a page's Back button
    /// can carry the same label, so not that one).
    func sideTab(_ label: String) -> XCUIElement {
        if tabBars.firstMatch.exists { return tabBars.buttons[label].firstMatch }
        return buttons.matching(NSPredicate(format: "label == %@ AND identifier != %@", label, "BackButton")).firstMatch
    }
}
