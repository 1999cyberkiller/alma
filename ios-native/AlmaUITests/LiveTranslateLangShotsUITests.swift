import XCTest

/// Live translation's languages, against the stand-in Mac forwarding to a
/// real Alma (TRANSLATE_URL): a reply mixing English and Chinese blocks,
/// English → Japanese, the same language on both sides (off), and Settings
/// saying the model in use. PNGs to DESIGN_SHOTS_DIR; skipped without them.
final class LiveTranslateLangShotsUITests: XCTestCase {
    override func setUp() { continueAfterFailure = true }

    private var env: [String: String] { ProcessInfo.processInfo.environment }

    private func shot(_ name: String) {
        guard let dir = env["DESIGN_SHOTS_DIR"] else { return }
        let png = XCUIScreen.main.screenshot().pngRepresentation
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        try? png.write(to: URL(fileURLWithPath: dir).appendingPathComponent("\(name).png"))
    }

    private func launch(source: String, target: String, settings: Bool = false, mode: String = "bilingual") throws -> XCUIApplication {
        try XCTSkipIf(env["DESIGN_SHOTS_DIR"] == nil || env["TRANSLATE_URL"] == nil, "no DESIGN_SHOTS_DIR / TRANSLATE_URL")
        let app = XCUIApplication()
        app.launchArguments = ["-liveTranslation.mode", mode, "-liveTranslation.source", source, "-liveTranslation.target", target,
                               "-AppleLanguages", "(zh-Hans)", "-AppleLocale", "zh_CN"]
        var e = ["ALMA_DEV_SCREEN": "herdr", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_HERDR_OPEN": "p4",
                 "ALMA_DEV_HERDR_MIXED": "1", "ALMA_DEV_TRANSLATE_URL": env["TRANSLATE_URL"]!]
        if settings { e["ALMA_DEV_HERDR_SETTINGS"] = "1" }
        app.launchEnvironment = e
        app.launch()
        return app
    }

    private func label(_ app: XCUIApplication, _ pattern: String) -> XCUIElement {
        app.staticTexts.containing(NSPredicate(format: "label MATCHES %@", pattern)).firstMatch
    }

    private func scrollToBottom(_ app: XCUIApplication) {
        let end = app.staticTexts.containing(NSPredicate(format: "label CONTAINS 'no longer jumps'")).firstMatch
        for _ in 0..<6 where !(end.exists && end.isHittable) { app.swipeUp() }
    }

    /// auto → 简体中文: the English blocks get Chinese under them, the
    /// Chinese blocks nothing (no blank line either).
    func testMixedAutoToChinese() throws {
        XCUIDevice.shared.appearance = .light
        let app = try launch(source: "auto", target: "zh-Hans")
        XCTAssertTrue(app.staticTexts.containing(NSPredicate(format: "label CONTAINS 'I traced the flicker'")).firstMatch.waitForExistence(timeout: 30))
        sleep(5)
        scrollToBottom(app)
        // "All 48 tests pass now…" in Chinese: only the translation has both.
        XCTAssertTrue(label(app, "(?s).*48.*[\\u4e00-\\u9fff].*|(?s).*[\\u4e00-\\u9fff].*48.*").waitForExistence(timeout: 45), "the English got no Chinese")
        sleep(2)
        shot("ios-lt-mixed-auto-zh")
        app.terminate()
    }

    /// English → 日本語: the English blocks in Japanese; the Chinese ones
    /// are not English, so they stay as they are.
    func testEnglishToJapanese() throws {
        XCUIDevice.shared.appearance = .dark
        let app = try launch(source: "en", target: "ja")
        XCTAssertTrue(label(app, "(?s).*[\\u3040-\\u30ff].*").waitForExistence(timeout: 45), "no Japanese showed")
        sleep(3)
        scrollToBottom(app)
        sleep(1)
        shot("ios-lt-en-ja")
        app.terminate()
    }

    /// 简体中文 → 简体中文: off, and Settings says why.
    func testSameLanguageIsOff() throws {
        XCUIDevice.shared.appearance = .light
        let app = try launch(source: "zh-Hans", target: "zh-Hans", settings: true)
        let same = app.staticTexts["settings.liveTranslate.same"]
        for _ in 0..<8 where !same.exists { app.swipeUp() }
        XCTAssertTrue(same.waitForExistence(timeout: 10), "no same-language note")
        XCTAssertTrue(same.label.contains("不会翻译"), same.label)
        sleep(1)
        shot("ios-lt-settings-same")
        app.terminate()
    }

    /// Translation languages stay in Settings. Only the composer chooses models.
    func testSettingsModel() throws {
        XCUIDevice.shared.appearance = .dark
        let app = try launch(source: "auto", target: "zh-Hans", settings: true)
        defer { app.terminate() }
        let target = app.descendants(matching: .any)["settings.liveTranslate.target"].firstMatch
        for _ in 0..<8 where !target.isHittable { app.swipeUp() }
        XCTAssertTrue(target.waitForExistence(timeout: 8))
        XCTAssertTrue(app.descendants(matching: .any)["settings.liveTranslate.source"].firstMatch.exists)
        XCTAssertFalse(app.descendants(matching: .any)["settings.model.translation"].firstMatch.exists)
        XCTAssertFalse(app.staticTexts["settings.liveTranslate.same"].exists)
        shot("ios-lt-settings-languages")
    }
}
