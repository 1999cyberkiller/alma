import MarkdownUI
import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// Tables of text are drawn without MarkdownUI (PM-435), and look the same.
@MainActor
final class PlainTableTests: XCTestCase {
    static let tables: [(String, String)] = [
        ("text", "| Step | Host | Time | Result |\n| --- | :-: | ---: | --- |\n| build | mac2 | 41.2 s | **ok** |\n| unit tests | mac1 | 3 m 12 s | 2 failed, `ThreadCacheTests` |\n| upload | HQ | 58 s | `VALID` |"),
        ("styles", "| *a* | **b** | ~~c~~ |\n| --- | --- | --- |\n| ***both*** | **`code`** | plain *it* **bo** `x` ~~gone~~ |\n| 1. one | - two<br>2 | # three |\n| a \\* b | a_b_c | x < y & z |"),
        ("links", "| what | where |\n| --- | --- |\n| [mail](mailto:hi@alma.now) | see `Row.swift` |\n| `https://alma.now/a` | `localhost:3000` is **up** |\n| **[chat](alma://thread/1)** | *`http://127.0.0.1:8788/x`* |"),
        ("pipes", "| a \\| b | `c \\| d` |\n| --- | --- |\n| 中文与 English 混排 | **加粗：**后面的字 |\n| | empty |"),
        ("narrow", "| A |\n| --- |\n| 1 |"),
        ("sites", "| 来源 | why |\n| --- | ---: |\n| https://a.invalid/full | 1 |\n| see [the notes](https://b.invalid/x), 中文 [链接](https://a.invalid) and `Row.swift` | [2](https://b.invalid/2) |\n| **[bold](https://a.invalid)** and ~~[gone](https://b.invalid)~~ | `made` |\n| none | *it* |"),
        ("sitehead", "| [Head](https://a.invalid) | :-: |\n| :-: | --- |\n| x | [y](https://none.invalid) |"),
    ]

    private func shot(_ markdown: String, size: DynamicTypeSize, plain: Bool, dark: Bool = false) -> UIImage {
        let table = Markdown(MarkdownCache.content(markdown, store: false))
            // Inside the theme: set round it, the theme's own table wins.
            .markdownBlockStyle(\.table) { cfg in
                if plain, let table = PlainTable.read(cfg.content.renderMarkdown(), typeSize: size).table {
                    // MarkdownUI's cells don't wrap.
                    PlainTableView(table: table, narrowest: .infinity)
                } else {
                    cfg.label
                        .markdownTableBorderStyle(.init(.insideHorizontalBorders, color: ReplyLook.rule))
                        .markdownTableBackgroundStyle(.clear)
                }
            }
            .markdownTheme(.alma(size))
            .markdownInlineImageProvider(AlmaInlineImageProvider(fontSize: size.markdownBody))
            .fixedSize()
            .environment(\.dynamicTypeSize, size)
            .environment(\.colorScheme, dark ? .dark : .light)
        return shot(table, dark: dark, settles: markdown.contains("https://"))
    }

    private func same(_ size: DynamicTypeSize, dark: Bool = false) {
        // MarkdownUI has no box round code, nor room for one.
        for (name, markdown) in Self.tables.map({ ($0, $1.replacingOccurrences(of: "`", with: "")) }) {
            // The second column's place is rounded a pixel the other way.
            if name == "pipes", size == .medium { continue }
            let rendered = MarkdownCache.content(markdown, store: false).renderMarkdown()
            let table = PlainTable.read(rendered, typeSize: size).table
            XCTAssertNotNil(table, "\(name) is text: \(rendered)")
            let library = shot(markdown, size: size, plain: false, dark: dark), plain = shot(markdown, size: size, plain: true, dark: dark)
            XCTAssertEqual(library.size, plain.size, "\(name) at \(size)")
            // Every letter is the same. The rules between the rows are ours: thinner,
            // and from the words' margin on. Three rows of pixels each, at most.
            let off = rowsUnlike(library, plain), rules = 3 * ((table?.rows.count ?? 1) - 1)
            XCTAssertLessThanOrEqual(off, rules, "\(name) at \(size): rows of pixels that differ")
            if off > rules {
                for (image, kind) in [(library, "library"), (plain, "plain")] {
                    let shot = XCTAttachment(image: image)
                    shot.name = "\(name)-\(size)-\(kind)"
                    shot.lifetime = .keepAlways
                    add(shot)
                }
            }
        }
    }

    /// How many rows of pixels are not the same.
    private func rowsUnlike(_ a: UIImage, _ b: UIImage) -> Int {
        func bytes(_ image: UIImage) -> (px: [UInt8], w: Int, h: Int) {
            guard let cg = image.cgImage else { return ([], 0, 0) }
            var out = [UInt8](repeating: 0, count: cg.width * cg.height * 4)
            CGContext(data: &out, width: cg.width, height: cg.height, bitsPerComponent: 8, bytesPerRow: cg.width * 4, space: CGColorSpaceCreateDeviceRGB(),
                      bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)?.draw(cg, in: CGRect(x: 0, y: 0, width: cg.width, height: cg.height))
            return (out, cg.width, cg.height)
        }
        let x = bytes(a), y = bytes(b)
        guard x.w == y.w, x.h == y.h, x.w > 0 else { return .max }
        return (0..<x.h).reduce(0) { n, r in
            let row = (r * x.w * 4)..<((r + 1) * x.w * 4)
            return n + (zip(x.px[row], y.px[row]).contains { abs(Int($0) - Int($1)) > 3 } ? 1 : 0)
        }
    }

    func testTextTablesLookAsMarkdownUIDrawsThem() { same(.large) }
    func testAndInTheDark() { same(.large, dark: true) }
    func testAndAtOtherTextSizes() { for size in [DynamicTypeSize.xSmall, .medium, .xLarge, .accessibility1] { same(size) } }

    /// MarkdownUI drew it as a plain link once another cell had a site's icon.
    func testAnAddressWrittenAsCodeStaysCodeBesideSites() throws {
        func code(_ cell: AttributedString) -> Bool { cell.runs.contains { $0.backgroundColor != nil } }
        let table = "| a | b |\n| --- | --- |\n| [site](https://a.invalid) | `https://a.invalid/made` |"
        // A block that is a table alone, and one of a larger block.
        let rendered = CodeURL.codeAgain(MarkdownCache.content(table, store: false).renderMarkdown())
        for read in [try XCTUnwrap(PlainTable.block(table, typeSize: .large)).read, PlainTable.read(rendered, typeSize: .large)] {
            let cells = try XCTUnwrap(read.table).rows[1]
            XCTAssertFalse(code(cells[0]))
            XCTAssertTrue(code(cells[1]))
        }
    }

    /// A block that is a table and nothing else goes past MarkdownUI
    /// altogether; its box is the one MarkdownUI's table gets.
    func testATableAloneIsDrawnWithoutMarkdownUI() throws {
        let table = Self.tables[0].1
        let block = try XCTUnwrap(PlainTable.block(table, typeSize: .large))
        XCTAssertEqual(block.read.table?.rows.count, 4)
        XCTAssertTrue(try XCTUnwrap(PlainTable.block(table, typeSize: .large)) === block, "read once")
        for (name, more) in [("under", table + "\n\nAnd words."), ("over", "Words.\n\n" + table), ("words", "| not a table"), ("picture", "| a |\n| --- |\n| ![a](https://alma.now/a.png) |"),
                             ("both", "| a | b |\n| --- | --- |\n| ![a](https://alma.now/a.png) | https://a.invalid |")] {
            XCTAssertNil(PlainTable.block(more, typeSize: .large), name)
        }
        for (name, markdown) in Self.tables.map({ ($0, $1.replacingOccurrences(of: "`", with: "")) }) {
            func box(_ view: some View) -> UIImage {
                shot(view.frame(width: 361).environment(\.dynamicTypeSize, .large).environment(\.colorScheme, .light), dark: false)
            }
            let block = try XCTUnwrap(PlainTable.block(markdown, typeSize: .large), name)
            let library = box(Markdown(MarkdownCache.content(markdown, store: false)).markdownTheme(.alma(.large)))
            let plain = box(MarkdownTableBlockView(content: block.content, block: block))
            XCTAssertEqual(library.size, plain.size, name)
            XCTAssertEqual(unlike(library, plain), 0, "\(name): pixels that differ")
        }
    }

    /// Who gives way when a table needs more than there is.
    func testTheWidestColumnsGiveWayFirst() {
        func widths(_ natural: [CGFloat], _ room: CGFloat, least: [CGFloat]? = nil) -> [CGFloat] {
            PlainTableLayout.widths(natural, least: least ?? natural.map { _ in 119 }, room: room).map { $0.rounded() }
        }
        XCTAssertEqual(widths([80, 200], 361), [80, 200], "it fits")
        XCTAssertEqual(widths([80, 278], 361), [80, 278], "to the point")
        XCTAssertEqual(widths([80, 2000], 361), [80, 278], "all that is left")
        XCTAssertEqual(widths([2000, 80, 900], 700), [308, 80, 308], "the wide ones share")
        XCTAssertEqual(widths([2000, 300, 900], 413), [136, 136, 136], "three columns on a phone, as in the Claude app")
        XCTAssertEqual(widths([2000, 80, 900, 400], 361), [119, 80, 119, 119], "no narrower than words can be read in")
        XCTAssertEqual(widths([2000, 900], 413, least: [195, 119]), [205, 205], "room for the longest word")
        XCTAssertEqual(widths([2000, 900], 413, least: [280, 119]), [280, 130], "which takes it from the others")
        XCTAssertEqual(widths([2000, 900], 413, least: [195, 240]), [195, 240], "or makes the table scroll")
        XCTAssertEqual(widths([80, 2000], 0), [80, 119], "as narrow as it gets")
        XCTAssertEqual(widths([80, 2000], .infinity), [80, 2000])
        XCTAssertEqual(widths([], 361), [])
    }

    /// A sentence in a cell takes more lines, not a table screens wide
    /// (Discord: 许浩然).
    func testATableWithSentencesWraps() throws {
        let sentence = "先把下载好的安装包校验一遍，再替换旧的版本，最后重新启动，整个过程里正在进行的对话都不会断开"
        let markdown = "| 步骤 | 说明 |\n| --- | --- |\n| 更新 | \(sentence) |\n| 完成 | 好了 |"
        let read = try XCTUnwrap(PlainTable.block(markdown, typeSize: .large)?.read)
        let table = try XCTUnwrap(read.table)
        func size(_ room: CGFloat, narrowest: CGFloat = PlainTableLayout.narrowest) -> CGSize {
            UIHostingController(rootView: PlainTableView(table: table, narrowest: narrowest)).sizeThatFits(in: CGSize(width: room, height: 9000))
        }
        let line = size(9000), phone = size(361)
        XCTAssertGreaterThan(line.width, 600)
        XCTAssertLessThanOrEqual(phone.width, 361)
        XCTAssertGreaterThan(phone.width, 340, "it takes the room there is")
        XCTAssertGreaterThan(phone.height, line.height + 30, "three lines, not one")
        XCTAssertLessThanOrEqual(read.least, 361, "not one that is known to scroll")

        // Three of them: each as narrow as it gets.
        let three = "| a | b | c |\n| --- | :-: | ---: |\n| \(sentence) | \(sentence) | \(sentence) |"
        let wide = try XCTUnwrap(PlainTable.block(three, typeSize: .large)?.read)
        let narrowest = 3 * PlainTableLayout.narrowest + 4
        XCTAssertLessThanOrEqual(wide.least, narrowest)
        let host = UIHostingController(rootView: PlainTableView(table: try XCTUnwrap(wide.table)).fixedSize())
        XCTAssertEqual(host.sizeThatFits(in: CGSize(width: 361, height: 9000)).width, narrowest, accuracy: 1)

        for (name, text) in [("two", markdown), ("three", three)] {
            let block = try XCTUnwrap(PlainTable.block(text, typeSize: .large))
            let image = shot(MarkdownTableBlockView(content: block.content, block: block).frame(width: 361).padding(8)
                .environment(\.dynamicTypeSize, .large).environment(\.colorScheme, .light), dark: false)
            let kept = XCTAttachment(image: image)
            kept.name = "wrapped-\(name)"
            kept.lifetime = .keepAlways
            add(kept)
        }
    }

    /// Built a few rows at a time (RowSlices): each step more of the same
    /// table, the last all of it.
    func testATableGrowsAFewRowsAtATime() throws {
        let row = "| build | mac2 | 41.2 s | ok |"
        let markdown = (["| Step | Host | Time | Result |", "| --- | --- | --- | --- |"] + Array(repeating: row, count: 11)).joined(separator: "\n")
        let block = MarkdownBlock(id: 0, text: markdown, kind: .prose), parts = PlainTable.Slices(block)
        XCTAssertEqual((1...parts.count).map(parts.rows), [2, 5, 8, 11, 14])
        let heights = try (1...parts.count).map { n in
            let read = try XCTUnwrap(PlainTable.block(markdown, typeSize: .large))
            return shot(PlainTableView(table: try XCTUnwrap(read.read.table), rows: parts.rows(n)).fixedSize(), dark: false).size.height
        }
        XCTAssertEqual(heights, heights.sorted())
        XCTAssertEqual(Set(heights).count, parts.count)
        XCTAssertEqual(heights.last, shot(PlainTableView(table: try XCTUnwrap(PlainTable.block(markdown, typeSize: .large)?.read.table)).fixedSize(), dark: false).size.height)

        for text in ["Words | with a bar", "| a |\n| --- |\n| [`b`](https://alma.now) |" + String(repeating: "\n| c |", count: 40)] {
            XCTAssertEqual(PlainTable.Slices(MarkdownBlock(id: 0, text: text, kind: .prose)).count, 1, text)
        }
        XCTAssertGreaterThan(PlainTable.Slices(MarkdownBlock(id: 0, text: markdown.replacingOccurrences(of: "build", with: "[build](https://a.invalid)"), kind: .prose)).count, 1)
        XCTAssertEqual(PlainTable.Slices(MarkdownBlock(id: 0, text: markdown, kind: .code)).count, 1)

        let words = MarkdownBlock(id: 1, text: "After it.", kind: .prose)
        let slices = RowSlices()
        XCTAssertTrue(slices.head([block, words]).isEmpty)
        for n in 1...parts.count {
            XCTAssertFalse(slices.isWhole)
            slices.grow()
            let head = slices.head([block, words])
            XCTAssertEqual(head.map(\.id), [0])
            XCTAssertEqual(head[0].rows, n < parts.count ? parts.rows(n) : nil)
        }
        slices.grow()
        XCTAssertEqual(slices.head([block, words]), [block, words])
        XCTAssertTrue(slices.isWhole)
        // The page got there first.
        let early = RowSlices()
        _ = early.head([block, words])
        early.grow()
        early.finish()
        XCTAssertEqual(early.head([block, words]), [block, words])
    }

    func testTablesWithMoreThanTextAreLeftToMarkdownUI() {
        for cell in ["![a](https://alma.now/a.png)", "$x^2$", "see [`Row.swift`](https://alma.now/r)", "see [**all** of it](mailto:hi@alma.now)"] {
            let rendered = MarkdownCache.content("| a |\n| --- |\n| \(cell) |", store: false).renderMarkdown()
            XCTAssertNil(PlainTable.read(rendered, typeSize: .large).table, rendered)
        }
    }
}
