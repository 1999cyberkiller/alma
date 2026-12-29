import SwiftUI

/// Scroll both ways without losing the first row. Cells contain literal
/// text, including strings that look like formulas, links or Markdown.
struct SheetPreview: View {
    let sheet: DelimitedSheet
    let truncated: Bool
    @ScaledMetric(relativeTo: .subheadline) private var minimumCell: CGFloat = 76

    var body: some View {
        VStack(spacing: 0) {
            if sheet.clipped || truncated {
                Text("Truncated — the file is longer than this preview.")
                    .font(.caption).foregroundColor(.secondary).padding(10)
            }
            GeometryReader { geo in
                // Allow four short columns on a phone. Wider sheets and
                // larger text keep a readable width and scroll sideways.
                let width = max(minimumCell, geo.size.width / CGFloat(max(sheet.columns, 1)) - 20)
                ScrollView([.horizontal, .vertical]) {
                    LazyVStack(alignment: .leading, spacing: 0, pinnedViews: [.sectionHeaders]) {
                        Section {
                            ForEach(1..<max(1, sheet.rows.count), id: \.self) { i in
                                row(sheet.rows[i], header: false, width: width)
                                Divider()
                            }
                        } header: {
                            if let first = sheet.rows.first {
                                row(first, header: true, width: width)
                                    .background(SimplePalette.ground)
                            }
                        }
                    }
                }
            }
            .accessibilityIdentifier("filePreview.table")
        }
    }

    private func row(_ cells: [String], header: Bool, width: CGFloat) -> some View {
        HStack(alignment: .top, spacing: 0) {
            ForEach(0..<sheet.columns, id: \.self) { col in
                Text(verbatim: col < cells.count ? cells[col] : "")
                    .font(.subheadline.weight(header ? .semibold : .regular))
                    .monospacedDigit()
                    .frame(width: width, alignment: .leading)
                    .fixedSize(horizontal: false, vertical: true)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 12)
            }
        }
    }
}
