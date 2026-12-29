import XCTest

/// Claude Code in a new folder asks to trust it before it has a session:
/// the chat is empty, the choices still show as buttons with Cancel, and
/// the keyboard the composer raised goes with a tap on the empty chat.
final class HerdrTrustPromptUITests: XCTestCase {
    func testTrustPrompt() throws {
        let env = ProcessInfo.processInfo.environment
        let dir = env["DESIGN_SHOTS_DIR"]
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_HERDR_OPEN": "p1", "ALMA_DEV_HERDR_APPROVAL": "trust"]
        app.launch()
        let save = { (name: String) in
            guard let dir else { return }
            try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
            try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name)\(env["DESIGN_SHOTS_SUFFIX"] ?? "").png"))
        }
        let yes = app.buttons.matching(NSPredicate(format: "label CONTAINS '是，我信任这个文件夹'")).firstMatch
        XCTAssertTrue(yes.waitForExistence(timeout: 30), "the trust choices aren't shown")
        XCTAssertTrue(app.buttons.matching(NSPredicate(format: "label CONTAINS '否，退出'")).firstMatch.exists)
        XCTAssertTrue(app.staticTexts["访问工作区"].exists)
        XCTAssertTrue(app.buttons.matching(NSPredicate(format: "label IN {'Cancel', '取消'}")).firstMatch.exists, "no Cancel")
        sleep(1)
        save("trust-1")

        // The composer raises the keyboard; a tap on the empty chat puts it away.
        let field = app.textViews.firstMatch.exists ? app.textViews.firstMatch : app.textFields.firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 5))
        // After the keyboard opens, its controls can precede the app's buttons.
        let headerBottom = app.buttons.firstMatch.frame.maxY
        XCTAssertGreaterThan(headerBottom, 0)
        XCTAssertLessThan(headerBottom, app.frame.height * 0.24)
        field.tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5), "no keyboard")
        save("trust-2-keyboard")
        let empty = app.staticTexts.matching(NSPredicate(format: "label IN {'No conversation yet', '还没有对话'}")).firstMatch
        XCTAssertTrue(empty.exists)
        let question = app.staticTexts["访问工作区"].firstMatch
        XCTAssertGreaterThan(question.frame.minY, headerBottom - 1)
        if empty.isHittable && empty.frame.maxY < question.frame.minY - 12 {
            empty.tap()
        } else {
            // On a small phone the prompt covers the empty transcript.
            XCTAssertTrue(question.isHittable)
            question.tap()
        }
        XCTAssertTrue(app.keyboards.firstMatch.waitForNonExistence(timeout: 5), "the keyboard stayed up")
        save("trust-3-dismissed")

        // A choice goes at once.
        yes.tap()
        XCTAssertTrue(yes.waitForNonExistence(timeout: 5), "the choice stayed")
    }
}
