import SwiftUI

/// A row of the + menu.
struct SimplePlusRow: Identifiable {
    let title: LocalizedStringKey
    let icon: AstraIcon
    var disabled = false
    /// Starts a group of its own, under a line.
    var startsGroup = false
    let action: () -> Void
    let id = UUID()
}

/// The + menu as it was opened: its rows, and the line its foot stands on.
struct SimplePlusMenu {
    let rows: [SimplePlusRow]
    let foot: CGFloat
}

/// + in a composer. Its menu is a card of ours and not the system's: that one
/// packs its rows closer and keeps clear of the composer it was opened from.
struct SimplePlusButton: View {
    let nav: SimpleNav
    /// Read as it opens, so the rows are the current ones.
    let rows: () -> [SimplePlusRow]
    @State private var foot: CGFloat = 0

    var body: some View {
        Button {
            Haptics.selection()
            // From the button's foot to a little below the composer's.
            nav.plus = SimplePlusMenu(rows: rows(), foot: foot + 13.5)
        } label: {
            SimpleRoundGlyph { AstraGlyph(.plus, size: 22) }
        }
        .buttonStyle(.pressable)
        .onGeometryChange(for: CGFloat.self) { $0.frame(in: .global).maxY } action: { foot = $0 }
        .accessibilityLabel("Attach")
        .accessibilityIdentifier("simplePlus")
    }
}

/// Where the + menu is drawn: over every page, so its card can lie on the
/// composer it came from. A tap beside it puts it away.
struct SimplePlusOverlay: View {
    let nav: SimpleNav
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private static let width: CGFloat = 250

    var body: some View {
        GeometryReader { geo in
            ZStack(alignment: .bottomLeading) {
                if let menu = nav.plus {
                    let under = max(8, geo.frame(in: .global).maxY - menu.foot)
                    Color.clear
                        .contentShape(Rectangle())
                        .onTapGesture { nav.plus = nil }
                        .accessibilityHidden(true)
                    SimplePlusCard(rows: menu.rows) { nav.plus = nil }
                        .frame(width: Self.width)
                        .padding(.leading, SimpleMetrics.gutter)
                        .padding(.bottom, under)
                        .transition(reduceMotion ? AnyTransition.opacity
                            : AnyTransition.scale(scale: 0.3, anchor: Self.origin(menu.rows, under: under)).combined(with: .opacity))
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .bottomLeading)
            .animation(reduceMotion ? .easeOut(duration: 0.15) : .spring(duration: 0.3, bounce: 0.12), value: nav.plus == nil)
        }
        .ignoresSafeArea()
    }

    /// The middle of the button it grows from, as a point of the card with
    /// its margins.
    private static func origin(_ rows: [SimplePlusRow], under: CGFloat) -> UnitPoint {
        let height = SimplePlusCard.height(rows)
        return UnitPoint(x: 44 / (width + SimpleMetrics.gutter), y: (height - 31) / (height + under))
    }
}

private struct SimplePlusCard: View {
    let rows: [SimplePlusRow]
    let close: () -> Void
    @Namespace private var glassSpace
    @ScaledMetric(relativeTo: .title3) private var icon: CGFloat = 26

    private static let row: CGFloat = 52
    private static let line: CGFloat = 13
    private static let inset: CGFloat = 8

    static func height(_ rows: [SimplePlusRow]) -> CGFloat {
        CGFloat(rows.count) * row + CGFloat(rows.filter(\.startsGroup).count) * line + 2 * inset
    }

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 34, style: .continuous)
        VStack(spacing: 0) {
            ForEach(rows) { r in
                if r.startsGroup {
                    SimplePalette.menuLine.frame(height: 0.6)
                        .padding(.horizontal, 24)
                        .frame(height: Self.line)
                }
                Button {
                    Haptics.selection()
                    close()
                    r.action()
                } label: {
                    HStack(spacing: 15.5) {
                        AstraGlyph(r.icon, size: min(icon, 44))
                        Text(r.title).font(.title3).lineLimit(1)
                        Spacer(minLength: 0)
                    }
                    .foregroundStyle(SimplePalette.ink)
                    .padding(.horizontal, 22.5)
                    .frame(minHeight: Self.row)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.pressable)
                .disabled(r.disabled)
                .opacity(r.disabled ? 0.35 : 1)
            }
        }
        .padding(.vertical, Self.inset)
        .composerGlassPiece(shape, id: "plusMenu", in: glassSpace, tint: SimplePalette.menu)
        .background { shape.fill(SimplePalette.menu).shadow(color: .black.opacity(0.17), radius: 23, y: 14) }
        .contentShape(shape)
        .accessibilityElement(children: .contain)
        .accessibilityAddTraits(.isModal)
        .accessibilityAction(.escape, close)
        .accessibilityIdentifier("simplePlusMenu")
    }
}
