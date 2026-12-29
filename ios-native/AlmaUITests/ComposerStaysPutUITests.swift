import XCTest

/// The composer's buttons stay put as a draft grows (X: @Alex540545947):
/// an agent's + on the left and send on the right, Alma's own
/// + and send, at an empty draft, one line, just past one line and four
/// lines. Only the field grows taller. With DESIGN_SHOTS_DIR each state is
/// written there as a PNG.
@MainActor
final class ComposerStaysPutUITests: XCTestCase {
    override func setUp() { continueAfterFailure = true }

    private var dir: String? { ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] }

    private func shot(_ name: String) {
        guard let dir else { return }
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? XCUIScreen.main.screenshot().pngRepresentation
            .write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func launch(_ env: [String: String]) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_NO_SAFE_MODE": "1"].merging(env) { $1 }
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        return app
    }

    /// Types the drafts in turn and checks every button against where it
    /// was with the field empty, once the keyboard is back where it was
    /// (see settle): not sideways, not up or down.
    private func check(_ app: XCUIApplication, _ name: String, input: XCUIElement,
                       buttons: [(String, XCUIElement)], drafts: [(String, String)]) {
        let keyboard = app.keyboards.firstMatch.frame
        _ = app.settle(keyboard: keyboard, buttons.map(\.1) + [input])
        let rest = buttons.map { ($0.0, $0.1.frame) }
        let restField = input.frame
        shot("\(name)-0-empty")
        var typed = ""
        for (i, (label, draft)) in drafts.enumerated() {
            input.typeText(String(draft.dropFirst(typed.count)))
            typed = draft
            XCTAssertTrue(app.settle(keyboard: keyboard, buttons.map(\.1) + [input]),
                          "\(name) \(label): the keyboard did not come back")
            shot("\(name)-\(i + 1)-\(label)")
            for ((button, frame), (_, element)) in zip(rest, buttons) {
                let now = element.frame
                XCTAssertEqual(now.minX, frame.minX, accuracy: 1, "\(name) \(label): \(button) moved sideways")
                XCTAssertEqual(now.maxY, frame.maxY, accuracy: 1, "\(name) \(label): \(button) moved up or down")
            }
        }
        XCTAssertGreaterThan(input.frame.height, restField.height + 40, "\(name): four lines did not make the field taller")
        input.empty(keeping: [])
    }

    func testAgentComposerStaysPut() {
        let app = launch(["ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_HERDR_OPEN": "p3"])
        let input = app.textViews.firstMatch
        XCTAssertTrue(input.waitForExistence(timeout: 30), "no agent composer")
        let attach = app.buttons["Attach"].firstMatch
        let model = app.buttons["agentPicker"].firstMatch
        XCTAssertTrue(attach.waitForExistence(timeout: 10), "no +")
        XCTAssertTrue(model.waitForExistence(timeout: 10), "no model button")
        input.tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5))
        input.empty(keeping: ["Message"])
        check(app, "agent", input: input, buttons: [("+", attach), ("model", model)], drafts: [
            ("one-line", "Run the tests"),
            ("past-one-line", "Run the unit tests again, then archive the app"),
            ("four-lines", "Run the unit tests again, then archive the app for TestFlight, and tell me which of them failed and why, one by one"),
        ])
    }

    func testChatComposerStaysPut() {
        // Alma's own conversation: the pill, + on the left, send on the right.
        let app = launch(["ALMA_DEV_SCREEN": "design", "ALMA_DEV_DESIGN_IDLE": "1", "ALMA_DEV_DESIGN_PERSONAL": "1"])
        let field = app.descendants(matching: .any).matching(identifier: "composerField").firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 30), "no composer field")
        let attach = app.buttons["Attach"].firstMatch
        let send = app.descendants(matching: .any).matching(identifier: "composerSend").firstMatch
        XCTAssertTrue(attach.waitForExistence(timeout: 10), "no +")
        XCTAssertTrue(send.exists, "no Send")
        field.tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5))
        let input = app.textViews.firstMatch.exists ? app.textViews.firstMatch : app.textFields.firstMatch
        input.empty(keeping: ["Message Astra", "Hold to talk"])
        check(app, "chat", input: input, buttons: [("+", attach), ("send", send)], drafts: [
            ("one-line", "Run the unit tests"),
            ("past-one-line", "Run the unit tests again, then archive"),
            ("four-lines", "Run the unit tests again, then archive the app for TestFlight, and tell me which of them failed and why"),
        ])
    }
}

extension XCUIApplication {
    /// XCUITest types through hardware key events, which fold the on-screen
    /// keyboard away for a moment and bring it back; the composer rides on
    /// the keyboard, so it moves with it. Waits for the keyboard to be back
    /// at `keyboard` and `elements` to stop moving; false if it never is.
    func settle(keyboard: CGRect, _ elements: [XCUIElement], timeout: TimeInterval = 10) -> Bool {
        let end = Date().addingTimeInterval(timeout)
        var last: [CGRect] = []
        while Date() < end {
            let now = elements.map(\.frame)
            if keyboards.firstMatch.exists, keyboards.firstMatch.frame == keyboard, now == last { return true }
            last = now
            usleep(300_000)
        }
        return false
    }
}

extension XCUIElement {
    /// Empties a text input unless it holds one of `placeholders`. A tap
    /// focuses it with the caret wherever it lands, so the caret is put
    /// after the last word first.
    func empty(keeping placeholders: Set<String>) {
        for _ in 0..<2 {
            guard let left = value as? String, !left.isEmpty, !placeholders.contains(left) else { return }
            coordinate(withNormalizedOffset: CGVector(dx: 0.8, dy: 0.92)).tap()
            typeText(String(repeating: XCUIKeyboardKey.delete.rawValue, count: left.count + 2))
        }
    }
}
