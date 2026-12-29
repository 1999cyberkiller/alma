import XCTest
@testable import Alma

/// Which board posts still wait for the person is the server's to say; a post naming them is not a question by itself.
final class AgentSwarmAsksTests: XCTestCase {
    private func snap(asks: String) throws -> SwarmSnapshot {
        let json = """
        {"etag":"e1","total":3,
         "swarm":{"id":"s1","title":"","done":null,"counts":{"working":1}\(asks)},
         "members":[{"name":"coordinator","role":"coordinator","state":"working"}],
         "posts":[
           {"seq":1,"agent":"coordinator","text":"@you one","to":["you"]},
           {"seq":2,"agent":"coordinator","text":"@you two","to":["you"]}
         ]}
        """
        return try XCTUnwrap(SwarmSnapshot(JSONValue.parse(json)))
    }

    func testTheServerSaysWhichQuestionsAreOpen() throws {
        let answered = try snap(asks: ",\"asks\":[]")
        XCTAssertEqual(answered.mentions, 0)
        XCTAssertFalse(answered.needsYou)
        let open = try snap(asks: ",\"asks\":[2]")
        XCTAssertEqual(open.mentions, 1)
        XCTAssertTrue(open.needsYou)
    }

    func testAnOlderServerCountsThePostsNamingThePerson() throws {
        XCTAssertEqual(try snap(asks: "").mentions, 2)
    }
}
