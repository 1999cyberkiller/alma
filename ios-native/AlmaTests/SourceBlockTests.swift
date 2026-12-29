import SwiftUI
import XCTest
@testable import Alma

/// Rows of a file in blocks (postmortem/493): one text while the page moves,
/// rows that can be selected once it is still, in the same places.
@MainActor
final class SourceBlockTests: XCTestCase {
    private func page(_ text: String, columns: CGFloat = 30) -> SourcePage {
        SourcePage(NSAttributedString(string: text), layout: .init(width: columns + 2 + SourcePage.gap, column: 1, wide: 1.7))
    }

    func testBlocksHoldEveryRowOnce() {
        for lines in [1, 7, 8, 9, 16, 100] {
            let page = page((1...lines).map { "line \($0)" }.joined(separator: "\n"))
            let blocks = (0..<SourceBlock.count(page)).map { page.rows[SourceBlock.range($0, of: page)] }
            XCTAssertEqual(blocks.flatMap { $0 }, page.rows)
            XCTAssertTrue(blocks.allSatisfy { !$0.isEmpty && $0.count <= SourceBlock.size })
        }
    }

    func testABlocksTextIsItsRowsALineEach() {
        let page = page("let a = 1\n\n\tlet 中文 = \"一二三四五六七八九十一二三四五六七八九十\"\nend\n")
        XCTAssertGreaterThan(page.rows.count, 4)
        XCTAssertEqual(String(page.text(of: page.rows[...]).characters),
                       page.rows.map { String(page.text(of: $0).characters) }.joined(separator: "\n"))
    }

    func testNumbersEndInOneColumn() {
        let page = page((1...120).map { "\($0)" }.joined(separator: "\n"))
        XCTAssertEqual(page.number(of: page.rows[0]), "  1")
        XCTAssertEqual(page.number(of: page.rows[98]), " 99")
        XCTAssertEqual(page.number(of: page.rows[119]), "120")
        let wrapped = self.page(String(repeating: "x", count: 70))
        XCTAssertEqual(wrapped.rows.map(wrapped.number), [" 1", "  ", "  "])
    }

    /// A page that comes to rest changes its texts for rows, and nothing on
    /// it may move: at every text size the lines are as far apart.
    func testLinesOfATextStandWhereRowsDo() {
        for type in DynamicTypeSize.allCases {
            for scale in [2, 3] as [CGFloat] {
                let metrics = SourceMetrics.of(type, scale: scale)
                XCTAssertGreaterThan(metrics.row, 8, "\(type)")
                guard let spacing = metrics.spacing else { XCTFail("no spacing for \(type) at \(scale)x"); continue }
                let lines = ["let a = 1", "中文，标点。", "日本語", "한국어", "ok 🎉", "é ∑ → ✓", "", "سلام"]
                let text = Text(verbatim: lines.joined(separator: "\n")).font(.code).lineSpacing(spacing).fixedSize()
                    .dynamicTypeSize(type).environment(\.displayScale, scale)
                let height = UIHostingController(rootView: text).sizeThatFits(in: CGSize(width: 2000, height: 10_000)).height
                XCTAssertEqual(height, metrics.row * CGFloat(lines.count), accuracy: 0.5, "\(type) at \(scale)x")
            }
        }
    }

    private func until(_ done: () -> Bool) async throws {
        let end = ContinuousClock.now + .seconds(5)
        while !done(), .now < end { try await Task.sleep(for: .milliseconds(20)) }
        XCTAssertTrue(done())
    }

    func testBlocksGetTheirRowsOnceThePageIsStill() async throws {
        let rest = SourceRest()
        let waits = (0..<3).map { _ in SourceRest.Wait() }
        rest.moving = true
        for (i, wait) in waits.enumerated() { rest.came(wait, i) }
        try await Task.sleep(for: .seconds(SourceRest.still + 0.2))
        XCTAssertEqual(waits.map(\.rows), [0, 0, 0], "the page is on the move")
        rest.left(1)
        rest.moving = false
        XCTAssertEqual(waits.map(\.rows), [0, 0, 0])
        try await until { waits[0].rows >= SourceBlock.size && waits[2].rows >= SourceBlock.size }
        XCTAssertEqual(waits[1].rows, 0, "it has left the screen")
    }

    func testAMoveHoldsTheRestBack() async throws {
        let rest = SourceRest()
        let wait = SourceRest.Wait()
        rest.came(wait, 0)
        rest.moving = true
        try await Task.sleep(for: .seconds(SourceRest.still + 0.2))
        XCTAssertEqual(wait.rows, 0)
        rest.moving = false
        try await until { wait.rows >= SourceBlock.size }
    }

    /// A block that left goes back to its text, but not while the page moves,
    /// and not if it has come back by then.
    func testBlocksThatLeftGiveTheirRowsBack() async throws {
        let rest = SourceRest()
        let waits = (0..<3).map { _ in SourceRest.Wait() }
        rest.came(waits[0], 0)
        rest.came(waits[1], 1)
        try await until { waits[0].rows >= SourceBlock.size && waits[1].rows >= SourceBlock.size }
        rest.moving = true
        rest.left(0)
        rest.left(1)
        rest.came(waits[2], 2)
        rest.came(waits[1], 1)
        try await Task.sleep(for: .seconds(0.1))
        XCTAssertGreaterThan(waits[0].rows, 0)
        rest.moving = false
        try await until { waits[2].rows >= SourceBlock.size }
        XCTAssertEqual(waits[0].rows, 0)
        XCTAssertGreaterThanOrEqual(waits[1].rows, SourceBlock.size)
    }

    /// The rows and the text of one block take the same room, whichever of
    /// its rows are texts of their own.
    func testABlockIsAsHighEitherWay() {
        let page = page((1...8).map { "line \($0) 中文" }.joined(separator: "\n"))
        let metrics = SourceMetrics.of(.large, scale: 3)
        let block = SourceBlock(page: page, id: 0, metrics: metrics, rest: SourceRest())
        let height = UIHostingController(rootView: block).sizeThatFits(in: CGSize(width: 400, height: 10_000)).height
        XCTAssertEqual(height, metrics.row * 8, accuracy: 0.01)
    }
}
