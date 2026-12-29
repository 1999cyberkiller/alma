import XCTest

/// Background agents asking in turn: the same "Do you want to proceed?"
/// with the same Yes / No, each about its own command, the pane blocked
/// throughout. Every card takes its tap; the card that came back held the
/// answer before and let no tap through, however many (12-13).
final class HerdrAskQueueUITests: XCTestCase {
    private func save(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func text(_ app: XCUIApplication, _ s: String) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS %@", s)).firstMatch
    }

    func testEachInLineTakesItsTap() throws {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_HERDR_OPEN": "p1",
                                 "ALMA_DEV_HERDR_APPROVAL": "queue"]
        app.launch()
        let yes = app.buttons.matching(NSPredicate(format: "label ENDSWITH '是'")).firstMatch
        for i in 1...4 {
            XCTAssertTrue(text(app, "check-\(i)/README").waitForExistence(timeout: i == 1 ? 30 : 10), "question \(i) isn't shown")
            XCTAssertTrue(yes.waitForExistence(timeout: 5), "no Yes on question \(i)")
            save("queue-\(i)")
            // The card's entrance is done before a thumb gets to it.
            Thread.sleep(forTimeInterval: 0.4)
            yes.tap()
            if i < 4 {
                XCTAssertTrue(text(app, "check-\(i + 1)/README").waitForExistence(timeout: 10), "Yes on question \(i) didn't go")
            }
        }
        XCTAssertTrue(app.buttons.matching(NSPredicate(format: "label ENDSWITH '是'")).firstMatch.waitForNonExistence(timeout: 10),
                      "the last question stayed")
        save("queue-done")
    }
}
