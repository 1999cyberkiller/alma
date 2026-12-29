import XCTest

/// A multiple-choice question's "Type something" row being written in: the
/// card keeps only the question and that row, so the keyboard covers
/// nothing, and the keyboard can be let go (its button on the row, a swipe
/// down on the card) to bring the choices and Submit back, the words kept.
final class HerdrAskTypeKeyboardUITests: XCTestCase {
    private static let screen = """
     ←  ☐ Pages  ✔ Submit  →

    Which pages should list sponsors?

    ❯ 1. [ ] Home
         $2000/mo, it is 8th in line
      2. [✔] In-app
         $1000/mo, 20 ahead, it is 21st
      3. [✔] README
         $800/mo (with other seats $600), 11 ahead, it is 12th
      4. [ ] Plugins page
         $1000/mo, plugin products only, 5 open seats
      5. [ ] Type something
         Submit

    Enter to select · Tab/Arrow keys to navigate · Esc to cancel
    """

    private func save(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func button(_ app: XCUIApplication, _ predicate: String) -> XCUIElement {
        app.buttons.matching(NSPredicate(format: predicate)).firstMatch
    }

    func testKeyboardLetsGo() throws {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_HERDR_OPEN": "p1",
                                 "ALMA_DEV_HERDR_SCREEN": Self.screen]
        app.launch()
        let type = button(app, "label CONTAINS 'Type something' OR label CONTAINS '输入内容'")
        XCTAssertTrue(type.waitForExistence(timeout: 30), "the question isn't shown")
        let home = button(app, "label CONTAINS 'Home'")
        let submit = button(app, "label == '提交'")
        XCTAssertTrue(submit.exists, "no Submit")
        save("type-1-choices")

        type.tap()
        let field = app.descendants(matching: .any).matching(identifier: "prompt-draft").firstMatch
        if !field.waitForExistence(timeout: 5) { print("TREE\n" + app.debugDescription) }
        XCTAssertTrue(field.exists, "the row didn't take words")
        let hide = button(app, "label IN {'Hide Keyboard', '隐藏键盘'}")
        XCTAssertTrue(hide.waitForExistence(timeout: 3) && hide.isHittable, "no way to let the keyboard go")
        XCTAssertFalse(home.exists, "the other choices stayed under the keyboard")
        field.typeText("Footer")
        save("type-2-writing")

        hide.tap()
        XCTAssertTrue(submit.waitForExistence(timeout: 3) && submit.isHittable, "Submit didn't come back")
        XCTAssertTrue(home.exists, "the choices didn't come back")
        XCTAssertFalse(field.exists, "the row is still being written in")
        XCTAssertEqual(app.keyboards.count, 0, "the keyboard stayed")
        save("type-3-let-go")

        // Back in: what was written is still there; a swipe down lets go too.
        type.tap()
        XCTAssertTrue(field.waitForExistence(timeout: 5))
        XCTAssertEqual(field.value as? String, "Footer", "the words were lost")
        let card = app.staticTexts["Which pages should list sponsors?"].firstMatch
        card.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5))
            .press(forDuration: 0.05, thenDragTo: card.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 4)))
        XCTAssertTrue(submit.waitForExistence(timeout: 3) && submit.isHittable, "a swipe down didn't let the keyboard go")
        save("type-4-swiped")
    }
}
