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

/// A menu as it was opened: the + one stands with its foot on a line, a
/// held tab's over the tabs.
struct SimplePlusMenu {
    let rows: [SimplePlusRow]
    var foot: CGFloat = 0
    var tab: SimpleTab? = nil

    static let width: CGFloat = 250
    static let row: CGFloat = 52
    static let line: CGFloat = 13
    static let inset: CGFloat = 8

    var height: CGFloat { CGFloat(rows.count) * Self.row + CGFloat(rows.filter(\.startsGroup).count) * Self.line + 2 * Self.inset }

    /// The row `up` points above its foot.
    func row(at up: CGFloat) -> SimplePlusRow? {
        var low = Self.inset
        for r in rows.reversed() {
            if up >= low, up < low + Self.row { return r.disabled ? nil : r }
            low += Self.row + (r.startsGroup ? Self.line : 0)
        }
        return nil
    }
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

/// Where a menu is drawn: over every page, so its card can lie on the
/// composer it came from. A tap beside it puts it away.
struct SimplePlusOverlay: View {
    let nav: SimpleNav
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        GeometryReader { geo in
            ZStack(alignment: .bottomLeading) {
                if let menu = nav.plus {
                    let tabs = max(8, BottomLine.homeInset) + SimpleMetrics.tabHeight
                    let under = menu.tab == nil ? max(8, geo.frame(in: .global).maxY - menu.foot) : tabs + SimpleTabBar.over
                    // The middle of what it grows from.
                    let x = menu.tab.map { geo.size.width * CGFloat($0.index + 1) / CGFloat(SimpleTab.allCases.count + 1) } ?? 44
                    let y = menu.tab == nil ? under + 31 : tabs - SimpleMetrics.tabHeight / 2
                    let left = min(max(SimpleMetrics.gutter, x - 44), geo.size.width - SimplePlusMenu.width - SimpleMetrics.gutter)
                    (menu.tab == nil ? Color.clear : SimplePalette.page.opacity(0.65))
                        .contentShape(Rectangle())
                        .onTapGesture { nav.plus = nil }
                        .accessibilityHidden(true)
                        .transition(.opacity)
                    SimplePlusCard(menu: menu, nav: nav)
                        .frame(width: SimplePlusMenu.width)
                        .padding(.leading, left)
                        .padding(.bottom, under)
                        .transition(reduceMotion ? AnyTransition.opacity
                            : AnyTransition.scale(scale: 0.3, anchor: UnitPoint(x: x / (left + SimplePlusMenu.width), y: 1 - y / (menu.height + under)))
                                .combined(with: .opacity))
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .bottomLeading)
            .animation(reduceMotion ? .easeOut(duration: 0.15) : .spring(duration: 0.3, bounce: 0.12), value: nav.plus == nil)
        }
        .ignoresSafeArea()
    }
}

private struct SimplePlusCard: View {
    let menu: SimplePlusMenu
    let nav: SimpleNav
    @Namespace private var glassSpace
    @ScaledMetric(relativeTo: .title3) private var icon: CGFloat = 26

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 34, style: .continuous)
        VStack(spacing: 0) {
            ForEach(menu.rows) { r in
                if r.startsGroup {
                    SimplePalette.menuLine.frame(height: 0.6)
                        .padding(.horizontal, 24)
                        .frame(height: SimplePlusMenu.line)
                }
                Button {
                    Haptics.selection()
                    nav.plus = nil
                    r.action()
                } label: {
                    HStack(spacing: 15.5) {
                        AstraGlyph(r.icon, size: min(icon, 44))
                        Text(r.title).font(.title3).lineLimit(1)
                        Spacer(minLength: 0)
                    }
                    .foregroundStyle(SimplePalette.ink)
                    .padding(.horizontal, 22.5)
                    .frame(minHeight: SimplePlusMenu.row)
                    .background {
                        if nav.pointed == r.id { Capsule().fill(Color.primary.opacity(0.1)).padding(.horizontal, 8).padding(.vertical, 2) }
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.pressable)
                .disabled(r.disabled)
                .opacity(r.disabled ? 0.35 : 1)
            }
        }
        .padding(.vertical, SimplePlusMenu.inset)
        .composerGlassPiece(shape, id: "plusMenu", in: glassSpace, tint: SimplePalette.menu)
        .background { shape.fill(SimplePalette.menuGround).shadow(color: .black.opacity(0.17), radius: 23, y: 14) }
        .contentShape(shape)
        .accessibilityElement(children: .contain)
        .accessibilityAddTraits(.isModal)
        .accessibilityAction(.escape) { nav.plus = nil }
        .accessibilityIdentifier("simplePlusMenu")
    }
}
