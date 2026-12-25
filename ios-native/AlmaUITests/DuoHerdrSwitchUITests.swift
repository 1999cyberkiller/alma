import XCTest

/// A folded iPhone Duo (ALMA_DEV_DUO on a phone simulator): the Agents
/// button slides herdr's list in over the chats and Chats slides it back,
/// both lists kept alive. Swapping one list for the other built a whole
/// list on each tap: a frozen beat, then a cut, both ways. Each tap is
/// marked (SWMARK, epoch seconds) for scripts/duo-switch-film.sh, which
/// reads the recording frame by frame. Shots go to DESIGN_SHOTS_DIR.
final class DuoHerdrSwitchUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private func shot(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        let png = XCUIScreen.main.screenshot().pngRepresentation
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? png.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func mark(_ line: String) {
        let text = "SWMARK \(line)"
        print(text)
        guard let path = ProcessInfo.processInfo.environment["SWITCH_MARKS"],
              let h = FileHandle(forWritingAtPath: path) else { return }
        h.seekToEndOfFile()
        h.write((text + "\n").data(using: .utf8)!)
        try? h.close()
    }

    private var now: String { String(format: "%.3f", Date().timeIntervalSince1970) }

    func testAgentsSlideInAndOutKeepingBothLists() throws {
        XCUIDevice.shared.orientation = .portrait
        let app = XCUIApplication()
        app.launchEnvironment = [
            "ALMA_DEV_SCREEN": "board", "ALMA_DEV_BOARD_REAL": "1", "ALMA_DEV_BOARD_HOME": "chats",
            "ALMA_DEV_DUO": "1", "ALMA_DEV_NO_SAFE_MODE": "1",
        ]
        app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US", "-appearance", "dark"]
        app.launch()
        // herdr's own title is an "Agents" menu too: the chat list's
        // button is the one in its top bar, found once while it is alone.
        // The rail's tabs (SideTabs): herdr and Alma.
        let agents = app.sideTab("herdr")
        let chats = app.sideTab("Astra")
        let empty = app.staticTexts["No chats yet"].firstMatch
        XCTAssertTrue(agents.waitForExistence(timeout: 30), "no Agents button on the chat list")
        // The agents list is built off screen once the chats settle.
        sleep(2)
        XCTAssertTrue(empty.exists, "the fixture's chat list isn't empty")
        let agentsAt = agents.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5))
        let screen = app.windows.firstMatch.frame
        mark("screen \(screen.width) \(screen.height)")
        shot("duo-switch-0-chats")
        for round in 0..<2 {
            mark("in\(round) \(now)")
            agentsAt.tap()
            XCTAssertTrue(chats.waitForExistence(timeout: 5), "herdr's list didn't come in (round \(round))")
            XCTAssertTrue(chats.isHittable, "herdr's Chats button can't be tapped (round \(round))")
            sleep(1)
            XCTAssertFalse(empty.isHittable, "the chat list is still on show under herdr (round \(round))")
            shot("duo-switch-\(round)-herdr")
            let chatsAt = chats.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5))
            mark("out\(round) \(now)")
            chatsAt.tap()
            XCTAssertTrue(empty.waitForExistence(timeout: 5), "the chat list didn't come back (round \(round))")
            sleep(1)
            XCTAssertTrue(empty.isHittable, "the chat list isn't back on show (round \(round))")
            shot("duo-switch-\(round)-chats")
        }
    }
}
