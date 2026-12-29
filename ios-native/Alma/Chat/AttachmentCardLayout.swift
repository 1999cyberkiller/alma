import SwiftUI

/// The same attachment surface for a sent file, a reply and a Works row.
/// Keep a long file name readable without pushing its type off the card.
struct AttachmentCardLayout<Icon: View, Title: View, Facts: View>: View {
    let tint: Color?
    let icon: Icon
    let title: Title
    let facts: Facts

    var body: some View {
        HStack(spacing: 0) {
            icon
                .frame(width: 36, height: 36)
                .background(tint?.opacity(0.09) ?? SimplePalette.ink.opacity(0.05), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                .padding(.trailing, 16)
            VStack(alignment: .leading, spacing: 3) {
                title
                    .foregroundColor(SimplePalette.ink)
                    .lineLimit(2)
                    .truncationMode(.middle)
                    .fixedSize(horizontal: false, vertical: true)
                    .multilineTextAlignment(.leading)
                facts
                    .foregroundColor(SimplePalette.secondary)
                    .lineLimit(1)
                    .minimumScaleFactor(0.85)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(20)
        .background(SimplePalette.attachment, in: RoundedRectangle(cornerRadius: 24, style: .continuous))
        .contentShape(RoundedRectangle(cornerRadius: 24, style: .continuous))
    }
}
