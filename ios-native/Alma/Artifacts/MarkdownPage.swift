// A Markdown file in the preview. All of its blocks used to be laid out in one
// pass on the main thread, and one of more than 24,000 bytes showed only its
// head (postmortem/493). Here the file is cut into rows and read off the main
// thread, and only the rows on screen are laid out, so all of it reads in place.

import SwiftUI

struct MarkdownPage: View {
    let text: String
    @State private var rows: [Row]?
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 0) {
                ForEach(rows ?? []) { row in
                    MarkdownBlockRow(block: row.block, live: false, tail: 0).equatable()
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.top, row.id == 0 ? 0 : row.goesOn ? itemGap : 10)
                }
            }
            .modifier(LoopbackOpensOnComputer())
            .padding(.horizontal, Theme.Spacing.gutter)
            .padding(.vertical, 12)
        }
        .task(id: Cut(text: text, type: typeSize)) {
            let cut = await Self.cut(text)
            // What shows first is read before it shows, the rest before it is
            // scrolled to.
            await Self.read(cut.prefix(Self.first), typeSize: typeSize)
            guard !Task.isCancelled else { return }
            rows = cut
            await Self.read(cut.dropFirst(Self.first).prefix(Self.most), typeSize: typeSize)
        }
    }

    private struct Cut: Equatable {
        let text: String
        let type: DynamicTypeSize
    }

    /// Between two items of a list, as PlainProse and Theme.alma have it.
    private var itemGap: CGFloat { (round(typeSize.markdownBody) * 0.25).rounded() }

    /// About two screens of blocks.
    private static let first = 12
    /// No more than the caches hold beside a chat's own.
    private static let most = 400

    struct Row: Identifiable, Equatable, Sendable {
        let id: Int
        let block: MarkdownBlock
        /// Goes on with the list in the row before it.
        var goesOn = false
    }

    /// The file's blocks, as a reply has them, cut small enough that no row
    /// takes a frame of its own: a very long one (a data dump in one fence)
    /// as in the full-text sheet, a long list between its items.
    nonisolated static func cut(_ text: String) async -> [Row] {
        var out: [Row] = []
        func add(_ block: MarkdownBlock) {
            for (n, part) in (block.kind == .prose ? parts(block.text) : [block.text]).enumerated() {
                out.append(Row(id: out.count, block: MarkdownBlock(id: out.count, text: part, kind: block.kind), goesOn: n > 0))
            }
        }
        for block in MarkdownSplitter.split(text) {
            if block.text.utf8.count > LongText.cap / 2, block.kind == .prose || block.kind == .code {
                for piece in LongText.pieces(block.text) { MarkdownSplitter.split(piece).forEach(add) }
            } else {
                add(block)
            }
        }
        return out
    }

    /// Reads the rows' words into the caches their views look in first.
    nonisolated static func read(_ rows: ArraySlice<Row>, typeSize: DynamicTypeSize) async {
        for row in rows where row.block.kind == .prose {
            if Task.isCancelled { return }
            _ = MarkdownCache.hasLink(row.block.text)
            if PlainTable.block(row.block.text, typeSize: typeSize) == nil,
               PlainProse.read(row.block.text, typeSize: typeSize) == nil {
                _ = MarkdownCache.content(row.block.text)
            }
        }
    }

    /// `items`, and item by item where a tag stands among the words: PlainProse
    /// leaves those to the slow reader, which then has the one item to lay out.
    nonisolated private static func parts(_ block: String) -> [String] {
        items(block).flatMap { hasTag($0) ? items($0, size: 1) : [$0] }
    }

    nonisolated static func hasTag(_ text: String) -> Bool {
        var opened = false
        for byte in text.utf8 {
            if opened, byte == UInt8(ascii: "/") || byte == UInt8(ascii: "!") || (byte | 0x20) >= UInt8(ascii: "a") && (byte | 0x20) <= UInt8(ascii: "z") { return true }
            opened = byte == UInt8(ascii: "<")
        }
        return false
    }

    /// A long list in parts of about `size` bytes, each beginning with one of
    /// its outermost items; what stands over the list goes with the first.
    /// The whole block for anything it can't be sure of: a line that is
    /// neither an item nor under one, another list's marker, numbers that
    /// don't count up by one (Markdown counts for itself) or are wide enough
    /// to move the words over.
    nonisolated static func items(_ block: String, size: Int = 800) -> [String] {
        guard block.utf8.count > size * 3 / 2 else { return [block] }
        let lines = block.split(separator: "\n", omittingEmptySubsequences: false)
        var starts: [Int] = [], last: Item?
        for (n, line) in lines.enumerated() {
            if let item = Item(line) {
                if let number = item.number {
                    // Under words, only a list from 1 is a list.
                    guard number < 100, last.map({ $0.number == number - 1 }) ?? (n == 0 || number == 1) else { return [block] }
                }
                guard last == nil || last?.marker == item.marker else { return [block] }
                last = item
                starts.append(n)
            } else if last != nil {
                guard line.isEmpty || line.hasPrefix("  ") || line.hasPrefix("\t") else { return [block] }
            } else if let head = line.first, "< \t|".contains(head) {
                return [block]
            }
        }
        guard starts.count > 1 else { return [block] }
        var out: [String] = [], from = 0, at = 0, bytes = 0
        for next in starts.dropFirst() {
            bytes += lines[at..<next].reduce(0) { $0 + $1.utf8.count + 1 }
            at = next
            guard bytes >= size else { continue }
            out.append(lines[from..<next].joined(separator: "\n"))
            from = next
            bytes = 0
        }
        out.append(lines[from...].joined(separator: "\n"))
        return out
    }

    /// An item of the outermost list, by what its line starts with.
    private struct Item {
        let marker: Character
        var number: Int?

        nonisolated init?(_ line: Substring) {
            guard let first = line.first else { return nil }
            if "-*+".contains(first) {
                guard line.dropFirst().first == " " else { return nil }
                marker = first
            } else {
                let digits = line.prefix { $0.isASCII && $0.isNumber }
                let rest = line.dropFirst(digits.count)
                guard !digits.isEmpty, digits.count < 10, let end = rest.first, end == "." || end == ")",
                      rest.dropFirst().first == " " else { return nil }
                marker = end
                number = Int(digits)
            }
        }
    }
}
