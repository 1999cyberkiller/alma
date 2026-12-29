import XCTest
@testable import Alma

/// The rows of the file viewer (postmortem/493): cut from the text's units on
/// a background thread, they are the rows the character-by-character walk made.
final class SourcePageTests: XCTestCase {
    private func layout(_ columns: CGFloat, wide: CGFloat = 1.7) -> SourcePage.Layout {
        // Two digits of numbers and the gap: `columns` are left for the code.
        .init(width: columns + 2 + SourcePage.gap, column: 1, wide: wide)
    }

    /// The walk the viewer used to do over every character.
    private func walk(_ text: String, columns: CGFloat, wide: CGFloat = 1.7) -> [(Int?, String)] {
        var lines: [[Character]] = [[]]
        for c in text { if c.isNewline { lines.append([]) } else { lines[lines.count - 1].append(c) } }
        if lines.count > 1, lines.last!.isEmpty { lines.removeLast() }
        var out: [(Int?, String)] = []
        for (n, line) in lines.enumerated() {
            var i = 0
            for (k, count) in SourceWrap.rows(line, columns: columns, wide: wide).enumerated() {
                out.append((k == 0 ? n + 1 : nil, String(line[i..<i + count])))
                i += count
            }
        }
        return out
    }

    private func check(_ text: String, columns: CGFloat, file: StaticString = #filePath, line: UInt = #line) {
        let page = SourcePage(NSAttributedString(string: text), layout: layout(columns))
        let want = walk(text, columns: page.gutter == 2 ? columns : columns + 2 - page.gutter)
        XCTAssertEqual(page.rows.map(\.number), want.map(\.0), "\(text.debugDescription)", file: file, line: line)
        XCTAssertEqual(page.rows.map { String(page.text(of: $0).characters) }, want.map(\.1), "\(text.debugDescription)", file: file, line: line)
        XCTAssertEqual(page.rows.map(\.id), Array(page.rows.indices), file: file, line: line)
    }

    func testRowsAreTheOnesTheWalkMade() {
        for text in ["", "\n", "a", "a\n", "a\n\nb", "a\r\nb\r\n", "a\rb", "\r\n\n\r",
                     "one\u{2028}two\u{85}three\u{0B}four\u{0C}",
                     "2026-12-04 23:00:12 [INFO] controlled remotely, (all of it) is well.",
                     "这是一段很长的中文会议纪要，没有手动换行；（一二三四五六七八九十）最后。",
                     "mixed 中文 and English, 😀👩‍👩‍👧 family e\u{301}te\u{301} \u{1F1E8}\u{1F1F3} flags in one long line of text",
                     String(repeating: "x", count: 200), String(repeating: " ", count: 90), "\tindented\twith tabs and a rather long tail"] {
            for columns in [20, 21.4, 24, 37.9] as [CGFloat] { check(text, columns: columns) }
        }
    }

    func testRowsOfMixedTextsAreTheOnesTheWalkMade() {
        let parts = ["a", "word", " ", "  ", ",", ")", ".", "，", "。", "中", "文字", "😀", "e\u{301}", "\n", "\r\n", "\t", "0123456789", "👩‍👩‍👧", "é"]
        var seed: UInt64 = 488
        func next(_ n: Int) -> Int { seed = seed &* 6364136223846793005 &+ 1442695040888963407; return Int((seed >> 33) % UInt64(n)) }
        for _ in 0..<400 {
            check((0..<next(120)).map { _ in parts[next(parts.count)] }.joined(), columns: 20 + CGFloat(next(180)) / 10)
        }
    }

    func testNumbersTakeTheRoomTheirCountNeeds() {
        let page = SourcePage(NSAttributedString(string: String(repeating: "x\n", count: 1200)), layout: layout(40))
        XCTAssertEqual(page.gutter, 4)
        XCTAssertEqual(page.rows.count, 1200)
        XCTAssertEqual(page.rows.last?.number, 1200)
    }

    func testAPageKeepsItsColours() async {
        let code = "let a = \"text\" // note\nfunc b() {}\n"
        for language in ["swift", "ini", ""] {
            let page = await SourcePage.make(code, language: language, dark: true, layout: layout(60))
            XCTAssertEqual(page.rows.map { String(page.text(of: $0).characters) }, ["let a = \"text\" // note", "func b() {}"])
            if language == "swift" {
                let colours = Set(page.text(of: page.rows[0]).runs.compactMap { $0.uiKit.foregroundColor })
                XCTAssertGreaterThan(colours.count, 2)
            }
        }
    }

    /// A file at the server's limit, cut in the background.
    func testTwoMegabytesAreCutInABlink() async {
        let line = "        guard let page = pages[id], page.isReady else { return nil } // 第 7 页\n"
        let text = String(repeating: line, count: 2_000_000 / line.utf8.count)
        let start = ContinuousClock.now
        let page = await SourcePage.make(text, language: "swift", dark: false, layout: layout(38))
        let took = start.duration(to: .now)
        print("two megabytes: \(page.rows.count) rows in \(took)")
        XCTAssertGreaterThan(page.rows.count, 40_000)
        XCTAssertLessThan(took, .seconds(5))
    }
}
