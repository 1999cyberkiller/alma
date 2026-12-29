import XCTest
@testable import Alma

@MainActor
final class SimpleGalleryTests: XCTestCase {
    private final class Pages: Backend, @unchecked Sendable {
        var displayName: String { "Gallery" }
        var isEncrypted: Bool { true }

        func request(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> HTTPResponse {
            let rows: [JSONValue]
            if path.hasSuffix("offset=0") {
                rows = [["id": "a", "url": "/a"], ["id": "missing-file"], ["id": "a", "url": "/a"]]
            } else if path.hasSuffix("offset=3") {
                rows = [["id": "a", "url": "/a"], ["id": "b", "url": "/b", "threadTitle": "Café"]]
            } else if path.hasSuffix("offset=5") {
                rows = []
            } else {
                throw URLError(.badURL)
            }
            let json: JSONValue = ["images": .array(rows), "hasMore": true]
            return HTTPResponse(status: 200, headers: [:], body: json.encoded())
        }

        func stream(_ method: String, _ path: String, headers: [String: String], body: Data?) async throws -> (RelayResponseHead, AsyncThrowingStream<Data, Error>) {
            throw URLError(.unsupportedURL)
        }

        func shutdown() async {}
        func socket(path: String) async throws -> any BackendSocket { throw URLError(.unsupportedURL) }
    }

    func testSearchCanReachLaterPagesAndStopsAtAnEmptyPage() async {
        let gallery = SimpleGallery()
        let app = AppModel()
        app.useBackendForTesting(Pages())
        await gallery.refresh(app)
        XCTAssertEqual(gallery.images.map(\.id), ["a"])
        XCTAssertTrue(gallery.more)
        await gallery.loadMore(app)
        XCTAssertEqual(gallery.images.map(\.id), ["a", "b"])
        XCTAssertEqual(gallery.images.filter { $0.threadTitle.localizedStandardContains("cafe") }.map(\.id), ["b"])
        await gallery.loadMore(app)
        XCTAssertFalse(gallery.more)
        XCTAssertNil(gallery.failure)
        XCTAssertEqual(gallery.offset, 5)
    }
}
