import SwiftUI

/// The same attachment surface for a sent file, a reply and a Works row.
/// Keep a long file name readable without pushing its type off the card.
struct AttachmentCardLayout<Icon: View, Title: View, Facts: View>: View {
    let icon: Icon
    let title: Title
    let facts: Facts

    var body: some View {
        HStack(spacing: 16) {
            icon
                .frame(width: 36, height: 36)
                .background(SimplePalette.tile, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
            VStack(alignment: .leading, spacing: 3) {
                title
                    .foregroundColor(SimplePalette.ink)
                    .lineLimit(2)
                    .truncationMode(.middle)
                    .multilineTextAlignment(.leading)
                facts
                    .foregroundColor(SimplePalette.secondary)
                    .lineLimit(1)
                    .minimumScaleFactor(0.85)
            }
            Spacer(minLength: 0)
        }
        .padding(20)
        .background(SimplePalette.ground, in: RoundedRectangle(cornerRadius: 24, style: .continuous))
        .contentShape(RoundedRectangle(cornerRadius: 24, style: .continuous))
    }
}
