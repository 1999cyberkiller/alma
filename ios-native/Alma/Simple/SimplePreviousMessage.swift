import SwiftUI

struct SimplePreviousMessage: View {
    let reading: TurnRailReading
    let marks: [TurnRailMark]
    let jump: (String) -> Void

    var body: some View {
        Group {
            if let index = reading.previous, marks.indices.contains(index) {
                Button { Haptics.selection(); jump(marks[index].id) } label: {
                    HStack(spacing: 9) {
                        AstraGlyph(.arrowRight, size: 22, turn: .degrees(-90))
                        Text("Previous message").font(.allo(.footnote, weight: .semibold))
                    }
                    .foregroundStyle(SimplePalette.ink)
                    .padding(.horizontal, 13)
                    .frame(minHeight: 40)
                    .floatingChrome(Capsule(), interactive: false)
                    .frame(minHeight: 44)
                    .contentShape(Capsule())
                }
                .buttonStyle(.pressable)
                .accessibilityIdentifier("simplePreviousMessage")
                .padding(.top, 18)
                .transition(.opacity)
            }
        }
        .animation(.easeOut(duration: 0.16), value: reading.previous == nil)
    }
}
