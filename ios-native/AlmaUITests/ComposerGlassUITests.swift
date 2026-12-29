import XCTest

/// Alma's own composer as three pieces of glass (iOS 26.1+): +, the field
/// and send (a conversation's is the tools card instead). A press on the field swells its glass into its neighbours, as
/// WeChat's does; the press must still be what it was: a tap focuses, a
/// hold talks, and long words keep the pieces where they are. With DESIGN_SHOTS_DIR
/// the states are written there to look over.
@MainActor
final class ComposerGlassUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private var dir: String? { ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] }

    private func shot(_ name: String) {
        guard let dir else { return }
        try? XCUIScreen.main.screenshot().pngRepresentation
            .write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func launch(_ env: [String: String] = [:]) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "design", "ALMA_DEV_NO_SAFE_MODE": "1",
                                 "ALMA_DEV_DESIGN_IDLE": "1", "ALMA_DEV_DESIGN_PERSONAL": "1"].merging(env) { $1 }
        app.launchArguments += ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
        app.launch()
        return app
    }

    private func pieces(_ app: XCUIApplication) -> (field: XCUIElement, send: XCUIElement) {
        let field = app.descendants(matching: .any).matching(identifier: "composerField").firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 30), "no composer field")
        let send = app.descendants(matching: .any).matching(identifier: "composerSend").firstMatch
        XCTAssertTrue(send.waitForExistence(timeout: 5), "no Send")
        return (field, send)
    }

    /// A tap on the resting field (the glass swells and parts under it)
    /// still focuses it.
    func testTapFocuses() {
        let app = launch()
        let (field, _) = pieces(app)
        sleep(1)
        shot("glass-rest")
        // A finger's tap: down long enough to see (under the 250ms hold).
        field.press(forDuration: 0.18)
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5), "a tap on the field did not focus it")
        shot("glass-focused")
    }

    /// Long words keep the pieces: the field grows taller between + and
    /// send, which stay where they were (X: @Alex540545947).
    func testLongWordsKeepThePieces() {
        let app = launch()
        let (field, _) = pieces(app)
        field.tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5))
        let input = app.textViews.firstMatch.exists ? app.textViews.firstMatch : app.textFields.firstMatch
        // A draft left by an earlier run stays in the design chat.
        input.empty(keeping: ["Message Astra", "Hold to talk"])
        let keyboard = app.keyboards.firstMatch.frame
        input.typeText("Run the unit tests")
        _ = app.settle(keyboard: keyboard, [field, input])
        shot("glass-typed")
        let one = pieces(app)
        let oneSend = one.send.frame
        let oneHeight = input.frame.height
        XCTAssertGreaterThan(one.send.frame.minX, one.field.frame.maxX - 1, "short words wrapped")
        input.typeText(" again, then archive the app for TestFlight and tell me what failed")
        _ = app.settle(keyboard: keyboard, [field, input])
        shot("glass-long")
        let two = pieces(app)
        XCTAssertGreaterThan(input.frame.height, oneHeight + 10, "long words stayed on one line")
        XCTAssertGreaterThan(two.send.frame.minX, two.field.frame.maxX - 1, "send left the field's side")
        XCTAssertEqual(two.send.frame.minX, oneSend.minX, accuracy: 1, "send moved sideways")
        XCTAssertEqual(two.send.frame.maxY, oneSend.maxY, accuracy: 1, "send moved up or down")
        // Leave no draft behind for the next run.
        input.empty(keeping: [])
    }
}
