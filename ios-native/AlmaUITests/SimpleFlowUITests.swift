import XCTest

/// A walk through the simple interface against its stand-in computer
/// (DevSimpleSurface): the four tabs, the + menu, More, the drawer and a
/// chat. With DESIGN_SHOTS_DIR (pass it as TEST_RUNNER_DESIGN_SHOTS_DIR) each
/// stop is written there as a PNG, light and dark.
@MainActor
final class SimpleFlowUITests: XCTestCase {
    override func setUp() { continueAfterFailure = true }

    private var dir: String? { ProcessInfo.processInfo.environment["DESIGN_SHOTS_DIR"] }

    func testWalkLight() { walk("light") }
    func testWalkDark() { walk("dark") }

    private func launch(_ look: String, at place: String? = nil, largeText: Bool = false, sample: Bool = false, englishSystem: Bool = false) -> XCUIApplication {
        let app = XCUIApplication()
        app.launchArguments += ["-AppleLanguages", englishSystem ? "(en)" : "(zh-Hans)", "-AppleLocale", englishSystem ? "en_US" : "zh_CN", "-ui.simple.name", "九歌"]
        app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_SIMPLE": "1", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_APPEARANCE": look]
        if sample { app.launchEnvironment["ALMA_DEV_DICTATION_SAMPLE"] = "1" }
        if let place { app.launchEnvironment["ALMA_DEV_SIMPLE_AT"] = place }
        app.launchEnvironment["ALMA_DEV_SIMPLE_FILES"] = ProcessInfo.processInfo.environment["SIMPLE_FILES"]
        if largeText { app.launchArguments += ["-textSize", "xlarge"] }
        app.launch()
        return app
    }

    func testCloseToEdgeThenHoldMic() {
        let app = launch("dark", at: "drawer", sample: true)
        defer { app.terminate() }
        let star = app.buttons["simpleAlma"].firstMatch
        XCTAssertTrue(star.waitForExistence(timeout: 20))
        let start = app.coordinate(withNormalizedOffset: CGVector(dx: 0.965, dy: 0.56))
        let edge = app.coordinate(withNormalizedOffset: CGVector(dx: 0.01, dy: 0.56))
        start.press(forDuration: 0.1, thenDragTo: edge, withVelocity: .slow, thenHoldForDuration: 0.65)
        let mic = app.buttons["simpleMic"].firstMatch
        XCTAssertTrue(settles { mic.isHittable && !star.isHittable })
        shot("edge-closed")
        mic.press(forDuration: 2)
        let draft = app.textViews["composerField"].firstMatch
        XCTAssertTrue(settles { (draft.value as? String)?.contains("明天") == true })
        XCTAssertTrue(mic.exists)
        XCTAssertFalse(app.buttons["composerMic"].firstMatch.exists)
        shot("hold-mic-draft")
    }

    func testStarAndVoiceControls() {
        let app = launch("dark", sample: true)
        defer { app.terminate() }
        let mic = app.buttons["simpleMic"].firstMatch
        XCTAssertTrue(mic.waitForExistence(timeout: 25))
        mic.tap()
        let cancel = app.buttons["取消听写"].firstMatch
        XCTAssertTrue(cancel.waitForExistence(timeout: 5))
        XCTAssertTrue(app.buttons["使用这些文字"].firstMatch.exists)
        shot("dictate")
        cancel.tap()
        let voice = app.buttons["simpleSpeak"].firstMatch
        XCTAssertTrue(voice.waitForExistence(timeout: 5))
        voice.tap()
        XCTAssertTrue(cancel.waitForExistence(timeout: 5))
        XCTAssertTrue(app.buttons["发送"].firstMatch.exists)
        shot("speak")
        cancel.tap()
        app.buttons["simpleList"].firstMatch.tap()
        let star = app.buttons["simpleAlma"].firstMatch
        XCTAssertTrue(star.waitForExistence(timeout: 5))
        star.tap()
        XCTAssertTrue(app.descendants(matching: .any)["personal.tabSwitch"].firstMatch.waitForExistence(timeout: 8))
        XCTAssertTrue(mic.waitForExistence(timeout: 5))
        XCTAssertTrue(voice.exists)
        shot("personal")
        app.textViews["composerField"].firstMatch.tap()
        XCTAssertTrue(settles { app.buttons["composerModel"].firstMatch.isHittable })
        shot("personal-composer")
    }

    func testFocusedComposerLight() { focusAndChoose("light") }
    func testFocusedComposerDark() { focusAndChoose("dark") }

    private func focusAndChoose(_ look: String) {
        let app = launch(look)
        defer { app.terminate() }
        let field = app.textViews["composerField"].firstMatch
        let plus = app.buttons["simplePlus"].firstMatch
        let chip = app.buttons["composerModel"].firstMatch
        let keyboard = app.keyboards.firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 15))
        shot("home-\(look)")
        field.tap()
        guard keyboard.waitForExistence(timeout: 8), chip.waitForExistence(timeout: 5) else {
            shot("failed-keyboard-\(look)")
            return XCTFail("The keyboard and the model button should appear together")
        }
        XCTAssertFalse(app.buttons["simpleTab.projects"].firstMatch.isHittable)
        XCTAssertGreaterThanOrEqual(chip.frame.minX, plus.frame.maxX)
        XCTAssertLessThanOrEqual(chip.frame.maxX, app.buttons["simpleMic"].firstMatch.frame.minX + 1)
        shot("keyboard-\(look)")
        plus.tap()
        let menu = app.descendants(matching: .any)["simplePlusMenu"].firstMatch
        XCTAssertTrue(menu.waitForExistence(timeout: 3))
        shot("plus-keyboard-\(look)")
        XCTAssertTrue(keyboard.exists)
        XCTAssertLessThanOrEqual(menu.frame.maxY, keyboard.frame.minY + 2)
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.86, dy: 0.22)).tap()
        guard menu.waitForNonExistence(timeout: 3), chip.isHittable else { return XCTFail("Attachment menu took focus") }
        chip.tap()
        let active = app.buttons["simpleChoice.anthropic:claude-opus-5-6"].firstMatch
        guard active.waitForExistence(timeout: 5) else {
            shot("failed-model-\(look)")
            return XCTFail("Current model missing")
        }
        XCTAssertTrue(active.isSelected)
        shot("models-half-\(look)")
        let effort = app.buttons["modelEffort"].firstMatch
        let half = active.frame.minY
        let bar = app.navigationBars["模型"].firstMatch
        let handle = bar.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.05))
        handle.press(forDuration: 0.1, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.09)),
                     withVelocity: .fast, thenHoldForDuration: 0.1)
        XCTAssertTrue(settles { active.frame.minY < half - app.frame.height * 0.25 && effort.isHittable },
                      "The sheet should expand; first row was \(half), now \(active.frame.minY)")
        shot("models-full-\(look)")
        effort.tap()
        let slider = app.descendants(matching: .any)["effortSlider"].firstMatch
        XCTAssertTrue(slider.waitForExistence(timeout: 4))
        let high = slider.coordinate(withNormalizedOffset: CGVector(dx: 0.9, dy: 0.5))
        let low = slider.coordinate(withNormalizedOffset: CGVector(dx: 0.1, dy: 0.5))
        high.press(forDuration: 0.1, thenDragTo: low, withVelocity: .slow, thenHoldForDuration: 0.1)
        XCTAssertEqual(slider.value as? String, "低")
        shot("effort-\(look)")
        app.buttons["effortDone"].firstMatch.tap()
        XCTAssertTrue(slider.waitForNonExistence(timeout: 5))
        if !chip.isHittable { field.tap() }
        XCTAssertTrue(settles { chip.isHittable })
        XCTAssertTrue((chip.value as? String)?.contains("低") == true)
        chip.press(forDuration: 0.65)
        XCTAssertTrue(slider.waitForExistence(timeout: 4))
        app.buttons["effortDone"].firstMatch.tap()
    }

    /// The usual way to expand the sheet is a flick from a model row.
    /// Check the top of the sheet, since the list alone could have scrolled.
    func testFlickModelsFromMiddle() {
        let app = launch("light")
        defer { app.terminate() }
        let field = app.textViews["composerField"].firstMatch
        guard field.waitForExistence(timeout: 15) else { return XCTFail("No composer") }
        field.tap()
        let chip = app.buttons["composerModel"].firstMatch
        guard settles({ chip.isHittable }) else { return XCTFail("No model button") }
        chip.tap()
        let row = app.buttons["simpleChoice.openai:gpt-6.2"].firstMatch
        let bar = app.navigationBars["模型"].firstMatch
        guard settles({ row.isHittable && bar.exists }) else { return XCTFail("No model sheet") }
        shot("flick-before")
        let start = row.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5))
        let half = bar.frame.minY
        start.press(forDuration: 0.02, thenDragTo: start.withOffset(CGVector(dx: 0, dy: -200)),
                    withVelocity: .fast, thenHoldForDuration: 0)
        let more = app.buttons["simpleAllModels"].firstMatch
        XCTAssertTrue(settles { bar.frame.minY < half - app.frame.height * 0.25 && more.isHittable })
        shot("flick-after")
        bar.buttons.firstMatch.tap()
        XCTAssertTrue(bar.waitForNonExistence(timeout: 4))
        XCTAssertFalse(app.descendants(matching: .any)["simpleGreeting"].firstMatch.exists)
        shot("flick-closed")
    }

    func testLandscapeAttachments() {
        let app = launch("light")
        defer {
            app.terminate()
            XCUIDevice.shared.orientation = .portrait
        }
        let field = app.textViews["composerField"].firstMatch
        guard field.waitForExistence(timeout: 15) else { return XCTFail("No composer") }
        XCUIDevice.shared.orientation = .landscapeLeft
        XCTAssertTrue(settles { app.frame.width > app.frame.height && field.isHittable })
        field.tap()
        let keyboard = app.keyboards.firstMatch
        guard keyboard.waitForExistence(timeout: 8) else { return XCTFail("No keyboard") }
        let plus = app.buttons["simplePlus"].firstMatch
        XCTAssertTrue(settles { plus.isHittable && plus.frame.maxY <= keyboard.frame.minY })
        shot("landscape-input")
        plus.tap()
        let menu = app.descendants(matching: .any)["simplePlusMenu"].firstMatch
        guard menu.waitForExistence(timeout: 4) else { return XCTFail("No attachments") }
        shot("landscape-menu")
        let camera = menu.buttons["相机"].firstMatch
        let more = menu.buttons["更多"].firstMatch
        XCTAssertTrue(camera.isHittable)
        XCTAssertGreaterThanOrEqual(menu.frame.minY, 0)
        XCTAssertLessThanOrEqual(menu.frame.maxY, keyboard.frame.minY + 2)
        if !more.isHittable { menu.swipeUp() }
        XCTAssertTrue(more.isHittable)
        more.tap()
        XCTAssertTrue(app.buttons["simpleMore.permission"].firstMatch.waitForExistence(timeout: 5))
        XCTAssertFalse(app.buttons["simpleMore.model"].firstMatch.exists)
    }

    /// Use the existing design surface's local token stream. No network,
    /// speech output, or real computer is involved.
    func testSendInSimpleChat() {
        let app = launch("light", at: "stream")
        defer { app.terminate() }
        let field = app.textViews["composerField"].firstMatch
        let voice = app.buttons["simpleSpeak"].firstMatch
        let send = app.buttons["composerSend"].firstMatch
        guard field.waitForExistence(timeout: 15) else { return XCTFail("No composer") }
        field.tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 8))
        XCTAssertTrue(voice.isHittable)
        let words = "Why does the archive fail?"
        field.typeText(words)
        guard send.waitForExistence(timeout: 6), send.isHittable else { return XCTFail("No Send") }
        XCTAssertFalse(voice.exists)
        shot("stream-ready")
        send.tap()
        let user = app.descendants(matching: .any).matching(NSPredicate(
            format: "label CONTAINS %@ AND identifier != 'composerField'", words
        )).firstMatch
        XCTAssertTrue(user.waitForExistence(timeout: 6))
        let reply = app.descendants(matching: .any).matching(NSPredicate(
            format: "label CONTAINS 'the first symbol it needs'"
        )).firstMatch
        XCTAssertTrue(reply.waitForExistence(timeout: 12))
        XCTAssertTrue(app.buttons["simpleReplyRetry"].firstMatch.waitForExistence(timeout: 5))
        XCTAssertTrue(voice.waitForExistence(timeout: 5))
        shot("stream-complete")
        field.tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 6))
        field.typeText("What next?")
        XCTAssertTrue(settles { send.isHittable })
        XCTAssertEqual(app.state, .runningForeground)
        shot("stream-follow-up")
    }

    func testLargeDraftSurvivesTabChange() {
        let app = launch("light", largeText: true)
        defer { app.terminate() }
        let field = app.textViews["composerField"].firstMatch
        let plus = app.buttons["simplePlus"].firstMatch
        let send = app.buttons["composerSend"].firstMatch
        let chip = app.buttons["composerModel"].firstMatch
        guard field.waitForExistence(timeout: 15) else { return XCTFail("No composer") }
        field.tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 8))
        let before = field.frame.height
        let draft = "A quiet trail along the coast, with enough shade at midday and a good view of the sea."
        field.typeText(draft)
        guard send.waitForExistence(timeout: 5) else { return XCTFail("No Send") }
        XCTAssertTrue(settles { field.frame.height > before + 10 && chip.isHittable })
        XCTAssertLessThanOrEqual(plus.frame.maxX, chip.frame.minX + 1)
        XCTAssertLessThanOrEqual(chip.frame.maxX, send.frame.minX + 1)
        XCTAssertEqual(plus.frame.midY, send.frame.midY, accuracy: 2)
        shot("large-draft")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.50, dy: 0.20)).tap()
        let projects = app.buttons["simpleTab.projects"].firstMatch
        let chat = app.buttons["simpleTab.chat"].firstMatch
        XCTAssertTrue(settles { projects.isHittable })
        chat.press(forDuration: 0.08, thenDragTo: projects, withVelocity: .slow, thenHoldForDuration: 0.15)
        XCTAssertTrue(settles { projects.isSelected })
        chat.tap()
        XCTAssertTrue(settles { chat.isSelected && field.value as? String == draft })
        shot("large-returned")
    }

    func testMoreModels() {
        let app = launch("light")
        defer { app.terminate() }
        let field = app.textViews["composerField"].firstMatch
        guard field.waitForExistence(timeout: 15) else { return XCTFail("No composer") }
        XCTAssertFalse(app.buttons["simpleModel"].firstMatch.exists)
        XCTAssertTrue(app.buttons["simplePrivate"].firstMatch.exists)
        field.tap()
        let chip = app.buttons["composerModel"].firstMatch
        guard settles({ chip.isHittable }) else { return XCTFail("No model button in the composer") }
        chip.tap()
        let row = app.buttons["simpleChoice.openai:gpt-6.2"].firstMatch
        guard row.waitForExistence(timeout: 5) else { return XCTFail("No visible models") }
        let more = app.buttons["simpleAllModels"].firstMatch
        let firstY = row.frame.minY
        let start = row.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5))
        start.press(forDuration: 0.05, thenDragTo: start.withOffset(CGVector(dx: 0, dy: -288)),
                    withVelocity: .fast, thenHoldForDuration: 0.1)
        guard settles({ row.frame.minY < firstY - 120 && more.isHittable }) else {
            shot("failed-list-resize")
            return XCTFail("Dragging a model should open the whole list")
        }
        more.tap()
        let search = app.searchFields.firstMatch
        guard search.waitForExistence(timeout: 5) else {
            shot("failed-all-models")
            return XCTFail("Full picker must remain searchable")
        }
        search.tap()
        search.typeText("Local")
        let local = app.buttons["Local"].firstMatch
        guard local.waitForExistence(timeout: 4) else {
            shot("failed-model-search")
            return XCTFail("The fifth model was not searchable")
        }
        local.tap()
        guard search.waitForNonExistence(timeout: 4) else { return XCTFail("Picker should dismiss") }
        app.textViews["composerField"].firstMatch.tap()
        XCTAssertTrue(chip.waitForExistence(timeout: 5))
        XCTAssertEqual(chip.value as? String, "Local")
    }

    func testOnlyComposerOpensModelManagement() {
        let app = launch("dark", at: "chat", englishSystem: true)
        defer { app.terminate() }
        let field = app.textViews["composerField"].firstMatch
        guard field.waitForExistence(timeout: 20) else { return XCTFail("No chat") }
        app.buttons["simpleMore"].firstMatch.tap()
        XCTAssertTrue(app.buttons["重命名"].firstMatch.waitForExistence(timeout: 4))
        XCTAssertFalse(app.buttons["更换模型"].firstMatch.exists)
        XCTAssertFalse(app.buttons["切换模型"].firstMatch.exists)
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.3, dy: 0.58)).tap()
        field.tap()
        let chip = app.buttons["composerModel"].firstMatch
        guard settles({ chip.isHittable }) else { return XCTFail("Missing model chip") }
        chip.tap()
        let row = app.buttons["simpleChoice.openai:gpt-6.2"].firstMatch
        guard row.waitForExistence(timeout: 5) else { return XCTFail("Missing model list") }
        // Size the drag to the display. A swipe confined to a 72 pt row
        // can end below the native sheet's threshold for the large detent.
        let start = row.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5))
        let firstY = row.frame.minY
        start.press(forDuration: 0.04, thenDragTo: start.withOffset(CGVector(dx: 0, dy: -app.frame.height * 0.21)),
                    withVelocity: .fast, thenHoldForDuration: 0)
        let more = app.buttons["simpleAllModels"].firstMatch
        guard settles({ row.frame.minY < firstY - 90 && more.isHittable }) else {
            shot("missing-more-models")
            return XCTFail("Missing More models")
        }
        more.tap()
        let search = app.searchFields.firstMatch
        guard search.waitForExistence(timeout: 6) else { return XCTFail("Missing searchable picker") }
        let providers = app.buttons["composer.providers"].firstMatch
        let tool = app.buttons["settings.model.tool"].firstMatch
        let translation = app.buttons["settings.model.translation"].firstMatch
        // A compact phone has not materialized the last section yet.
        app.swipeUp()
        guard settles({ translation.isHittable && tool.isHittable && providers.isHittable }) else {
            shot("missing-provider-management")
            return XCTFail("Provider settings and both model rows must be reachable on the last screen")
        }
        XCTAssertFalse(search.frame.intersects(translation.frame), "Search field covers translation model")
        shot("composer-model-management")
        translation.tap()
        let translationBar = app.navigationBars["实时翻译"].firstMatch
        guard translationBar.waitForExistence(timeout: 5) else { return XCTFail("Translation model inaccessible") }
        translationBar.buttons.firstMatch.tap()
        XCTAssertTrue(settles { tool.isHittable })
        tool.tap()
        let toolBar = app.navigationBars["工具模型"].firstMatch
        guard toolBar.waitForExistence(timeout: 5) else { return XCTFail("Tool model inaccessible") }
        toolBar.buttons.firstMatch.tap()
        XCTAssertTrue(settles { providers.isHittable })
        providers.tap()
        XCTAssertTrue(app.navigationBars["模型提供商"].firstMatch.waitForExistence(timeout: 5))
        // The offline computer fixture has no provider endpoint.
        XCTAssertTrue(app.staticTexts["未找到请求的内容"].firstMatch.waitForExistence(timeout: 4))
        XCTAssertFalse(app.staticTexts["Not found"].firstMatch.exists)
        shot("composer-providers")
    }

    func testModelSwitchAndAttachmentDrag() {
        let app = launch("light")
        defer { app.terminate() }
        let field = app.textViews["composerField"].firstMatch
        let chip = app.buttons["composerModel"].firstMatch
        guard field.waitForExistence(timeout: 15) else { return XCTFail("No composer") }
        field.tap()
        guard chip.waitForExistence(timeout: 5) else { return XCTFail("No model button") }
        chip.tap()
        let other = app.buttons["simpleChoice.openai:gpt-6.2"].firstMatch
        guard other.waitForExistence(timeout: 4) else { return XCTFail("No second model") }
        other.tap()
        XCTAssertTrue(other.waitForNonExistence(timeout: 4))
        if !chip.isHittable { field.tap() }
        XCTAssertTrue(settles { (chip.value as? String)?.contains("GPT-6.2") == true })
        let plus = app.buttons["simplePlus"].firstMatch.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5))
        // The last row appears directly under the finger. A tiny wobble
        // during a long press should leave the menu open, not pick that row.
        let menu = app.descendants(matching: .any)["simplePlusMenu"].firstMatch
        plus.press(forDuration: 0.6, thenDragTo: plus.withOffset(CGVector(dx: 5, dy: -2)),
                   withVelocity: .slow, thenHoldForDuration: 0.15)
        guard menu.waitForExistence(timeout: 3), menu.buttons["更多"].firstMatch.isHittable else {
            shot("unexpected-attachment-pick")
            return XCTFail("A hold with no deliberate travel must only present the menu")
        }
        shot("held-attachments")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.86, dy: 0.22)).tap()
        guard menu.waitForNonExistence(timeout: 3) else { return XCTFail("Menu stayed up") }
        plus.press(forDuration: 0.6, thenDragTo: plus.withOffset(CGVector(dx: 78, dy: -3)), withVelocity: .slow, thenHoldForDuration: 0.15)
        XCTAssertTrue(app.buttons["simpleMore.permission"].firstMatch.waitForExistence(timeout: 5))
        XCTAssertFalse(app.buttons["simpleMore.model"].firstMatch.exists)
        shot("drag-more")
    }

    func testNewProjectLight() { projectForm("light") }
    func testNewProjectDark() { projectForm("dark") }

    private func projectForm(_ look: String) {
        let app = launch(look, at: "projects")
        defer { app.terminate() }
        let add = app.buttons["simpleNewProject"].firstMatch
        guard add.waitForExistence(timeout: 15) else { return XCTFail("No project button") }
        add.tap()
        let confirm = app.buttons["projectConfirm"].firstMatch
        guard confirm.waitForExistence(timeout: 5) else { return XCTFail("No confirmation") }
        XCTAssertFalse(confirm.isEnabled)
        shot("new-project-\(look)")
        let name = app.textFields["projectName"].firstMatch
        name.tap()
        name.typeText("Sketch")
        app.buttons["projectFolder"].firstMatch.tap()
        let pick = app.buttons["使用此文件夹"].firstMatch
        guard pick.waitForExistence(timeout: 5) else {
            shot("failed-folder-\(look)")
            return XCTFail("No folder picker")
        }
        pick.tap()
        XCTAssertTrue(settles { confirm.isEnabled })
        XCTAssertEqual(name.value as? String, "Sketch")
        shot("named-project-\(look)")
        confirm.tap()
        XCTAssertTrue(confirm.waitForNonExistence(timeout: 5))
        XCTAssertTrue(app.staticTexts["项目讨论"].firstMatch.waitForExistence(timeout: 5))
        XCTAssertTrue(app.staticTexts["Sketch"].firstMatch.exists)
        shot("opened-project-\(look)")
    }

    func testConversationsLight() { conversations("light") }
    func testConversationsDark() { conversations("dark") }

    private func conversations(_ look: String) {
        let app = launch(look, at: "chat")
        defer { app.terminate() }
        let end = app.buttons["simpleReplyRetry"].firstMatch
        guard end.waitForExistence(timeout: 15) else {
            shot("failed-chat-\(look)")
            return XCTFail("No reply")
        }
        XCTAssertTrue(app.buttons["simpleReplyShare"].firstMatch.exists)
        XCTAssertTrue(app.buttons["simpleReplyPlay"].firstMatch.exists)
        XCTAssertTrue(app.staticTexts["simpleReplyNotice"].firstMatch.exists)
        shot("chat-\(look)")
        let start = app.coordinate(withNormalizedOffset: CGVector(dx: 0.46, dy: 0.25))
        let lower = app.coordinate(withNormalizedOffset: CGVector(dx: 0.46, dy: 0.76))
        start.press(forDuration: 0.05, thenDragTo: lower)
        shot("chat-top-\(look)")
        let down = app.buttons["chatJumpToBottom"].firstMatch
        guard down.waitForExistence(timeout: 5) else { return XCTFail("Expected a jump button above the composer") }
        XCTAssertEqual(down.label, "滚动到底部")
        XCTAssertEqual(down.frame.midX, app.frame.midX, accuracy: 2)
        let activity = app.buttons["展开活动"].firstMatch
        XCTAssertTrue(activity.isHittable)
        activity.tap()
        let close = app.buttons["收起活动"].firstMatch
        XCTAssertTrue(close.waitForExistence(timeout: 5))
        close.tap()
        XCTAssertTrue(activity.waitForExistence(timeout: 5))
        down.tap()
        XCTAssertTrue(down.waitForNonExistence(timeout: 5))
        XCTAssertTrue(end.isHittable)
        let projects = app.buttons["simpleTab.projects"].firstMatch
        projects.tap()
        let first = app.staticTexts["Astra"].firstMatch
        guard first.waitForExistence(timeout: 6) else { return XCTFail("No project") }
        first.tap()
        openProjectDiscussions(app)
        let thread = app.buttons["simpleProjectChat.c5"].firstMatch
        guard thread.waitForExistence(timeout: 6) else {
            shot("failed-project-page-\(look)")
            return XCTFail("No project conversation")
        }
        thread.tap()
        XCTAssertTrue(end.waitForExistence(timeout: 8))
        shot("project-chat-\(look)")
        start.press(forDuration: 0.05, thenDragTo: lower)
        let fold = app.buttons["projectQuestionFold"].firstMatch
        guard fold.waitForExistence(timeout: 4), fold.isHittable else {
            shot("failed-fold-\(look)")
            return XCTFail("Long question did not fold")
        }
        shot("project-folded-\(look)")
        let projectActivity = app.buttons["展开活动"].firstMatch
        XCTAssertTrue(projectActivity.isHittable)
        projectActivity.tap()
        XCTAssertTrue(close.waitForExistence(timeout: 4))
        close.tap()
        XCTAssertTrue(settles { projectActivity.isHittable && fold.isHittable })
        let before = fold.frame.minY
        fold.tap()
        XCTAssertTrue(settles { fold.label == "收起" && fold.frame.minY > before + 18 })
        shot("project-expanded-\(look)")
        fold.tap()
        XCTAssertTrue(settles { fold.label == "显示更多" })
        XCTAssertTrue(projects.isSelected)
        let jump = app.buttons["chatJumpToBottom"].firstMatch
        if jump.waitForExistence(timeout: 3) {
            XCTAssertEqual(jump.frame.midX, app.frame.midX, accuracy: 2)
            jump.tap()
            XCTAssertTrue(jump.waitForNonExistence(timeout: 4))
            XCTAssertTrue(end.isHittable)
        }
    }

    func testDeviceMenu() {
        let app = launch("light", at: "code")
        defer { app.terminate() }
        let device = app.buttons["simpleCodeDevice"].firstMatch
        guard device.waitForExistence(timeout: 15) else { return XCTFail("No device selector") }
        device.tap()
        guard app.buttons["添加设备"].firstMatch.waitForExistence(timeout: 4) else {
            shot("failed-device")
            return XCTFail("No pairing action")
        }
        shot("code-device")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.45, dy: 0.74)).tap()
        XCTAssertTrue(settles { device.isHittable })
    }

    func testPartialPullAndSwipeAcrossRecents() {
        let app = launch("light")
        defer { app.terminate() }
        let list = app.buttons["simpleList"].firstMatch
        let compose = app.buttons["simpleCompose"].firstMatch
        guard list.waitForExistence(timeout: 20) else { return XCTFail("Missing drawer button") }
        func point(_ x: CGFloat) -> XCUICoordinate {
            app.coordinate(withNormalizedOffset: CGVector(dx: x, dy: 0.48))
        }
        point(0.08).press(forDuration: 0.08, thenDragTo: point(0.32), withVelocity: .slow, thenHoldForDuration: 0.35)
        XCTAssertTrue(settles { list.isHittable && !compose.isHittable })
        point(0.08).press(forDuration: 0.08, thenDragTo: point(0.84), withVelocity: .slow, thenHoldForDuration: 0.25)
        XCTAssertTrue(settles { compose.isHittable })
        XCTAssertTrue(app.staticTexts["最近对话"].firstMatch.exists)
        shot("drawer-open")
        point(0.78).press(forDuration: 0.08, thenDragTo: point(0.06), withVelocity: .slow, thenHoldForDuration: 0.25)
        XCTAssertTrue(settles { list.isHittable && !compose.isHittable })
    }

    func testRecentsAndSheetDismissal() {
        let app = launch("dark", at: "drawer", englishSystem: true)
        defer { app.terminate() }
        let more = app.buttons["simpleDrawer.showMore"].firstMatch
        let old = app.buttons["旅行行李清单核对"].firstMatch
        guard more.waitForExistence(timeout: 12) else { shot("missing-more"); return XCTFail("Missing history control") }
        XCTAssertFalse(old.exists)
        shot("recent-collapsed")
        if !more.isHittable { app.swipeUp() }
        more.tap()
        XCTAssertTrue(old.waitForExistence(timeout: 5))
        shot("recent-expanded")
        let gear = app.buttons["simpleSettings"].firstMatch
        let appearance = app.buttons["settings.appearance"].firstMatch
        for _ in 0..<2 {
            XCTAssertTrue(settles { gear.isHittable })
            gear.tap()
            XCTAssertTrue(appearance.waitForExistence(timeout: 6))
            let top = app.navigationBars["设置"].firstMatch
            XCTAssertTrue(top.waitForExistence(timeout: 3))
            let grip = top.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.4))
            grip.press(forDuration: 0.05, thenDragTo: grip.withOffset(CGVector(dx: 0, dy: 42)),
                       withVelocity: .slow, thenHoldForDuration: 0.3)
            XCTAssertTrue(settles { appearance.isHittable })
            grip.press(forDuration: 0.06, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.88)),
                       withVelocity: .fast, thenHoldForDuration: 0)
            XCTAssertTrue(settles { !top.exists && gear.isHittable })
        }
    }

    func testNewCodeContext() {
        let app = launch("dark", at: "code", englishSystem: true)
        defer { app.terminate() }
        let button = app.buttons["simpleComposerLook"].firstMatch
        guard button.waitForExistence(timeout: 12) else { shot("missing-code-bar"); return XCTFail("Missing bar") }
        button.tap()
        let label = app.descendants(matching: .any)["simpleTaskContext"].firstMatch
        XCTAssertTrue(label.waitForExistence(timeout: 6))
        XCTAssertTrue(app.buttons["simpleTaskDictate"].firstMatch.waitForExistence(timeout: 4))
        shot("task-compose")
    }

    func testCommandDetails() {
        let app = launch("dark", at: "commands", englishSystem: true)
        defer { app.terminate() }
        let runs = app.buttons.matching(identifier: "simpleSteps")
        guard runs.firstMatch.waitForExistence(timeout: 12) else { shot("commands-missing"); return XCTFail("Missing summary") }
        XCTAssertEqual(runs.count, 2)
        shot("commands")
        let step = app.buttons["simpleStep.0"].firstMatch, close = app.buttons["simpleStepsClose"].firstMatch
        for (i, name) in ["steps", "files"].enumerated() {
            let run = runs.element(boundBy: i)
            run.tap()
            guard step.waitForExistence(timeout: 4) else { shot("\(name)-missing"); return XCTFail("Missing \(name)") }
            shot(name)
            step.tap()
            let copy = app.buttons.matching(identifier: "simpleStepCopy")
            XCTAssertTrue(copy.firstMatch.waitForExistence(timeout: 4))
            XCTAssertEqual(copy.count, 2, "What went in, and what came back")
            copy.firstMatch.tap()
            shot("\(name)-open")
            app.buttons["simpleSheetStep.1"].firstMatch.tap()
            XCTAssertTrue(settles { copy.count > 2 })
            shot("\(name)-two-open")
            close.tap()
            XCTAssertTrue(close.waitForNonExistence(timeout: 5))
            XCTAssertTrue(step.exists, "The list stays open behind the sheet")
            run.tap()
            XCTAssertTrue(step.waitForNonExistence(timeout: 4))
        }
        let mid = app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.45))
        mid.press(forDuration: 0.05, thenDragTo: mid.withOffset(CGVector(dx: 0, dy: 120)), withVelocity: .slow, thenHoldForDuration: 0.4)
        let prev = app.buttons["simplePreviousMessage"].firstMatch
        shot("history")
        XCTAssertTrue(prev.waitForExistence(timeout: 4))
        if prev.isHittable {
            prev.tap()
            shot("previous")
        }
        mid.press(forDuration: 0.05, thenDragTo: mid.withOffset(CGVector(dx: 0, dy: -60)), withVelocity: .slow, thenHoldForDuration: 0.4)
        XCTAssertTrue(prev.waitForNonExistence(timeout: 3), "Only on the way back")
        XCTAssertTrue(app.buttons["chatJumpToBottom"].firstMatch.waitForExistence(timeout: 5))
        app.buttons["chatJumpToBottom"].firstMatch.tap()
        XCTAssertTrue(settles { !app.buttons["chatJumpToBottom"].firstMatch.exists })
    }

    func testCodeTaskUsesConversation() {
        let app = launch("dark", at: "code", englishSystem: true)
        defer { app.terminate() }
        let task = app.buttons.matching(NSPredicate(format: "identifier BEGINSWITH 'simpleTask.'")).firstMatch
        guard task.waitForExistence(timeout: 14) else { shot("code-list-error"); return XCTFail("Missing task") }
        shot("code-list")
        task.tap()
        XCTAssertTrue(settles { !task.isHittable })
        let tools = app.descendants(matching: .any)["agentComposerMic"].firstMatch
        XCTAssertTrue(tools.waitForExistence(timeout: 7))
        shot("task-chat")
        app.swipeDown()
        shot("task-history")
        let input = app.textViews.firstMatch
        guard input.waitForExistence(timeout: 4) else { return XCTFail("Missing composer field") }
        input.tap()
        shot("task-expanded")
        XCTAssertTrue(input.isHittable)
    }

    func testArchiveMenu() {
        let app = launch("light", at: "drawer", englishSystem: true)
        defer { app.terminate() }
        let filter = app.buttons["simpleFilter"].firstMatch
        XCTAssertTrue(filter.waitForExistence(timeout: 12))
        filter.tap()
        let item = app.buttons["批量归档"].firstMatch
        guard item.waitForExistence(timeout: 5) else { shot("archive-menu"); return XCTFail("Missing entry") }
        item.tap()
        let row = app.buttons["simpleArchive.c2"].firstMatch
        XCTAssertTrue(row.waitForExistence(timeout: 5))
        row.tap()
        XCTAssertTrue(settles { row.isSelected })
        shot("archive-picker")
    }

    func testStationaryDock() {
        let app = launch("dark", englishSystem: true)
        defer { app.terminate() }
        let field = app.textViews["composerField"].firstMatch
        guard field.waitForExistence(timeout: 15) else { return XCTFail("Missing field") }
        let mic = app.buttons["simpleSpeak"].firstMatch
        XCTAssertTrue(mic.waitForExistence(timeout: 5))
        let center = mic.frame.midY
        shot("dock-chat")
        let ids = ["chat", "projects", "code", "artifacts"]
        let tabs = ids.map { app.buttons["simpleTab.\($0)"].firstMatch }
        let points = tabs.map { $0.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5)) }
        points[0].press(forDuration: 0.07, thenDragTo: points[3], withVelocity: XCUIGestureVelocity(rawValue: 95), thenHoldForDuration: 0.55)
        for i in [3,2,1,0] {
            if i != 3 { tabs[i].tap() }
            XCTAssertTrue(settles { tabs[i].isSelected })
            let button = i == 0 ? mic : app.buttons[i == 1 ? "simpleNewProject" : "simpleComposerLook"].firstMatch
            XCTAssertTrue(button.waitForExistence(timeout: 5))
            shot("dock-\(i)")
            // The projects' button is not as tall as the field (56.5): it stands on the same line.
            if i == 1 { XCTAssertEqual(button.frame.maxY, center + 28.25, accuracy: 1.5) } else { XCTAssertEqual(button.frame.midY, center, accuracy: 1.5) }
        }
    }

    func testScrubMidpointsAndFastReversals() {
        let app = launch("dark", englishSystem: true)
        defer { app.terminate() }
        let tabs = ["chat", "projects", "code", "artifacts"].map { app.buttons["simpleTab.\($0)"].firstMatch }
        guard tabs[0].waitForExistence(timeout: 20) else { return XCTFail("No tab bar") }
        XCTAssertEqual(tabs.map(\.label), ["对话", "项目", "代码", "作品"])
        let points = tabs.map { $0.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5)) }
        let step = tabs[1].frame.midX - tabs[0].frame.midX
        for i in 0..<3 {
            let middle = points[i].withOffset(CGVector(dx: step * 0.5, dy: 0))
            points[i].press(forDuration: 0.06, thenDragTo: middle, withVelocity: XCUIGestureVelocity(rawValue: 70), thenHoldForDuration: 0.68)
            XCTAssertTrue(settles { tabs[i].isSelected })
            tabs[i + 1].tap()
        }
        for i in [0, 3, 0, 3] {
            points[3 - i].press(forDuration: 0.04, thenDragTo: points[i], withVelocity: .fast, thenHoldForDuration: 0)
            XCTAssertTrue(settles { tabs[i].isSelected })
        }
    }

    func testChineseQuoteMenu() {
        let app = launch("dark", at: "chat", englishSystem: true)
        defer { app.terminate() }
        guard app.buttons["simpleReplyRetry"].firstMatch.waitForExistence(timeout: 15) else {
            return XCTFail("No reply")
        }
        let question = app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", "想拍几张照片")).firstMatch
        guard question.waitForExistence(timeout: 5) else {
            shot("quote-chat")
            print(app.debugDescription)
            return XCTFail("Expected the fixture question")
        }
        question.press(forDuration: 0.85)
        let begin = app.buttons["引用…"].firstMatch
        guard begin.waitForExistence(timeout: 5) else {
            shot("quote-start")
            print(app.debugDescription)
            return XCTFail("Missing the quote menu item")
        }
        begin.tap()
        let copyAll = app.buttons["全部复制"].firstMatch
        XCTAssertTrue(copyAll.waitForExistence(timeout: 5))
        let text = app.textViews.firstMatch
        guard text.waitForExistence(timeout: 5) else { return XCTFail("No text to select") }
        text.coordinate(withNormalizedOffset: .zero).withOffset(CGVector(dx: 50, dy: 24)).doubleTap()
        let quote = app.descendants(matching: .any).matching(NSPredicate(format: "label == %@", "引用")).firstMatch
        guard quote.waitForExistence(timeout: 5) else {
            shot("quote-selection")
            print(app.debugDescription)
            return XCTFail("The selection menu should offer the translated quote action")
        }
        shot("quote-selection")
        XCTAssertTrue(app.buttons["引用所选内容"].firstMatch.isEnabled)
        quote.tap()
        XCTAssertTrue(copyAll.waitForNonExistence(timeout: 5))
        shot("quote-draft")
    }

    func testChineseSettingsAndRecentSelection() {
        let app = launch("dark", at: "chat", englishSystem: true)
        defer { app.terminate() }
        let list = app.buttons["simpleList"].firstMatch
        guard list.waitForExistence(timeout: 20) else { return XCTFail("No drawer") }
        list.tap()
        let current = app.buttons["周末去哪里徒步"].firstMatch
        let other = app.buttons["图标线宽检查"].firstMatch
        guard current.waitForExistence(timeout: 6) else {
            shot("missing-recent")
            return XCTFail("Current chat missing")
        }
        XCTAssertTrue(current.isSelected)
        XCTAssertFalse(other.isSelected)
        shot("selected-recent")
        other.tap()
        XCTAssertTrue(settles { list.isHittable })
        list.tap()
        XCTAssertTrue(settles { other.isSelected && !current.isSelected })
        shot("switched-recent")
        app.buttons["simpleSettings"].firstMatch.tap()
        let appearance = app.buttons["settings.appearance"].firstMatch
        guard appearance.waitForExistence(timeout: 6) else {
            shot("missing-appearance")
            return XCTFail("No Appearance page")
        }
        XCTAssertTrue(app.navigationBars["设置"].firstMatch.exists)
        XCTAssertTrue(appearance.label.contains("外观"))
        XCTAssertFalse(app.buttons["settings.providers"].firstMatch.exists)
        XCTAssertFalse(app.buttons["模型与提供商"].firstMatch.exists)
        shot("settings-english-system")
        appearance.tap()
        guard app.navigationBars["外观"].firstMatch.waitForExistence(timeout: 5) else {
            shot("wrong-appearance-title")
            return XCTFail("Appearance not in Chinese")
        }
        let theme = app.staticTexts["主题"].firstMatch
        guard theme.waitForExistence(timeout: 4) else {
            shot("no-theme")
            return XCTFail("Appearance content missing")
        }
        let initial = theme.frame.minY
        shot("appearance-top")
        let start = app.coordinate(withNormalizedOffset: CGVector(dx: 0.55, dy: 0.69))
        start.press(forDuration: 0.06, thenDragTo: start.withOffset(CGVector(dx: 0, dy: -180)),
                    withVelocity: .slow, thenHoldForDuration: 0.75)
        XCTAssertTrue(settles { abs(theme.frame.minY - initial) < 2 })
        shot("appearance-returned")
    }

    func testSettingsScrollingAndLocalization() {
        let app = launch("dark", at: "drawer", englishSystem: true)
        defer { app.terminate() }
        let open = app.buttons["simpleSettings"].firstMatch
        guard open.waitForExistence(timeout: 15) else { return XCTFail("Missing Settings button") }
        open.tap()
        let settings = app.navigationBars["设置"].firstMatch
        guard settings.waitForExistence(timeout: 5) else { return XCTFail("Missing settings title") }
        let profile = app.buttons["settings.profile"].firstMatch
        let forget = app.buttons["settings.forget"].firstMatch
        XCTAssertTrue(profile.isHittable)
        shot("settings-start")
        let swipe = app.coordinate(withNormalizedOffset: CGVector(dx: 0.57, dy: 0.73))
        swipe.press(forDuration: 0.05, thenDragTo: swipe.withOffset(CGVector(dx: 0, dy: -app.frame.height * 0.45)),
                    withVelocity: .slow, thenHoldForDuration: 0.4)
        XCTAssertTrue(settles { forget.isHittable })
        shot("settings-end")
        app.swipeDown()
        XCTAssertTrue(settles { profile.isHittable })
        let pages = ["设备", "连接方式", "外观", "功能与对话", "通知", "权限与隐私",
                     "扩展与插件", "终端与代码", "语音与听写", "实时翻译", "高级"]
        for (index, title) in pages.enumerated() {
            let row = app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", title)).firstMatch
            if !row.isHittable { app.swipeUp() }
            guard settles({ row.isHittable }) else {
                shot("missing-row-\(index)")
                return XCTFail("Missing row \(title)")
            }
            row.tap()
            let bar = app.navigationBars[title == "设备" ? "你的设备" : title].firstMatch
            guard bar.waitForExistence(timeout: 5) else {
                shot("wrong-title-\(index)")
                return XCTFail("Wrong page for \(title)")
            }
            shot("settings-page-\(index)")
            let start = app.coordinate(withNormalizedOffset: CGVector(dx: 0.38, dy: 0.67))
            start.press(forDuration: 0.04, thenDragTo: start.withOffset(CGVector(dx: 0, dy: -186)),
                        withVelocity: .slow, thenHoldForDuration: 0.3)
            if title == "外观" {
                XCTAssertTrue(settles { app.switches["settings.chatWaterOnly"].firstMatch.isHittable })
                shot("settings-appearance-end")
            }
            if title == "连接方式" {
                for key in ["不走 Tailscale", "只走 Tailscale"] {
                    XCTAssertTrue(app.buttons.matching(NSPredicate(format: "label BEGINSWITH %@", key)).firstMatch.exists)
                }
            }
            if title == "实时翻译" {
                XCTAssertFalse(app.buttons["settings.model.translation"].firstMatch.exists)
            }
            bar.buttons.firstMatch.tap()
            guard settings.waitForExistence(timeout: 5) else { return XCTFail("Cannot go back from \(title)") }
        }
    }

    func testCreationEdgesDark() { creationEdges("dark") }
    func testCreationEdgesLight() { creationEdges("light") }

    private func creationEdges(_ look: String) {
        let app = launch(look, at: "artifacts", englishSystem: true)
        defer { app.terminate() }
        guard app.buttons["simpleTab.artifacts"].firstMatch.waitForExistence(timeout: 20) else { return XCTFail("No Creations") }
        // Not the bar's, which shows once this one has gone by.
        let title = app.scrollViews.staticTexts["作品"].firstMatch
        XCTAssertTrue(title.waitForExistence(timeout: 6))
        XCTAssertTrue(app.buttons["simpleWork"].firstMatch.waitForExistence(timeout: 10))
        shot("creations-start-\(look)")
        let p = app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.74))
        p.press(forDuration: 0.08, thenDragTo: p.withOffset(CGVector(dx: 0, dy: -435)),
                withVelocity: .slow, thenHoldForDuration: 0.45)
        XCTAssertFalse(title.isHittable)
        shot("creations-scrolled-\(look)")
        let q = p.withOffset(CGVector(dx: 0, dy: -210))
        q.press(forDuration: 0.06, thenDragTo: q.withOffset(CGVector(dx: 0, dy: 88)),
                withVelocity: .slow, thenHoldForDuration: 0.35)
        shot("creations-return-\(look)")
    }

    func testContinuousNavigation() {
        let app = launch("light")
        defer { app.terminate() }
        let tabs = ["chat", "projects", "code", "artifacts"].map { app.buttons["simpleTab.\($0)"].firstMatch }
        guard tabs[0].waitForExistence(timeout: 15) else { return XCTFail("No tab bar") }
        for (from, to) in [(0, 3), (3, 1), (1, 2), (2, 0)] {
            tabs[from].press(forDuration: 0.09, thenDragTo: tabs[to], withVelocity: .slow, thenHoldForDuration: 0.25)
            XCTAssertTrue(settles { tabs[to].isSelected }, "After sliding from \(from) to \(to)")
        }
        tabs[1].press(forDuration: 0.65)
        let menu = app.descendants(matching: .any)["simplePlusMenu"].firstMatch
        guard menu.waitForExistence(timeout: 4) else { return XCTFail("No project shortcuts") }
        shot("recent-projects")
        let recent = menu.buttons["Astra"].firstMatch
        guard recent.exists else { return XCTFail("No recent project") }
        recent.tap()
        XCTAssertTrue(settles { tabs[1].isSelected })
        openProjectDiscussions(app)
        XCTAssertTrue(app.buttons["simpleProjectChat.c5"].firstMatch.waitForExistence(timeout: 4))
        tabs[1].press(forDuration: 0.05, thenDragTo: tabs[2], withVelocity: .fast, thenHoldForDuration: 0.1)
        XCTAssertTrue(settles { tabs[2].isSelected })
        tabs[1].tap()
        XCTAssertTrue(app.buttons["simpleProjectChat.c5"].firstMatch.waitForExistence(timeout: 4))
        tabs[1].tap()
        XCTAssertTrue(app.buttons["simpleNewProject"].firstMatch.waitForExistence(timeout: 4))
    }

    /// Lifting beside the card must not trigger the row at the same height.
    func testDragFromHeldTab() {
        let app = launch("light")
        defer { app.terminate() }
        let tab = app.buttons["simpleTab.projects"].firstMatch
        guard tab.waitForExistence(timeout: 15) else { return XCTFail("No projects tab") }
        let menu = app.descendants(matching: .any)["simplePlusMenu"].firstMatch
        let row = menu.buttons["Astra"].firstMatch
        tab.press(forDuration: 0.65)
        guard row.waitForExistence(timeout: 4) else { return XCTFail("No recent projects") }
        XCTAssertEqual(menu.frame.midX, tab.frame.midX, accuracy: 10)
        let center = CGPoint(x: row.frame.midX, y: row.frame.midY)
        let origin = app.coordinate(withNormalizedOffset: .zero)
        let start = tab.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5))
        func drag(to x: CGFloat) {
            let target = origin.withOffset(CGVector(dx: x, dy: center.y))
            start.press(forDuration: 0.65, thenDragTo: target, withVelocity: .slow, thenHoldForDuration: 0.2)
        }
        let outside = app.coordinate(withNormalizedOffset: CGVector(dx: 0.8, dy: 0.25))
        outside.tap()
        XCTAssertTrue(menu.waitForNonExistence(timeout: 3))
        XCTAssertFalse(tab.isSelected, "Holding a tab must not also tap it")
        drag(to: app.frame.width - 10)
        XCTAssertTrue(row.waitForExistence(timeout: 3))
        outside.tap()
        XCTAssertTrue(menu.waitForNonExistence(timeout: 3))
        XCTAssertFalse(tab.isSelected, "Dropping beside the menu must preserve the original tab")
        drag(to: center.x)
        openProjectDiscussions(app)
        XCTAssertTrue(app.buttons["simpleProjectChat.c5"].firstMatch.waitForExistence(timeout: 5))
        XCTAssertTrue(tab.isSelected)
    }

    func testClaudeVisualReviewDark() { claudeVisualReview("dark") }
    func testClaudeVisualReviewLight() { claudeVisualReview("light") }

    private func claudeVisualReview(_ look: String) {
        // 1. Scrub Code (opaque background + centered cutout </> + floating pill)
        do {
            let app = launch(look, at: "scrub:code")
            XCTAssertTrue(app.buttons["simpleTab.code"].firstMatch.waitForExistence(timeout: 20))
            shot("review-scrub-code-\(look)")
            app.terminate()
        }
        // 2. Scrub Chat (opaque background even on current tab!)
        do {
            let app = launch(look, at: "scrub:chat")
            XCTAssertTrue(app.buttons["simpleTab.chat"].firstMatch.waitForExistence(timeout: 20))
            shot("review-scrub-chat-\(look)")
            app.terminate()
        }
        // 3. Drawer top & scrolled bottom blur check + regular Astra wordmark
        do {
            let app = launch(look, at: "drawer")
            XCTAssertTrue(app.buttons["simpleSettings"].firstMatch.waitForExistence(timeout: 20))
            shot("review-drawer-top-\(look)")
            let start = app.coordinate(withNormalizedOffset: CGVector(dx: 0.42, dy: 0.70))
            let end = app.coordinate(withNormalizedOffset: CGVector(dx: 0.42, dy: 0.28))
            start.press(forDuration: 0.05, thenDragTo: end)
            shot("review-drawer-scrolled-\(look)")
            // Open Settings (matches screenshots 1 & 2)
            app.buttons["simpleSettings"].firstMatch.tap()
            XCTAssertTrue(app.buttons["settings.profile"].firstMatch.waitForExistence(timeout: 5))
            shot("review-settings-top-\(look)")
            let sStart = app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.78))
            let sEnd = app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.22))
            sStart.press(forDuration: 0.05, thenDragTo: sEnd)
            shot("review-settings-bottom-\(look)")
            app.terminate()
        }
        // 4. Code & Artifacts tabs (Chinese labels!)
        do {
            let app = launch(look, at: "code")
            XCTAssertTrue(app.buttons["simpleTab.code"].firstMatch.waitForExistence(timeout: 20))
            shot("review-code-\(look)")
            app.buttons["simpleTab.artifacts"].firstMatch.tap()
            sleep(1)
            shot("review-artifacts-\(look)")
            app.terminate()
        }
    }

    func testStepsUnfoldInPlaceAndOpenTheirSheet() {
        let app = launch("light", at: "worklog")
        let summary = app.buttons["simpleSteps"].firstMatch
        guard summary.waitForExistence(timeout: 15), settles({ summary.isHittable }) else {
            XCTFail("No settled steps in the fixture")
            return
        }
        summary.tap()
        let step = app.buttons["simpleStep.1"].firstMatch
        XCTAssertTrue(step.waitForExistence(timeout: 5))
        XCTAssertFalse(app.buttons["simpleStepCopy"].firstMatch.exists)
        XCTAssertTrue(settles { step.isHittable && step.frame.minY > summary.frame.maxY - 8 })
        shot("steps-unfolded")
        step.tap()
        XCTAssertTrue(app.buttons["simpleStepCopy"].firstMatch.waitForExistence(timeout: 5))
        shot("steps-sheet")
        app.buttons["simpleStepsClose"].firstMatch.tap()
        XCTAssertTrue(app.buttons["simpleSheetStep.1"].firstMatch.waitForNonExistence(timeout: 5))
        XCTAssertTrue(settles { step.isHittable })
        summary.tap()
        XCTAssertTrue(step.waitForNonExistence(timeout: 5))
    }

    private func openProjectDiscussions(_ app: XCUIApplication) {
        let discussions = app.buttons["simpleDiscussions"].firstMatch
        guard discussions.waitForExistence(timeout: 10) else { return XCTFail("Missing project discussions after resume") }
        discussions.tap()
    }

    func testProjectGoalBecomesEditableDraft() {
        let app = launch("light", at: "projects")
        defer { app.terminate() }
        let add = app.buttons["simpleNewProject"].firstMatch
        guard add.waitForExistence(timeout: 15) else { return XCTFail("Missing project creation") }
        add.tap()
        let goal = app.descendants(matching: .any)["simpleProjectGoal"].firstMatch
        guard goal.waitForExistence(timeout: 5) else { return XCTFail("Missing goal") }
        goal.tap()
        goal.typeText("画一张地图")
        app.buttons["projectFolder"].firstMatch.tap()
        let pick = app.buttons["使用此文件夹"].firstMatch
        guard pick.waitForExistence(timeout: 6) else { return XCTFail("Missing folder picker") }
        pick.tap()
        let confirm = app.buttons["projectConfirm"].firstMatch
        guard settles({ confirm.isEnabled }) else { return XCTFail("Folder name missing") }
        confirm.tap()
        let composer = app.textViews["composerField"].firstMatch
        guard composer.waitForExistence(timeout: 10) else { return XCTFail("Missing first conversation") }
        XCTAssertTrue(settles { composer.value as? String == "画一张地图" })
        composer.tap()
        composer.typeText("。")
        XCTAssertTrue(settles { composer.value as? String == "画一张地图。" })
        shot("project-goal-draft")
    }

    func testProjectDiscussionsAndSearch() {
        let app = launch("light", at: "projects")
        let project = app.staticTexts["Astra-site"].firstMatch
        XCTAssertTrue(project.waitForExistence(timeout: 15))
        project.tap()
        let list = app.buttons["simpleDiscussions"].firstMatch
        XCTAssertTrue(list.waitForExistence(timeout: 10))
        list.tap()
        let group = app.buttons["simpleGroup.todo"].firstMatch
        XCTAssertTrue(group.waitForExistence(timeout: 5))
        group.tap()
        app.buttons["simpleSearch"].firstMatch.tap()
        let field = app.textFields["simpleSearchField"].firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 5))
        field.typeText("首页")
        let result = app.buttons["simpleProjectChat.c3"].firstMatch
        XCTAssertTrue(result.waitForExistence(timeout: 5))
        XCTAssertTrue(result.label.contains("首页文案"))
        XCTAssertFalse(app.buttons["simpleProjectChat.c7"].firstMatch.exists)
        shot("project-search")
        app.buttons["simpleSearchClear"].firstMatch.tap()
        XCTAssertTrue(field.exists)
        app.buttons["simpleSearchClose"].firstMatch.tap()
        XCTAssertTrue(field.waitForNonExistence(timeout: 5))
        shot("project-folded-group")
        XCTAssertTrue(settles { !result.exists })
        XCTAssertTrue(app.buttons["simpleProjectChat.c7"].firstMatch.exists)
        group.tap()
        XCTAssertTrue(result.waitForExistence(timeout: 5))
        shot("project-chats")
    }

    func testCreationsOpenTheirSourceChat() {
        let app = launch("dark", at: "artifacts")
        let work = app.buttons["simpleWork"].firstMatch
        XCTAssertTrue(work.waitForExistence(timeout: 15))
        work.press(forDuration: 1)
        let chat = app.buttons["打开对话"].firstMatch
        XCTAssertTrue(chat.waitForExistence(timeout: 5))
        shot("creations-menu")
        chat.tap()
        XCTAssertTrue(settles { app.buttons["simpleTab.chat"].firstMatch.isSelected })
        XCTAssertTrue(app.textViews["composerField"].firstMatch.waitForExistence(timeout: 10))
    }

    func testChatFilesOpenTableAndSource() {
        let app = launch("light", at: "article")
        defer { app.terminate() }
        let files = app.buttons["simpleChatFiles"].firstMatch
        guard files.waitForExistence(timeout: 25) else { return XCTFail("Missing conversation files") }
        shot("files")
        files.tap()
        shot("file-list")
        guard app.navigationBars["文件"].firstMatch.waitForExistence(timeout: 8) else { return XCTFail("Missing file list") }
        // The same file is also visible in the conversation behind the sheet.
        let csv = app.buttons.matching(NSPredicate(format: "label == %@ AND identifier != %@", "行李清单.csv", "chat.file")).firstMatch
        for _ in 0..<4 where !csv.isHittable {
            let start = app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.88))
            start.press(forDuration: 0.05, thenDragTo: start.withOffset(CGVector(dx: 0, dy: -290)))
        }
        guard csv.isHittable else { return XCTFail("Missing CSV") }
        csv.tap()
        let source = app.buttons["显示源码"].firstMatch
        guard source.waitForExistence(timeout: 8) else {
            shot("failed-table")
            return XCTFail("CSV did not open as a table")
        }
        shot("table")
        source.tap()
        let rendered = app.buttons["显示渲染效果"].firstMatch
        XCTAssertTrue(rendered.waitForExistence(timeout: 4))
        rendered.tap()
        XCTAssertTrue(source.waitForExistence(timeout: 4))
    }

    func testArticleLight() { article("light") }
    func testArticleDark() { article("dark") }

    /// A reply with one of everything, and every kind of file under the next.
    private func article(_ look: String) {
        let app = launch(look, at: "article")
        defer { app.terminate() }
        let ipa = app.buttons["Astra-1.69-202612282248.ipa"].firstMatch
        XCTAssertTrue(ipa.waitForExistence(timeout: 25))
        sleep(3)
        shot("article-files-end-\(look)")
        let p = app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.22))
        for i in 1...7 {
            p.press(forDuration: 0.05, thenDragTo: p.withOffset(CGVector(dx: 0, dy: 520)), withVelocity: .slow, thenHoldForDuration: 0.3)
            sleep(1)
            shot("article-\(look)-\(i)")
        }
    }

    private func walk(_ look: String) {
        let app = launch(look)
        let tabs = ["chat", "projects", "code", "artifacts"].map { app.buttons["simpleTab.\($0)"].firstMatch }
        XCTAssertTrue(tabs[0].waitForExistence(timeout: 30))
        XCTAssertFalse(app.descendants(matching: .any)["simpleGreeting"].firstMatch.exists)
        noTitle(app)
        shot("1-home-\(look)")

        // The + menu reads from the top down, and a tap beside it puts it away.
        let plus = app.buttons["simplePlus"].firstMatch
        let menu = app.descendants(matching: .any)["simplePlusMenu"].firstMatch
        plus.tap()
        XCTAssertTrue(menu.waitForExistence(timeout: 5))
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.2)).tap()
        XCTAssertTrue(menu.waitForNonExistence(timeout: 5))
        plus.tap()
        let rows = ["相机", "照片", "文件", "插件", "更多"].map { menu.buttons[$0].firstMatch }
        XCTAssertTrue(rows[0].waitForExistence(timeout: 5))
        for (a, b) in zip(rows, rows.dropFirst()) { XCTAssertLessThan(a.frame.midY, b.frame.midY) }
        shot("2-plus-\(look)")
        rows[4].tap()
        XCTAssertTrue(app.buttons["simpleMore.permission"].firstMatch.waitForExistence(timeout: 5))
        XCTAssertFalse(app.buttons["simpleMore.model"].firstMatch.exists)
        shot("3-more-\(look)")
        app.navigationBars["更多"].buttons["关闭"].firstMatch.tap()

        for (i, name) in [(1, "projects"), (2, "code"), (3, "artifacts")] {
            tabs[i].tap()
            sleep(2)
            XCTAssertTrue(tabs[i].isSelected, name)
            noTitle(app)
            shot("\(i + 3)-\(name)-\(look)")
        }

        // A finger along the tabs turns the pages; held, a tab shows what
        // was last open in it.
        tabs[3].press(forDuration: 0.05, thenDragTo: tabs[1], withVelocity: .slow, thenHoldForDuration: 0.1)
        XCTAssertTrue(settles { tabs[1].isSelected })
        tabs[0].press(forDuration: 1)
        XCTAssertTrue(menu.waitForExistence(timeout: 5))
        shot("6b-held-\(look)")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.9, dy: 0.2)).tap()
        XCTAssertTrue(menu.waitForNonExistence(timeout: 5))

        // The drawer: a finger to the right anywhere on a page pulls it out,
        // and is no tap on the row it began on; a tap on the page beside it
        // puts it back.
        let compose = app.buttons["simpleCompose"].firstMatch
        let row = app.staticTexts["Astra-site"].firstMatch
        XCTAssertTrue(row.waitForExistence(timeout: 5))
        row.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.5))
            .press(forDuration: 0.05, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.9, dy: 0.45)))
        XCTAssertTrue(settles { compose.isHittable })
        shot("7-drawer-\(look)")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.95, dy: 0.5)).tap()
        XCTAssertTrue(settles { !compose.isHittable && tabs[1].isHittable })
        XCTAssertTrue(app.buttons["simpleNewProject"].firstMatch.isHittable, "a row was opened")
        tabs[0].tap()
        app.buttons["simpleList"].firstMatch.tap()
        XCTAssertTrue(settles { compose.isHittable })
        app.buttons["图标线宽检查"].firstMatch.tap()

        // A chat keeps the tabs.
        let field = app.textViews["composerField"].firstMatch
        XCTAssertTrue(field.waitForExistence(timeout: 10))
        sleep(1)
        XCTAssertTrue(tabs[1].isHittable)
        shot("8-chat-\(look)")
        // From the middle of the chat too.
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.3, dy: 0.45))
            .press(forDuration: 0.05, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.9, dy: 0.45)))
        XCTAssertTrue(settles { compose.isHittable })
        app.buttons["simpleSettings"].firstMatch.tap()
        XCTAssertTrue(app.buttons["settings.profile"].firstMatch.waitForExistence(timeout: 5))
        XCTAssertFalse(app.buttons["settings.all"].firstMatch.exists)
        shot("8b-settings-\(look)")
        app.buttons["settings.profile"].firstMatch.tap()
        XCTAssertTrue(app.textFields["settings.name"].firstMatch.waitForExistence(timeout: 5))
        app.navigationBars.buttons.firstMatch.tap()
        app.navigationBars["设置"].buttons["关闭"].firstMatch.tap()
        XCTAssertTrue(settles { compose.isHittable })
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.95, dy: 0.5)).tap()
        XCTAssertTrue(settles { !compose.isHittable })

        app.buttons["simpleNewChat"].firstMatch.tap()
        XCTAssertTrue(tabs[1].waitForExistence(timeout: 5))
        field.tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5))
        sleep(1)
        shot("9-keyboard-\(look)")
        // The first word leaves the bar as tall as it was.
        XCTAssertTrue(app.keyboards.firstMatch.waitForExistence(timeout: 5))
        var still = plus.frame
        XCTAssertTrue(settles {
            usleep(500_000)
            let was = still
            still = plus.frame
            return abs(still.midY - was.midY) < 0.6
        })
        field.typeText("帮我看看")
        // `typeText` sends the keyboard away for a second and a half.
        sleep(2)
        XCTAssertTrue(settles { abs(plus.frame.midY - still.midY) < 0.6 }, "\(still) \(plus.frame)")
        XCTAssertTrue(app.buttons["simpleMic"].firstMatch.isHittable)
        XCTAssertFalse(app.buttons["composerMic"].firstMatch.exists)
        shot("10-typed-\(look)")

        // Searching: the field rests on the keyboard.
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.3)).tap()
        XCTAssertTrue(settles { tabs[3].isHittable })
        tabs[3].tap()
        app.buttons["simpleSearch"].firstMatch.tap()
        XCTAssertTrue(app.textFields["simpleSearchField"].firstMatch.waitForExistence(timeout: 5))
        sleep(1)
        shot("11-search-\(look)")
        app.terminate()
    }

    /// What five trips of the drawer cost, to compare one build with another.
    func testDrawerCost() {
        let app = launch("dark")
        let list = app.buttons["simpleList"].firstMatch, compose = app.buttons["simpleCompose"].firstMatch
        XCTAssertTrue(list.waitForExistence(timeout: 30))
        sleep(3)
        measure(metrics: [XCTCPUMetric(application: app)]) {
            for _ in 0..<5 {
                list.tap()
                _ = settles { compose.isHittable }
                app.coordinate(withNormalizedOffset: CGVector(dx: 0.95, dy: 0.5)).tap()
                _ = settles { !compose.isHittable }
            }
        }
    }

    /// Every tab's own page names itself on the page, never in the bar too:
    /// the bar's name has its place there, unseen until the page's has gone by.
    private func noTitle(_ app: XCUIApplication) {
        XCTAssertEqual(app.navigationBars.staticTexts.allElementsBoundByIndex.filter { $0.exists && !$0.label.isEmpty && $0.isHittable && $0.frame.width > 2 && isDrawn($0) }.map { $0.label }, [])
    }

    /// Whether anything stands out from the ground where the element is.
    private func isDrawn(_ element: XCUIElement) -> Bool {
        guard let image = element.screenshot().image.cgImage else { return true }
        var grey = [UInt8](repeating: 0, count: image.width * image.height)
        let drawn = grey.withUnsafeMutableBytes { bytes in
            CGContext(data: bytes.baseAddress, width: image.width, height: image.height, bitsPerComponent: 8, bytesPerRow: image.width,
                      space: CGColorSpaceCreateDeviceGray(), bitmapInfo: CGImageAlphaInfo.none.rawValue)?
                .draw(image, in: CGRect(x: 0, y: 0, width: image.width, height: image.height)) != nil
        }
        return !drawn || Int(grey.max() ?? 0) - Int(grey.min() ?? 0) > 24
    }

    /// The page comes to be so within a few seconds.
    private func settles(_ so: () -> Bool) -> Bool {
        let end = Date().addingTimeInterval(5)
        while !so() {
            if Date() > end { return false }
            usleep(200_000)
        }
        return true
    }

    private func shot(_ name: String) {
        guard let dir else { return }
        usleep(700_000)
        let url = URL(fileURLWithPath: dir).appendingPathComponent("\(name).png")
        try? FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        XCTAssertNoThrow(try XCUIScreen.main.screenshot().pngRepresentation.write(to: url))
    }
}
