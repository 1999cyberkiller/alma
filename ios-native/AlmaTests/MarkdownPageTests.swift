import XCTest
@testable import Alma

/// The preview of a Markdown file (postmortem/493): the same blocks a reply
/// has, with only a very long one cut.
final class MarkdownPageTests: XCTestCase {
    func testAnOrdinaryFileKeepsAReplysBlocks() async {
        let text = """
        # Title

        Words with a [link](https://alma.now) and a note[^1].

        <details><summary>More</summary>

        Folded, with a blank line above.

        </details>

        1. one

           still one

        2. two

        ```swift
        let a = 1

        let b = 2
        ```

        > [!NOTE]
        > careful

        | a | b |
        |---|---|
        | 1 | 2 |

        [^1]: the note
        """
        let cut = await MarkdownPage.cut(text)
        XCTAssertEqual(cut.map(\.block), MarkdownSplitter.split(text))
        XCTAssertFalse(cut.contains { $0.goesOn })
        XCTAssertGreaterThan(cut.count, 6)
    }

    func testAVeryLongFenceGoesInPiecesWithEveryLine() async {
        let lines = (0..<6000).map { "row \($0) of the dump" }
        let cut = await MarkdownPage.cut("# Dump\n\n```text\n" + lines.joined(separator: "\n") + "\n```\n\nThe end.")
        XCTAssertGreaterThan(cut.count, 5)
        XCTAssertEqual(cut.map(\.id), Array(cut.indices))
        for row in cut { XCTAssertLessThan(row.block.text.utf8.count, LongText.cap) }
        let shown = cut.map(\.block).filter(\.isCode).flatMap { $0.text.split(separator: "\n").filter { !$0.hasPrefix("```") }.map(String.init) }
        XCTAssertEqual(shown, lines)
        XCTAssertEqual(cut.last?.block.text, "The end.")
    }

    func testAFileOverTheReplyCapIsAllThere() async {
        let paragraphs = (0..<900).map { "Paragraph \($0): some words about the file, enough to fill a line or two on a phone." }
        let cut = await MarkdownPage.cut(paragraphs.joined(separator: "\n\n"))
        XCTAssertEqual(cut.map(\.block.text), paragraphs)
    }

    /// A list of a whole file goes in parts between its outermost items, with
    /// every line in one of them and what stood over it still there.
    func testALongListGoesInPartsBetweenItsItems() async {
        var lines = ["## Done"]
        for n in 0..<60 {
            lines += ["- item \(n): some words about it, enough to fill a line", "  that goes on", "  - a point under it"]
        }
        let cut = await MarkdownPage.cut("Before.\n\n" + lines.joined(separator: "\n") + "\n\nAfter.")
        let parts = cut.dropFirst().dropLast()
        XCTAssertGreaterThan(parts.count, 4)
        XCTAssertEqual(parts.map(\.block.text).joined(separator: "\n"), lines.joined(separator: "\n"))
        XCTAssertEqual(cut.map(\.goesOn), [false, false] + Array(repeating: true, count: parts.count - 1) + [false])
        XCTAssertTrue(parts.dropFirst().allSatisfy { $0.block.text.hasPrefix("- item") })
        XCTAssertEqual(cut.map(\.id), Array(cut.indices))
    }

    /// Numbers go on where the part before them stopped.
    func testANumberedListKeepsItsNumbers() {
        let lines = (1...60).map { "\($0). step \($0), with enough words after it to take most of a line" }
        let parts = MarkdownPage.items(lines.joined(separator: "\n"))
        XCTAssertGreaterThan(parts.count, 2)
        XCTAssertEqual(parts.joined(separator: "\n").split(separator: "\n").map(String.init), lines)
    }

    /// Cut, any of these would read as something else.
    func testAListItCantBeSureOfStaysWhole() {
        let words = "words enough to fill most of a line on a phone"
        let whole = [
            (1...60).map { _ in "1. \(words)" },                     // Markdown counts for itself
            (90...150).map { "\($0). \(words)" },                    // three digits move the words over
            (1...60).map { $0 % 9 == 0 ? "* \(words)" : "- \(words)" }, // another list
            (1...60).map { $0 % 9 == 0 ? words : "- \(words)" },     // goes on without an indent
            ["<div>"] + (1...60).map { _ in "- \(words)" },          // HTML's own lines
            ["Words"] + (5...60).map { "\($0). \(words)" },          // no list at all under words
            ["| a |", "|---|"] + (1...60).map { _ in "- \(words)" },
        ].map { $0.joined(separator: "\n") }
        for block in whole { XCTAssertEqual(MarkdownPage.items(block), [block]) }
        XCTAssertEqual(MarkdownPage.items("- short\n- list"), ["- short\n- list"])
    }

    /// Read ahead, a row finds what it draws already there, the same as it
    /// would have read itself.
    @MainActor func testRowsAreReadBeforeTheyShow() async {
        let text = "Some **bold** words, `code` and a [link](https://alma.now) \(UUID().uuidString)"
        let rows = await MarkdownPage.cut(text)
        await MarkdownPage.read(rows[...], typeSize: .large)
        let ahead = PlainProse.read(text, typeSize: .large)
        XCTAssertNotNil(ahead)
        XCTAssertTrue(ahead === PlainProse.read(text, typeSize: .large))
        XCTAssertEqual(ahead?.rows.count, 1)
    }

    /// A tag among the words sends a row to the slow reader: only its own item.
    func testATagKeepsItsItemToItself() async {
        let items = (1...12).map { "- item \($0) " + String(repeating: "word ", count: 30) + ($0 == 5 ? "<select>" : "") }
        let rows = await MarkdownPage.cut(items.joined(separator: "\n"))
        XCTAssertEqual(rows.map(\.block.text).joined(separator: "\n"), items.joined(separator: "\n"))
        XCTAssertEqual(rows.filter { MarkdownPage.hasTag($0.block.text) }.map(\.block.text), [items[4]])
        XCTAssertLessThan(rows.count, items.count)
        XCTAssertFalse(MarkdownPage.hasTag("1 < 2, a <- b, x<3"))
        XCTAssertTrue(MarkdownPage.hasTag("a </b> c"))
    }
}
