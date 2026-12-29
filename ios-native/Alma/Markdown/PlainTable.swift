import MarkdownUI
import SwiftUI

/// A table of text, read once and drawn straight from it (PM-435).
///
/// MarkdownUI draws every cell as a paragraph of its own: five style readers,
/// two picture providers, a task that looks for pictures, and an anchor the
/// lines between the rows are measured from. Five rows of four took as long
/// as two frames last, each time a reply with a table scrolled in. Nearly
/// every cell is text, code or a link with its site's icon, and those are a
/// Text each here. A table with anything else in it (a picture, a formula,
/// HTML) is MarkdownUI's as before.
final class PlainTable {
    let alignments: [MarkdownTableModel.ColumnAlignment]
    let rows: [[AttributedString]]
    /// The cells with a site's icon in them, by their place in the table (row
    /// after row), cut at their icons.
    let icons: [Int: [PlainProse.Piece]]
    /// Whose icons those are.
    let sites: [String]
    /// The longest word of each column, which no line may be broken in.
    let longest: [CGFloat]

    private init(alignments: [MarkdownTableModel.ColumnAlignment], rows: [[AttributedString]], icons: [Int: [PlainProse.Piece]], size: CGFloat) {
        self.alignments = alignments
        self.rows = rows
        self.icons = icons
        longest = alignments.indices.map { c in rows.reduce(0) { max($0, Self.longest($1[c], size)) } }
        sites = Set(icons.values.joined().compactMap(\.site)).sorted()
    }

    /// What a table's box needs to know of it.
    final class Read {
        /// Nil for a table MarkdownUI is to draw.
        let table: PlainTable?
        /// See WideBound.table.
        let least: CGFloat
        /// See MarkdownCache.hasLink.
        let linked: Bool

        init(table: PlainTable?, least: CGFloat, linked: Bool) {
            self.table = table
            self.least = least
            self.linked = linked
        }
    }

    nonisolated(unsafe) private static let cache: NSCache<NSString, Read> = {
        let c = NSCache<NSString, Read>()
        c.countLimit = 64
        return c
    }()

    /// `markdown`: as MarkdownUI writes the table back (renderMarkdown), its
    /// links, pictures and formulas already in Markdown's own words.
    static func read(_ markdown: String, typeSize: DynamicTypeSize) -> Read {
        let key = "\(typeSize)\n\(markdown)" as NSString
        if let hit = cache.object(forKey: key) { return hit }
        let read = Read(table: make(markdown, typeSize: typeSize), least: WideBound.table(markdown, typeSize: typeSize),
                        linked: MarkdownCache.hasLink(markdown))
        cache.setObject(read, forKey: key)
        return read
    }

    private static func make(_ markdown: String, typeSize: DynamicTypeSize) -> PlainTable? {
        guard let model = MarkdownTableModel.parse(markdown) else { return nil }
        let size = typeSize.markdownBody
        var rows: [[AttributedString]] = [], icons: [Int: [PlainProse.Piece]] = [:]
        for (r, row) in model.allRows.enumerated() {
            let look = PlainLook(size: size, strong: r == 0)
            var cells: [AttributedString] = []
            for cell in row {
                guard let text = text(cell, look: look) else { return nil }
                if hasIcon(cell) {
                    guard let pieces = PlainProse.cut(text) else { return nil }
                    icons[rows.count * model.columnCount + cells.count] = pieces
                }
                cells.append(text)
            }
            rows.append(cells)
        }
        return PlainTable(alignments: model.alignments, rows: rows, icons: icons, size: size)
    }

    /// Nought for a cell of short words: a column always has room for those.
    private static func longest(_ cell: AttributedString, _ size: CGFloat) -> CGFloat {
        cell.runs.reduce(0) { most, run in
            let text = String(cell[run.range].characters) as NSString
            guard text.length > 10 else { return most }
            let cuts = CFStringTokenizerCreate(nil, text as CFString, CFRange(location: 0, length: text.length), kCFStringTokenizerUnitLineBreak, nil)
            var word = CFRange(location: 0, length: 0)
            while !CFStringTokenizerAdvanceToNextToken(cuts).isEmpty {
                let next = CFStringTokenizerGetCurrentTokenRange(cuts)
                if next.length > word.length { word = next }
            }
            guard word.length > 10 else { return most }
            let code = run.backgroundColor != nil
            let font = ProseLook.font(size: round(size * (code ? 0.9 : 1)), bold: false, italic: false, code: code)
            let words = text.substring(with: NSRange(location: word.location, length: word.length)).trimmingCharacters(in: .whitespaces) as NSString
            let wide = words.size(withAttributes: [.font: font]).width
            return max(most, ceil(wide) + (code ? 2 * ReplyLook.codeRoom : 0))
        }
    }

    static func hasIcon(_ cell: String) -> Bool { cell.contains("![](favicon://") }

    /// A cell's text, as Theme.alma's `tableCell` has it. Nil for a cell with
    /// more than text in it; its sites' icons stay in it (PlainProse.cut).
    static func text(_ cell: String, look: PlainLook) -> AttributedString? {
        let cell = CodeURL.unlinkCode(cell)
        guard cell.contains(where: { "\\*_`[]<>&~!\n".contains($0) }) else {
            var out = AttributedString(cell)
            look.setFont(&out, out.startIndex..<out.endIndex, [])
            return out
        }
        guard var out = try? AttributedString(markdown: cell, options: .init(interpretedSyntax: .inlineOnlyPreservingWhitespace)),
              look.style(&out, marksInLinks: PlainProse.hasMarkInLink(cell), breaks: false, icons: true) else { return nil }
        return out
    }
}

extension PlainTable {
    /// A block of a reply that is a table and nothing else.
    final class Block {
        /// As MarkdownUI has it, for the full screen table.
        let content: MarkdownContent
        let read: Read

        init(content: MarkdownContent, read: Read) {
            self.content = content
            self.read = read
        }
    }

    private final class Found { let block: Block?; init(_ b: Block?) { block = b } }

    nonisolated(unsafe) private static let blocks: NSCache<NSString, Found> = {
        let c = NSCache<NSString, Found>()
        c.countLimit = 200
        return c
    }()

    /// Nil for a block that is more than a table, or a table MarkdownUI is to
    /// draw. `block`: one that is no longer being written.
    static func block(_ block: String, typeSize: DynamicTypeSize) -> Block? {
        guard isWritten(as: block) else { return nil }
        let key = "\(typeSize)\n\(block)" as NSString
        if let hit = blocks.object(forKey: key) { return hit.block }
        let content = MarkdownCache.content(block), markdown = MarkdownCache.written(block)
        var found: Block?
        // Anything under it or over it is a line of its own.
        if markdown.split(separator: "\n").allSatisfy({ $0.hasPrefix("|") }) {
            let read = read(markdown, typeSize: typeSize)
            if read.table != nil { found = Block(content: content, read: read) }
        }
        blocks.setObject(Found(found), forKey: key)
        return found
    }

    private static func isWritten(as block: String) -> Bool { block.utf8.first == UInt8(ascii: "|") }

    /// How much of a table is built at a time, in a row built ahead
    /// (RowSlices): as many rows as a block of words takes, and at first
    /// fewer, for the box comes with them.
    struct Slices {
        let count: Int
        private let first: Int, each: Int

        /// Of the text alone: how many rows it has is not worth reading it
        /// for. One for a block that is no table, or whose pictures and links
        /// of code or bold words leave it to MarkdownUI, which draws it whole.
        init(_ block: MarkdownBlock) {
            var lines = 1, bars = 0
            if block.kind == .prose, PlainTable.isWritten(as: block.text), !["![", "[`", "[*", "[~"].contains(where: block.text.contains) {
                for u in block.text.utf8 {
                    if u == UInt8(ascii: "\n") { lines += 1 }
                    if u == UInt8(ascii: "|"), lines == 1 { bars += 1 }
                }
            }
            let columns = max(1, bars - 1)
            first = max(1, 8 / columns)
            each = max(1, 12 / columns)
            // Its second line is not a row.
            count = 1 + (max(0, lines - 1 - first) + each - 1) / each
        }

        /// How many rows are there with the first `n` slices.
        func rows(_ n: Int) -> Int { first + (n - 1) * each }
    }
}

struct PlainTableView: View {
    let table: PlainTable
    /// Only the first ones, of a table built a few rows at a time.
    var rows: Int?
    var narrowest: CGFloat = PlainTableLayout.narrowest
    /// How many icons came after it was first drawn.
    @State private var came = 0

    var body: some View {
        if table.sites.isEmpty {
            page
        } else {
            page.task { await Favicons.shared.fetch(table.sites) { came += 1 } }
        }
    }

    private var page: some View {
        let shown = min(rows ?? .max, table.rows.count), columns = table.alignments.count
        return PlainTableLayout(columns: columns, rows: shown, alignments: table.alignments, longest: table.longest, narrowest: narrowest) {
            ForEach(0..<shown * columns, id: \.self) { i in cell(i, table.alignments[i % columns]) }
            ForEach(0..<max(0, shown - 1), id: \.self) { _ in ReplyLook.rule.frame(height: 0.7) }
        }
    }

    /// The lines of a cell that wraps are where its column is. A few
    /// characters never wrap, and are drawn where they always were: aligned,
    /// they'd move by a part of a pixel.
    @ViewBuilder private func cell(_ i: Int, _ alignment: MarkdownTableModel.ColumnAlignment) -> some View {
        let words = table.rows[i / table.alignments.count][i % table.alignments.count]
        let cell = text(i, words).lineSpacing(3).modifier(CodeBoxes(shown: InlineCodeBox.isIn(words)))
        if alignment != .leading, words.characters.count > 10 {
            cell.multilineTextAlignment(alignment == .center ? .center : .trailing)
        } else {
            cell
        }
    }

    private func text(_ i: Int, _ words: AttributedString) -> Text {
        guard let pieces = table.icons[i] else { return InlineCodeBox.text(words) }
        _ = came
        return PlainProse.text(pieces)
    }
}

/// Each column as wide as its widest cell, each row as high as its highest;
/// a point round the table and between its columns, and a line between its
/// rows, as wide as the table. A Grid says the same, for half as much again
/// as the words themselves take (PM-461). Its views: the cells, a row after
/// another, then the lines.
///
/// A table that needs more than there is wraps its cells: the widest columns
/// give way first, down to one width they share, until it fits. None gets
/// under `narrowest` or its longest word; what needs more even then says so
/// (its ideal width), and scrolls sideways (ScrollsIfWide). Cells had one
/// line each before, so a sentence in one made the table many screens wide
/// (Discord: 许浩然).
struct PlainTableLayout: Layout {
    let columns: Int, rows: Int
    let alignments: [MarkdownTableModel.ColumnAlignment]
    let longest: [CGFloat]
    var narrowest = Self.narrowest
    /// Round the words of a cell, and how narrow it may be with it.
    static let padding = EdgeInsets(top: 10.9, leading: 11.5, bottom: 7.6, trailing: 11.5), side = padding.leading, least: CGFloat = 40
    /// How narrow a column of words that wrap may get.
    static let narrowest: CGFloat = 119

    /// The table with its cells in so much width.
    struct Fit {
        var words: [CGSize] = []
        /// How far down each cell's first line stands.
        var bases: [CGFloat] = []
        var widths: [CGFloat]
        var heights: [CGFloat] = []

        private func cells(_ row: Int) -> Range<Int> { min(row * widths.count, words.count)..<min((row + 1) * widths.count, words.count) }

        /// The first lines of a row stand on one line, code's smaller letters too.
        func base(_ row: Int) -> CGFloat { bases[cells(row)].max() ?? 0 }

        mutating func setHeights(_ rows: Int) {
            heights = (0..<rows).map { r in
                let line = base(r), room = PlainTableLayout.padding.top + PlainTableLayout.padding.bottom
                return cells(r).reduce(0) { max($0, line - bases[$1] + words[$1].height + room) }
            }
        }
    }

    struct Cache {
        /// Every cell on a line of its own.
        var natural: Fit
        /// The last one asked for that wraps.
        var wrapped: Fit?
    }

    func makeCache(subviews: Subviews) -> Cache {
        var fit = Fit(widths: Array(repeating: Self.least, count: columns))
        fit.words.reserveCapacity(columns * rows)
        fit.bases.reserveCapacity(columns * rows)
        for i in 0..<min(columns * rows, subviews.count) {
            let cell = subviews[i].dimensions(in: .unspecified)
            fit.words.append(CGSize(width: cell.width, height: cell.height))
            fit.bases.append(cell[VerticalAlignment.firstTextBaseline])
            fit.widths[i % columns] = max(fit.widths[i % columns], cell.width + 2 * Self.side)
        }
        fit.setHeights(rows)
        return Cache(natural: fit)
    }

    func updateCache(_ cache: inout Cache, subviews: Subviews) { cache = makeCache(subviews: subviews) }

    /// The columns of a table as wide as `room`, or as near to it as `least`
    /// lets them, from what each needs to have its cells on one line.
    static func widths(_ natural: [CGFloat], least: [CGFloat], room: CGFloat) -> [CGFloat] {
        let room = room - CGFloat(natural.count + 1)
        // Not for the last bit of a sum.
        guard natural.reduce(0, +) > room + 0.01 else { return natural }
        func upTo(_ cap: CGFloat) -> [CGFloat] { zip(natural, least).map { min($0, max($1, cap)) } }
        var low: CGFloat = 0, high = max(0, room)
        for _ in 0..<16 {
            let cap = (low + high) / 2
            if upTo(cap).reduce(0, +) > room { high = cap } else { low = cap }
        }
        return upTo(low)
    }

    /// `room` nil: as narrow as the table gets.
    private func fit(_ room: CGFloat?, subviews: Subviews, cache: inout Cache) -> Fit {
        let widths = Self.widths(cache.natural.widths, least: longest.map { max(narrowest, $0 + 2 * Self.side) }, room: room ?? 0)
        if widths == cache.natural.widths { return cache.natural }
        if let wrapped = cache.wrapped, wrapped.widths == widths { return wrapped }
        var fit = cache.natural
        fit.widths = widths
        for i in 0..<fit.words.count {
            let inside = widths[i % columns] - 2 * Self.side
            if fit.words[i].width > inside + 0.01 {
                let cell = subviews[i].dimensions(in: ProposedViewSize(width: inside, height: nil))
                fit.words[i] = CGSize(width: cell.width, height: cell.height)
                fit.bases[i] = cell[VerticalAlignment.firstTextBaseline]
            }
        }
        fit.setHeights(rows)
        cache.wrapped = fit
        return fit
    }

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout Cache) -> CGSize {
        let fit = fit(proposal.width, subviews: subviews, cache: &cache)
        return CGSize(width: fit.widths.reduce(0, +) + CGFloat(columns + 1), height: fit.heights.reduce(0, +) + CGFloat(rows + 1))
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout Cache) {
        let fit = fit(proposal.width, subviews: subviews, cache: &cache)
        // Half a pixel goes up or down by the last bit of a sum: added up in
        // this order, here and above, it goes where a Grid has it.
        var y: CGFloat = 0
        for r in 0..<rows {
            var x: CGFloat = 0
            let base = fit.base(r)
            for c in 0..<columns where r * columns + c < fit.words.count {
                let i = r * columns + c
                let words = fit.words[i], cell = max(Self.least, words.width + 2 * Self.side)
                let aside: CGFloat = switch alignments[c] {
                case .leading: 0
                case .center: (fit.widths[c] - cell) / 2
                case .trailing: fit.widths[c] - cell
                }
                let wraps = cache.natural.words[i] != words
                subviews[i].place(at: CGPoint(x: bounds.minX + 1 + x + aside + Self.side, y: bounds.minY + 1 + y + Self.padding.top + base - fit.bases[i]),
                                  proposal: wraps ? ProposedViewSize(width: fit.widths[c] - 2 * Self.side, height: nil) : .unspecified)
                x += fit.widths[c]
                x += 1
            }
            y += fit.heights[r]
            let line = columns * rows + r
            if r < rows - 1, line < subviews.count {
                let side = Self.side + 1
                subviews[line].place(at: CGPoint(x: bounds.minX + side, y: bounds.minY + 1 + y), proposal: ProposedViewSize(width: bounds.width - 2 * side, height: 1))
            }
            y += 1
        }
    }
}
