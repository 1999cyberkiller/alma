import XCTest
@testable import Alma

final class WidgetRouteTests: XCTestCase {
    func testWidgetActionURLRoundTrip() {
        for action in AlmaWidgetAction.allCases {
            XCTAssertEqual(AlmaWidgetAction.parse(action.url), action, "failed round-trip for \(action)")
        }
        XCTAssertEqual(AlmaWidgetAction.newChat.url.absoluteString, "astra-app://widget/new-chat")
        XCTAssertEqual(AlmaWidgetAction.personalChat.url.absoluteString, "astra-app://widget/personal")
        XCTAssertEqual(AlmaWidgetAction.voiceChat.url.absoluteString, "astra-app://widget/voice")
        XCTAssertEqual(AlmaWidgetAction.agents.url.absoluteString, "astra-app://widget/agents")
    }

    func testWidgetActionParseNormalizesCaseAndTrailingSlash() throws {
        let upper = try XCTUnwrap(URL(string: "ASTRA-APP://WIDGET/New-Chat/"))
        XCTAssertEqual(AlmaWidgetAction.parse(upper), .newChat)

        let query = try XCTUnwrap(URL(string: "astra-app://widget/voice?source=lock"))
        XCTAssertEqual(AlmaWidgetAction.parse(query), .voiceChat)
    }

    func testWidgetActionParseRejectsInvalidURLs() throws {
        let invalid = [
            "https://example.com/widget/new-chat",
            "alma://widget/new-chat",
            "astra-app://thread/new-chat",
            "astra-app://widget",
            "astra-app://widget/",
            "astra-app://widget/unknown",
            "astra-app://widget/new-chat/extra",
            "astra-app://share",
        ]
        for raw in invalid {
            let url = try XCTUnwrap(URL(string: raw))
            XCTAssertNil(AlmaWidgetAction.parse(url), "expected nil for \(raw)")
        }
    }

    func testWidgetActionIntentMappingAndPersonalTargetFlag() {
        XCTAssertEqual(AlmaWidgetAction.newChat.intentAction, .newChat)
        XCTAssertEqual(AlmaWidgetAction.personalChat.intentAction, .personalChat)
        XCTAssertEqual(AlmaWidgetAction.voiceChat.intentAction, .voiceChat)
        XCTAssertEqual(AlmaWidgetAction.agents.intentAction, .agents)

        XCTAssertFalse(PendingIntent.Action.newChat.targetsPersonal)
        XCTAssertFalse(PendingIntent.Action.agents.targetsPersonal)
        XCTAssertTrue(PendingIntent.Action.personalChat.targetsPersonal)
        XCTAssertTrue(PendingIntent.Action.voiceChat.targetsPersonal)
        XCTAssertTrue(PendingIntent.Action.send("hi").targetsPersonal)
    }
}
