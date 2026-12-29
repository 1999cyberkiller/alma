import XCTest

/// herdr calls p1 blocked, but its chat (the agent's session file) has the
/// call done and the person's message just sent: it is at work, and the
/// "Waiting for you" card stays away (agy drew the message above its input
/// box, read as a choice, X: @Orz_C). Without that, the card still comes.
final class HerdrBusyNoAskUITests: XCTestCase {
    private func launch(_ env: [String: String]) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_HERDR_OPEN": "p1"].merging(env) { $1 }
        app.launch()
        return app
    }

    private func save(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    func testBusyChatHasNoCard() throws {
        let app = launch(["ALMA_DEV_HERDR_APPROVAL": "busy"])
        let sent = app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS '测试12345'")).firstMatch
        XCTAssertTrue(sent.waitForExistence(timeout: 30), "the chat didn't load")
        sleep(4)
        save("busy-no-card")
        XCTAssertFalse(app.staticTexts["要继续吗？"].firstMatch.exists, "the card came up while the chat has the agent at work")
    }

    func testWaitingCallStillHasCard() throws {
        let app = launch([:])
        XCTAssertTrue(app.staticTexts["要继续吗？"].firstMatch.waitForExistence(timeout: 30), "the approval card didn't come up for a call still waiting")
        save("call-waiting-card")
    }
}
