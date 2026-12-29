import MarkdownUI
import SwiftUI

/// A paragraph, a heading or a list of text, read once and drawn straight
/// from it (PM-453), as PlainTable is for tables.
///
/// MarkdownUI lays a list out twice over: each item is a label with a stack
/// of its own inside, every stack keeps the margins its rows report back, and
/// a numbered list its widest number, and each of those is a second pass. Its
/// paragraphs read their style from five places and look for pictures in a
/// task of their own. A list of eight lines took as long as a frame lasts,
/// each time one scrolled in. Here it is one layout with a Text a line.
/// Anything with more than text in it (a picture, a formula, a check box,
/// HTML, code of several lines) is MarkdownUI's as before.
final class PlainProse {
    enum Marker: Equatable {
        case disc, circle, square
        case number(Int)
    }

    /// The icon of a site, then the words up to the next one.
    struct Piece {
        var site: String?
        var words: AttributedString
    }

    struct Row {
        /// One, without a site, unless it has links to the web.
        let pieces: [Piece]
        /// 1–6 for a heading.
        var heading = 0
        var marker: Marker?
        /// The lists it is in, outermost first.
        var lists: [Int] = []
        /// The quote it is in, and how many of the lists are round that.
        var quote: Int?
        var quoteAt = 0
        /// From the row above.
        var top: CGFloat = 0
        /// How tall the capitals of its biggest letters are.
        var capitals: CGFloat = 0
    }

    let rows: [Row]
    /// From a quote's first row to its last.
    let quotes: [ClosedRange<Int>]
    /// How many views they are drawn as: a text each, the markers and the
    /// quotes' bars.
    let views: Int
    /// The size of its text, as MarkdownUI rounds it.
    let size: CGFloat
    /// The size of a list's dots, as MarkdownUI rounds it.
    var dotSize: CGFloat { (size / 3).rounded() }
    /// Whose icons are in it.
    let sites: [String]
    /// Has a line of pages of words, selectable from the start (SelectionWait).
    let pages: Bool

    private init(rows: [Row], size: CGFloat, pages: Bool) {
        self.rows = rows
        quotes = Set(rows.compactMap(\.quote)).sorted().compactMap { q in
            rows.firstIndex { $0.quote == q }.map { $0...rows.lastIndex { $0.quote == q }! }
        }
        views = rows.count + rows.count { $0.marker != nil } + quotes.count
        self.size = size
        self.pages = pages
        sites = Array(Set(rows.flatMap { $0.pieces.compactMap(\.site) }))
    }

    /// The first Markdown Foundation reads takes it as long as a frame lasts,
    /// and so does the first with a picture, as a site's icon is; the next a
    /// hundredth of that. Read before a page has any.
    nonisolated static func warmUp() {
        Task.detached(priority: .utility) {
            _ = try? AttributedString(markdown: "**a** `b` ![](favicon://alma.now)[c](https://alma.now)", options: .init(interpretedSyntax: .full))
        }
    }

    private final class Read { let prose: PlainProse?; init(_ p: PlainProse?) { prose = p } }

    nonisolated(unsafe) private static let cache: NSCache<NSString, Read> = {
        let c = NSCache<NSString, Read>()
        c.countLimit = 1000
        return c
    }()

    /// Nil for a block MarkdownUI is to draw. `block`: a prose block of a
    /// reply that is no longer being written. On any thread: a page of many
    /// blocks reads them before it shows them (MarkdownPage).
    static func read(_ block: String, typeSize: DynamicTypeSize) -> PlainProse? {
        let key = "\(typeSize)\n\(block)" as NSString
        if let hit = cache.object(forKey: key) { return hit.prose }
        // As MarkdownUI writes it back: its links, pictures and formulas
        // already in Markdown's own words. Code of several lines it writes
        // back as words, straight under those of an item.
        let prose = block.contains("```") || block.contains("~~~") ? nil : make(MarkdownCache.written(block), size: typeSize.markdownBody)
        cache.setObject(Read(prose), forKey: key)
        return prose
    }

    /// Whether an item has nothing in it: Foundation leaves it out altogether.
    private static func hasEmptyItem(_ markdown: String) -> Bool {
        markdown.utf8.split(separator: UInt8(ascii: "\n")).contains { line in
            // Its marker and no more: "-", "2.", "- *".
            guard let last = line.last(where: { $0 != 32 && $0 != 9 }), "-*+.)".utf8.contains(last) else { return false }
            return line.split(whereSeparator: { $0 == 32 || $0 == 9 }).allSatisfy { word in
                if word.count == 1 { return "-*+".utf8.contains(word.first!) }
                return word.count <= 10 && ".)".utf8.contains(word.last!) && word.dropLast().allSatisfy { (48...57).contains($0) }
            }
        }
    }

    /// "[ ] " or "[x] ": a check box to MarkdownUI, words to Foundation.
    private static func isCheckBox(_ text: AttributedString) -> Bool {
        let head = Array(text.characters.prefix(4))
        return head.count >= 3 && head[0] == "[" && " xX".contains(head[1]) && head[2] == "]" && (head.count == 3 || head[3].isWhitespace)
    }

    /// Whether a link has code, bold, italic or struck through words in it,
    /// all of which Foundation forgets.
    static func hasMarkInLink(_ markdown: String) -> Bool {
        let s = Array(markdown.utf8), tick = UInt8(ascii: "`"), open = UInt8(ascii: "["), close = UInt8(ascii: "]")
        func isEscaped(_ i: Int) -> Bool {
            var n = 0
            while i - n - 1 >= 0, s[i - n - 1] == UInt8(ascii: "\\") { n += 1 }
            return n % 2 == 1
        }
        for i in s.indices.dropLast() where s[i] == close && s[i + 1] == UInt8(ascii: "(") {
            var depth = 1, marked = false, j = i - 1
            while j >= 0 {
                if s[j] == tick || s[j] == UInt8(ascii: "*") || s[j] == UInt8(ascii: "~"), !isEscaped(j) { marked = true }
                if s[j] == close, !isEscaped(j) { depth += 1 }
                if s[j] == open, !isEscaped(j) { depth -= 1 }
                if depth == 0 { break }
                j -= 1
            }
            if marked { return true }
        }
        return false
    }

    /// The text cut at its icons. Nil for more of them than a Text can nest
    /// (see LinkedText.maxGlyphs), or for icons alone.
    static func cut(_ text: AttributedString) -> [Piece]? {
        var out = [Piece(words: AttributedString())]
        for (image, range) in text.runs[\.imageURL] {
            guard let image else { out[out.count - 1].words += AttributedString(text[range]); continue }
            // MarkdownUI leaves out a picture in bold or struck through text.
            guard text[range].inlinePresentationIntent == nil else { continue }
            out.append(Piece(site: image.host, words: AttributedString()))
        }
        guard out.count <= LinkedText.maxGlyphs + 1, out.contains(where: { !$0.words.characters.isEmpty }) else { return nil }
        if out.count > 1, out[0].words.characters.isEmpty { out.removeFirst() }
        return out
    }

    /// The pieces as one text, with the icons there are.
    static func text(_ pieces: [Piece]) -> Text {
        if pieces.count == 1, pieces[0].site == nil { return InlineCodeBox.text(pieces[0].words) }
        var line = Text(verbatim: ""), run = AttributedString()
        for piece in pieces {
            if let site = piece.site {
                // One still to come has its room already.
                line = Text("\(line)\(InlineCodeBox.text(run))\(Image(uiImage: Favicons.shared.cached(site) ?? Favicons.blank))")
                run = piece.words
            } else {
                run += piece.words
            }
        }
        return Text("\(line)\(InlineCodeBox.text(run))")
    }

    static func make(_ markdown: String, size: CGFloat) -> PlainProse? {
        let markdown = CodeURL.unlinkCode(markdown)
        guard !hasEmptyItem(markdown),
              let whole = try? AttributedString(markdown: markdown, options: .init(interpretedSyntax: .full)) else { return nil }
        let marksInLinks = hasMarkInLink(markdown)
        var rows: [Row] = [], items: Set<Int> = []
        for (intent, range) in whole.runs[\.presentationIntent] {
            // Innermost first: the text's own block, then what it is in.
            guard let parts = intent?.components, let own = parts.first else { return nil }
            var heading = 0
            switch own.kind {
            case .paragraph: break
            case .header(let level): heading = level
            default: return nil
            }
            var lists: [Int] = [], marker: Marker?
            // [listItem, list] pairs, from the innermost, in one quote at most.
            var around = Array(parts.dropFirst()), quote: Int?, quoteAt = 0
            if let q = around.firstIndex(where: { $0.kind == .blockQuote }) {
                quoteAt = (around.count - 1 - q) / 2
                quote = around.remove(at: q).identity
            }
            guard around.count.isMultiple(of: 2) else { return nil }
            for i in stride(from: 0, to: around.count, by: 2) {
                guard case .listItem(let ordinal) = around[i].kind else { return nil }
                let ordered: Bool
                switch around[i + 1].kind {
                case .orderedList: ordered = true
                case .unorderedList: ordered = false
                default: return nil
                }
                lists.insert(around[i + 1].identity, at: 0)
                let isNew = items.insert(around[i].identity).inserted
                if i == 0 {
                    if isNew {
                        let depth = around.count / 2
                        marker = ordered ? .number(ordinal) : depth == 1 ? .disc : depth == 2 ? .circle : .square
                    }
                } else if isNew {
                    // A list that opens an item, with no words before it.
                    return nil
                }
            }
            guard heading == 0 || lists.isEmpty else { return nil }
            var text = AttributedString(whole[range])
            if marker != nil, isCheckBox(text) { return nil }
            let look = PlainLook(size: size * ReplyLook.scale(heading), strong: heading > 0)
            guard look.style(&text, marksInLinks: marksInLinks, breaks: true, icons: true), let pieces = cut(text) else { return nil }
            func part(_ heading: Int, _ lists: [Int]) -> ReplyLook.Part { heading > 0 ? .heading : lists.isEmpty ? .text : .item }
            let top = rows.last.map { ReplyLook.room(part($0.heading, $0.lists), part(heading, lists)) } ?? 0
            // All of it in code, it has the smaller letters only.
            let isCode = marker != nil && text.runs.allSatisfy { $0.backgroundColor != nil }
            let capitals = Allo.ui(ofSize: round(size * (isCode ? 0.9 : 1))).capHeight
            rows.append(Row(pieces: pieces, heading: heading, marker: marker, lists: lists, quote: quote, quoteAt: quoteAt, top: top, capitals: capitals))
        }
        let pages = markdown.utf8.count >= SelectionWait.pages && rows.contains { row in
            row.pieces.contains { $0.words.unicodeScalars.count >= SelectionWait.pages }
        }
        return rows.isEmpty ? nil : PlainProse(rows: rows, size: round(size), pages: pages)
    }
}

struct PlainProseView: View {
    let prose: PlainProse
    @Environment(\.citeMark) private var cite
    @Environment(\.agentFindMark) private var find
    @Environment(\.displayScale) private var scale
    /// How many icons came after it was first drawn.
    @State private var came = 0

    var body: some View {
        if prose.sites.isEmpty {
            page
        } else {
            page.task { await Favicons.shared.fetch(prose.sites) { came += 1 } }
        }
    }

    private var page: some View {
        SwiftUI.Group {
            if prose.rows.count == 1, prose.rows[0].marker == nil, prose.quotes.isEmpty {
                line(prose.rows[0])
            } else {
                PlainProseLayout(prose: prose, scale: scale) {
                    ForEach(prose.rows.indices, id: \.self) { i in
                        if let marker = prose.rows[i].marker { bullet(marker).foregroundStyle(prose.rows[i].quote == nil ? Color.primary : SimplePalette.secondary) }
                        line(prose.rows[i])
                    }
                    ForEach(prose.quotes, id: \.self) { _ in SimplePalette.cardEdge.accessibilityHidden(true) }
                }
            }
        }
        .sendRippleLeaf()
    }

    @ViewBuilder private func line(_ row: PlainProse.Row) -> some View {
        if row.heading == 0, cite != nil || find != nil {
            paragraph(row).citeMarkable { row.pieces.map { String($0.words.characters) }.joined() }
        } else {
            paragraph(row).modifier(CodeBoxes(shown: row.pieces.contains { InlineCodeBox.isIn($0.words) }))
        }
    }

    private func paragraph(_ row: PlainProse.Row) -> some View {
        (row.quote == nil ? words(row) : words(row).foregroundStyle(SimplePalette.secondary))
            .fixedSize(horizontal: false, vertical: true).lineSpacing(3)
    }

    private func words(_ row: PlainProse.Row) -> Text {
        if row.pieces.count > 1 || row.pieces[0].site != nil { _ = came }
        return PlainProse.text(row.pieces)
    }

    @ViewBuilder private func bullet(_ marker: PlainProse.Marker) -> some View {
        switch marker {
        case .number(let n): Text(verbatim: "\(n).").font(.allo(size: prose.size, weight: .semibold))
        case .disc: dot("circle.fill")
        case .circle: dot("circle")
        case .square: dot("square.fill")
        }
    }

    private func dot(_ name: String) -> some View {
        Image(systemName: name).font(.system(size: prose.dotSize)).accessibilityHidden(true)
    }
}

/// The rows under one another, each list's markers in a column of their own,
/// as wide as its widest. Its views: a row's marker, if it has one, then its
/// text; then the quotes' bars.
struct PlainProseLayout: Layout {
    let prose: PlainProse
    /// Pixels to a point.
    let scale: CGFloat
    /// Between a marker and its text, as in a Label.
    static let gap: CGFloat = 8
    /// From a quote's bar to its text.
    static let quote: CGFloat = 12

    struct Cache {
        /// Where each row's text starts, and its marker's size.
        var starts: [CGFloat] = []
        /// Where the marker before it does, and each quote's bar.
        var columns: [CGFloat] = [], bars: [CGFloat] = []
        var markers: [Int: CGSize] = [:]
        /// How far down a marker the line is that a Label puts at the same
        /// height as the text's: see `middle`.
        var middles: [Int: CGFloat] = [:]
    }

    /// Empty unless every row's views are there. iOS 17 at times asks with
    /// fewer of them, as a page is opened or scrolled, and reading the first
    /// one missing closed the app (postmortem/619).
    func makeCache(subviews: Subviews) -> Cache {
        guard subviews.count == prose.views else { return Cache() }
        let least = ReplyLook.column(prose.size)
        var cache = Cache(), widths: [Int: CGFloat] = [:], at = 0
        for (r, row) in prose.rows.enumerated() {
            if row.marker != nil, let list = row.lists.last {
                let marker = subviews[at].dimensions(in: .unspecified), size = CGSize(width: marker.width, height: marker.height)
                cache.markers[r] = size
                var width = size.width
                if case .number = row.marker {
                    width -= ReplyLook.numberTuck
                    cache.middles[r] = marker[VerticalAlignment.firstTextBaseline] - Allo.ui(ofSize: prose.size).capHeight / 2
                } else {
                    // A symbol says how tall the capitals beside it are in
                    // whole pixels.
                    let capitals = (Allo.ui(ofSize: prose.dotSize).capHeight * scale).rounded() / scale
                    cache.middles[r] = marker[VerticalAlignment.firstTextBaseline] - capitals / 2
                }
                widths[list] = max(widths[list] ?? least, width)
                at += 1
            }
            at += 1
        }
        func inset(_ lists: some Sequence<Int>) -> CGFloat { lists.reduce(0) { $0 + (widths[$1] ?? least) + Self.gap } }
        cache.starts = prose.rows.map { inset($0.lists) + ($0.quote == nil ? 0 : Self.quote) }
        cache.columns = zip(prose.rows, cache.starts).map { $1 - inset($0.lists.suffix(1)) }
        cache.bars = prose.quotes.map { inset(prose.rows[$0.lowerBound].lists.prefix(prose.rows[$0.lowerBound].quoteAt)) }
        return cache
    }

    func updateCache(_ cache: inout Cache, subviews: Subviews) { cache = makeCache(subviews: subviews) }

    /// Whether the rows can be laid out, `cache` read for these views.
    private func isWhole(_ subviews: Subviews, _ cache: inout Cache) -> Bool {
        guard subviews.count == prose.views else { return false }
        if cache.starts.count != prose.rows.count { cache = makeCache(subviews: subviews) }
        return true
    }

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout Cache) -> CGSize {
        guard isWhole(subviews, &cache) else { return .zero }
        var size = CGSize.zero, at = 0
        for (r, row) in prose.rows.enumerated() {
            if row.marker != nil { at += 1 }
            let text = subviews[at].dimensions(in: room(proposal.width, from: cache.starts[r])), out = out(r, text, cache)
            size.width = max(size.width, cache.starts[r] + text.width)
            size.height += row.top + out.above + text.height + out.below
            at += 1
        }
        // Thirds of a point add up to a hair more than they come to, which
        // is a pixel more once the row is rounded up to one.
        size.height = max(0, size.height - 1 / 4096)
        return size
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout Cache) {
        guard isWhole(subviews, &cache) else { return }
        var y = bounds.minY, at = 0, tops: [CGFloat] = [], ends: [CGFloat] = []
        for (r, row) in prose.rows.enumerated() {
            y += row.top
            tops.append(y)
            let start = cache.starts[r], marker = row.marker == nil ? nil : subviews[at]
            if marker != nil { at += 1 }
            let room = room(bounds.width, from: start), text = subviews[at].dimensions(in: room), out = out(r, text, cache)
            y += out.above
            subviews[at].place(at: CGPoint(x: bounds.minX + start, y: y), proposal: room)
            if let marker, let size = cache.markers[r], let half = cache.middles[r] {
                let number = if case .number = row.marker { true } else { false }
                marker.place(at: CGPoint(x: bounds.minX + (number ? cache.columns[r] : start - Self.gap - size.width), y: y + middle(r, text) - half), proposal: .unspecified)
            }
            y += text.height + out.below
            ends.append(y)
            at += 1
        }
        for (q, rows) in prose.quotes.enumerated() {
            let top = tops[rows.lowerBound]
            subviews[at + q].place(at: CGPoint(x: bounds.minX + cache.bars[q], y: top), proposal: ProposedViewSize(width: 2, height: ends[rows.upperBound] - top))
        }
    }

    /// Where a Label has the middle of its icon: half way up the capitals of
    /// the text's first line.
    private func middle(_ r: Int, _ text: ViewDimensions) -> CGFloat {
        text[VerticalAlignment.firstTextBaseline] - prose.rows[r].capitals / 2
    }

    /// How far a row's marker goes over its text, and under it when nothing
    /// else is in the item: a number beside code, whose letters are smaller.
    private func out(_ r: Int, _ text: ViewDimensions, _ cache: Cache) -> (above: CGFloat, below: CGFloat) {
        guard let size = cache.markers[r], let half = cache.middles[r] else { return (0, 0) }
        let top = middle(r, text) - half, row = prose.rows[r]
        var isAlone = true
        if r + 1 < prose.rows.count {
            let next = prose.rows[r + 1]
            isAlone = next.lists.count < row.lists.count || next.lists.count == row.lists.count && (next.marker != nil || next.lists != row.lists)
        }
        return (max(0, -top), isAlone ? max(0, top + size.height - text.height) : 0)
    }

    private func room(_ width: CGFloat?, from start: CGFloat) -> ProposedViewSize {
        ProposedViewSize(width: width.map { max(0, $0 - start) }, height: nil)
    }
}

/// The look of text read by Foundation: Theme.alma's `code` and `link`, and
/// MarkdownUI's own bold, italic and struck through.
struct PlainLook {
    /// Not rounded: MarkdownUI rounds once, at the end.
    let size: CGFloat
    var strong = false
    /// Whether the words are also to be measured away from SwiftUI
    /// (FullTable): their UIKit fonts are set beside its own.
    var measured = false

    /// False for more than text. `marksInLinks`: whether a link in it may have
    /// code or bold in its words; `breaks`: whether it may break its lines; `icons`:
    /// whether its links may have their sites' icons before them, which stay
    /// in the text as they are.
    func style(_ text: inout AttributedString, marksInLinks: Bool, breaks: Bool, icons: Bool = false) -> Bool {
        text.presentationIntent = nil
        for run in text.runs {
            if let image = run.imageURL {
                guard icons, image.scheme == "favicon", image.host != nil, run.link == nil,
                      text[run.range].characters.elementsEqual("\u{FFFC}") else { return false }
                continue
            }
            let intent = run.inlinePresentationIntent ?? [], isCode = intent.contains(.code)
            guard intent.isDisjoint(with: [.inlineHTML, .blockHTML]),
                  breaks || intent.isDisjoint(with: [.lineBreak, .softBreak]) else { return false }
            // Foundation forgets what a link's words are marked with: MarkdownUI's.
            if run.link != nil, marksInLinks { return false }
            setFont(&text, run.range, intent)
            if intent.contains(.strikethrough) { text[run.range].strikethroughStyle = .single }
            if run.link != nil {
                text[run.range].foregroundColor = ReplyLook.link
                text[run.range].underlineStyle = .single
            } else if isCode, let url = CodeURL.url(String(text[run.range].characters)), CodeURL.isMade(url) {
                text[run.range].link = url
                text[run.range].foregroundColor = Theme.Text.primary
                text[run.range].underlineStyle = Text.LineStyle(pattern: .solid, color: Theme.Text.secondary.opacity(0.5))
            }
            if isCode { text[run.range].backgroundColor = ReplyLook.codeFill }
            // Said in full above: read once more it would add to it.
            text[run.range].inlinePresentationIntent = nil
        }
        // Room for the boxes round code (InlineCodeBox): after it, and after the
        // word before it.
        for range in InlineCodeBox.ranges(text) {
            for end in [range.lowerBound, range.upperBound] where end > text.startIndex {
                let last = text.characters.index(before: end)
                guard !text.characters[last].isNewline, text.characters[last] != "\u{FFFC}" else { continue }
                text[last..<end].swiftUI.kern = ReplyLook.codeRoom
                if measured { text[last..<end].uiKit.kern = ReplyLook.codeRoom }
            }
        }
        return true
    }

    func setFont(_ text: inout AttributedString, _ range: Range<AttributedString.Index>, _ intent: InlinePresentationIntent) {
        text[range].font = font(intent)
        if measured {
            let code = intent.contains(.code)
            text[range].uiKit.font = ProseLook.font(size: round(size * (code ? 0.9 : 1)), bold: strong || intent.contains(.stronglyEmphasized),
                                                   italic: intent.contains(.emphasized), code: code)
        }
    }

    func font(_ intent: InlinePresentationIntent) -> Font {
        let code = intent.contains(.code)
        var font = code ? Font.system(size: round(size * 0.9), design: .monospaced) : .allo(size: round(size))
        if strong || intent.contains(.stronglyEmphasized) { font = font.weight(.semibold) }
        if intent.contains(.emphasized) { font = font.italic() }
        return font
    }
}

/// Inline code in a small box: rounded, with a thin edge, reaching a little
/// past its letters on both sides, one on each line it runs over.
enum InlineCodeBox {
    private typealias Fill = AttributeScopes.SwiftUIAttributes.BackgroundColorAttribute

    static func ranges(_ words: AttributedString) -> [Range<AttributedString.Index>] {
        words.runs[Fill.self].compactMap { fill, range in fill == nil ? nil : range }
    }

    static func isIn(_ words: AttributedString) -> Bool { words.runs.contains { $0[Fill.self] != nil } }

    /// The words with their code marked for CodeBoxes to draw. Its square
    /// fill stays on iOS 17, which has no text renderer.
    static func text(_ words: AttributedString) -> Text {
        guard #available(iOS 18.0, *), isIn(words) else { return Text(words) }
        // Side by side in one text: a Text inside another for each would
        // be too deep for a line with a lot of code (LinkedText.maxGlyphs).
        var parts = LocalizedStringKey.StringInterpolation(literalCapacity: 0, interpolationCount: words.runs.count)
        for (fill, range) in words.runs[Fill.self] {
            guard fill != nil else { parts.appendInterpolation(Text(AttributedString(words[range]))); continue }
            var code = AttributedString(words[range])
            code.backgroundColor = nil
            let last = code.characters.index(before: code.endIndex)
            if last > code.startIndex { parts.appendInterpolation(Text(AttributedString(code[..<last])).customAttribute(CodeRun(ends: false))) }
            parts.appendInterpolation(Text(AttributedString(code[last...])).customAttribute(CodeRun(ends: true)))
        }
        return Text(LocalizedStringKey(stringInterpolation: parts))
    }

    /// Round letters that stand from `left` to `right` on `baseline`.
    static func path(left: CGFloat, right: CGFloat, baseline: CGFloat, ascent: CGFloat, descent: CGFloat) -> Path {
        Path(roundedRect: CGRect(x: left - ReplyLook.codeRoom, y: baseline - ascent - 0.5,
                                 width: right - left + 2 * ReplyLook.codeRoom, height: ascent + descent + 1), cornerRadius: 6, style: .continuous)
    }

    @available(iOS 18.0, *)
    static func boxes(_ layout: Text.Layout) -> Path {
        var out = Path()
        for line in layout {
            var box: (left: CGFloat, right: CGFloat, bounds: Text.Layout.TypographicBounds)?
            func close() {
                if let b = box { out.addPath(path(left: b.left, right: b.right, baseline: b.bounds.origin.y, ascent: b.bounds.ascent, descent: b.bounds.descent)) }
                box = nil
            }
            for run in line {
                guard let code = run[CodeRun.self] else { close(); continue }
                let b = run.typographicBounds
                box = (min(box?.left ?? b.rect.minX, b.rect.minX), b.rect.maxX - (code.ends ? ReplyLook.codeRoom : 0), box?.bounds ?? b)
                if code.ends { close() }
            }
            close()
        }
        return out
    }

    /// For a text that is drawn by a renderer: under its letters.
    @available(iOS 18.0, *)
    static func draw(_ layout: Text.Layout, in ctx: inout GraphicsContext) {
        let all = boxes(layout)
        ctx.fill(all, with: .color(ReplyLook.codeFill))
        ctx.stroke(all, with: .color(ReplyLook.codeEdge), lineWidth: 1 / 3)
    }
}

/// `ends`: its last letter, and the room kept after it, is in this run.
@available(iOS 18.0, *)
struct CodeRun: TextAttribute { let ends: Bool }

/// Draws the boxes behind the words, which SwiftUI sets and draws as any text.
struct CodeBoxes: ViewModifier {
    let shown: Bool

    func body(content: Content) -> some View {
        if #available(iOS 18.0, *), shown {
            content.backgroundPreferenceValue(Text.LayoutKey.self) { texts in
                GeometryReader { page in
                    let boxes = texts.reduce(into: Path()) { path, text in
                        let at = page[text.origin]
                        path.addPath(InlineCodeBox.boxes(text.layout), transform: CGAffineTransform(translationX: at.x, y: at.y))
                    }
                    boxes.fill(ReplyLook.codeFill)
                    boxes.stroke(ReplyLook.codeEdge, lineWidth: 1 / 3)
                }
                .accessibilityHidden(true)
            }
        } else {
            content
        }
    }
}
