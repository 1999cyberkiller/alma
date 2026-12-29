/// A bounded preview of a CSV or TSV file. Keep the source unchanged for
/// copying, sharing and inspecting sheets wider than the preview.
struct DelimitedSheet: Sendable {
    let rows: [[String]]
    let columns: Int
    let clipped: Bool

    static func separator(forExtension ext: String) -> Character? {
        switch ext.lowercased() {
        case "csv": ","
        case "tsv": "\t"
        default: nil
        }
    }

    init(_ text: String, separator: Character, maxRows: Int = 2000, maxColumns: Int = 40) {
        var result: [[String]] = []
        var row: [String] = []
        var field = ""
        var quoted = false
        var started = false
        var cut = false
        var cursor = text.startIndex
        if text.first == "\u{FEFF}" { text.formIndex(after: &cursor) }

        func appendField() {
            // A pasted log or base64 field must not create a screen-sized
            // text layer. The entire value remains available in Source.
            if row.count == maxColumns {
                cut = true
            } else if field.utf8.count > 2_048 {
                row.append(String(field.prefix(512)) + "…")
                cut = true
            } else {
                row.append(field)
            }
            field = ""
            started = false
        }
        while cursor < text.endIndex {
            if result.count >= maxRows { cut = true; break }
            let ch = text[cursor]
            text.formIndex(after: &cursor)
            if quoted {
                if ch != "\"" { field.append(ch) }
                else if cursor < text.endIndex, text[cursor] == "\"" {
                    field.append("\"")
                    text.formIndex(after: &cursor)
                } else { quoted = false }
            } else if ch == "\"", !started {
                started = true
                quoted = true
            } else if ch == separator {
                appendField()
            } else if ch == "\n" || ch == "\r\n" || ch == "\r" {
                appendField()
                result.append(row)
                row = []
            } else {
                started = true
                field.append(ch)
            }
        }
        if started || !row.isEmpty {
            appendField()
            result.append(row)
        }
        rows = result
        columns = result.map(\.count).max() ?? 0
        clipped = cut
    }
}
