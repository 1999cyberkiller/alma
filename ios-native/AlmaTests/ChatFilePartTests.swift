import XCTest
@testable import Alma

/// A file part that isn't a picture: which ones play as video, and the name
/// its card and the preview go by.
final class ChatFilePartTests: XCTestCase {
    private func part(_ filename: String?, _ type: String?, _ url: String = "http://localhost:23001/api/gallery/cache/inline-98fabcb7ba6c2dc7.mp4") -> Part {
        var o: [String: JSONValue] = ["type": "file", "url": .string(url)]
        if let filename { o["filename"] = .string(filename) }
        if let type { o["mediaType"] = .string(type) }
        return Part(.object(o))
    }

    func testVideoIsWhatThePhoneCanPlay() {
        XCTAssertTrue(ChatFilePart.isVideo(part("tw-2134565911415902528.mp4", "video/mp4")))
        XCTAssertTrue(ChatFilePart.isVideo(part("clip.mov", "video/quicktime")))
        XCTAssertTrue(ChatFilePart.isVideo(part(nil, nil)), "an .mp4 url with no type")
        XCTAssertFalse(ChatFilePart.isVideo(part("clip.webm", "video/webm")))
        XCTAssertFalse(ChatFilePart.isVideo(part("report.pdf", "application/pdf", "http://localhost:23001/api/gallery/cache/r.pdf")))
    }

    func testTitlesAndExtensionlessFiles() {
        XCTAssertEqual(ChatFilePart.name(part("费用", "Text/CSV; charset=utf-8")), "费用.csv")
        XCTAssertEqual(ChatFilePart.name(part("费用", "text/tab-separated-values")), "费用.tsv")
        XCTAssertEqual(ChatFilePart.name(part("deck", "application/vnd.openxmlformats-officedocument.presentationml.presentation")), "deck.pptx")
        XCTAssertEqual(EndResource.displayName(file: "a.pdf", title: "计划 1.2"), "计划 1.2")
        XCTAssertEqual(EndResource.displayName(file: "a.pdf", title: "计划 1.2.PDF"), "计划 1.2")
        XCTAssertEqual(EndResource.displayName(file: "a.b.xlsx"), "a.b")
        XCTAssertEqual(EndResource(["type": "website", "target": "https://example.org", "title": "example.org"])?.cardTitle, "example.org")
    }

    func testInlineAndDeliveredFilesShareOneGallery() throws {
        let message = try XCTUnwrap(ChatMessage([
            "id": "reply", "threadId": "chat",
            "message": ["role": "assistant", "parts": [
                ["type": "file", "filename": "photo.JPG", "url": "/tmp/photo.JPG"],
                ["type": "file", "filename": "report.pdf", "url": "/tmp/report.pdf"]
            ]],
            "metadata": ["endResources": [
                ["type": "file", "path": "/tmp/report.pdf", "title": "项目报告 1.2.pdf"],
                ["type": "file", "path": "/tmp/photo.JPG"],
                ["type": "file", "path": "/tmp/map.png"]
            ]]
        ]))
        XCTAssertEqual(message.galleryTargets, ["/tmp/photo.JPG", "/tmp/map.png"])
        XCTAssertEqual(message.remainingResources.map(\.target), ["/tmp/map.png"])
        XCTAssertEqual(message.endResources.count, 3)
        let inline = message.inlineResources(message.parts)
        XCTAssertEqual(inline.map(\.cardTitle), ["photo", "项目报告 1.2"])
        XCTAssertEqual(inline.last?.file, "report.pdf")
        XCTAssertEqual(inline.last?.target, "/tmp/report.pdf")
        let files = ChatMessage.chatFiles([message, message])
        XCTAssertEqual(files.map(\.cardTitle), ["photo", "项目报告 1.2", "map"])
        XCTAssertEqual(files[1].route, "/api/files-abs-binary?path=/tmp/report.pdf")
    }

    func testNameFallsBackToTheURLAndType() {
        XCTAssertEqual(ChatFilePart.name(part("tw-1.mp4", "video/mp4")), "tw-1.mp4")
        XCTAssertEqual(ChatFilePart.name(part(nil, "video/mp4")), "inline-98fabcb7ba6c2dc7.mp4")
        XCTAssertEqual(ChatFilePart.name(part("notes", "application/pdf")), "notes.pdf")
        // No name and no path: "File" (localized) with the type's extension.
        let unnamed = ChatFilePart.name(part(nil, "application/pdf", "data:application/pdf;base64,AAAA"))
        XCTAssertTrue(unnamed.hasSuffix(".pdf") && unnamed.count > 4, unnamed)
    }
}
