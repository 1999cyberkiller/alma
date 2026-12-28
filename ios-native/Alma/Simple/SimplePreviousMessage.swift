import SwiftUI

/// Kept out of the page's body: scrolling across a prompt should update
/// this button alone, without laying out the input field again.
struct SimplePreviousMessage: View {
    let marks: [TurnRailMark]
    let reading: TurnRailReading
    let jump: (String) -> Void

    var body: some View {
        if let i = reading.previous, marks.indices.contains(i) {
            Button {
                Haptics.selection()
                jump(marks[i].id)
            } label: {
                HStack(spacing: 6) {
                    AstraGlyph(.arrowRight, size: 20, turn: .degrees(-90))
                    Text("Previous message").font(.footnote.weight(.semibold))
                }
                .foregroundStyle(SimplePalette.ink)
                .padding(.horizontal, 14)
                .frame(minHeight: 40)
                .floatingChrome(Capsule(), interactive: false)
                .frame(minHeight: 44)
                .contentShape(Capsule())
            }
            .buttonStyle(.pressable)
            .padding(.top, 8)
            .accessibilityIdentifier("simplePreviousMessage")
        }
    }
}
