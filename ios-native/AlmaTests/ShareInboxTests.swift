import XCTest
@testable import Alma

/// The keychain group the share sheet and the app meet in, however the app
/// was signed.
final class ShareInboxTests: XCTestCase {
    func testGroupCarriesTheSigningTeam() {
        XCTAssertEqual(ShareInbox.group(beside: "AB12CD34EF.me.cyberkiller1999.astra"), "AB12CD34EF.me.cyberkiller1999.astra.share")
        XCTAssertEqual(ShareInbox.group(beside: "AB12CD34EF.com.example.renamed"), "AB12CD34EF.me.cyberkiller1999.astra.share")
    }

    func testAProfilesWildcardIsTheGroupItself() {
        XCTAssertEqual(ShareInbox.group(beside: "AB12CD34EF.*"), "AB12CD34EF.*")
    }

    func testNoTeamNoGroup() {
        XCTAssertNil(ShareInbox.group(beside: nil))
        XCTAssertNil(ShareInbox.group(beside: ""))
        XCTAssertNil(ShareInbox.group(beside: "me.cyberkiller1999.astra"))
    }

    func testAShareIsFoundAgain() throws {
        let id = "test-\(UUID().uuidString)"
        defer { ShareInbox.remove(id) }
        let file = try XCTUnwrap(ShareInbox.storeFile(Data("hello".utf8), name: "a.txt", id: id, index: 0))
        XCTAssertTrue(ShareInbox.finish(ShareInbox.Payload(id: id, text: "t", files: [file], at: Date())))
        let back = try XCTUnwrap(ShareInbox.pending().first { $0.id == id })
        XCTAssertEqual(ShareInbox.data(of: 0, in: back), Data("hello".utf8))
    }
}
