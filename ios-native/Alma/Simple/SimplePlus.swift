import SwiftUI

/// A row of the + menu.
struct SimplePlusRow: Identifiable {
    let title: LocalizedStringKey
    let icon: AstraIcon
    var tint: Color? = nil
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
    var origin: CGFloat = SimpleMetrics.gutter
    var tab: SimpleTab? = nil
    var across = false

    static let width: CGFloat = 250
    static let row: CGFloat = 52
    static let line: CGFloat = 13
    static let inset: CGFloat = 8

    // Above a landscape keyboard, the normal list can be taller than
    // the visible page. Keep all actions available in one horizontal strip.
    private var count: CGFloat { CGFloat(max(1, rows.count)) }
    private var gaps: CGFloat { CGFloat(rows.filter(\.startsGroup).count) * Self.line + 2 * Self.inset }
    var tile: CGFloat { min(86, floor(476 / count)) }
    var width: CGFloat {
        if tab != nil { return 284 }
        return across ? tile * count + 2 * Self.inset : Self.width
    }

    /// Both the card and the drag use this edge, including when it has
    /// moved away from the center of an outer tab to stay on screen.
    func left(in available: CGFloat) -> CGFloat {
        let rightmost = available - width - SimpleMetrics.gutter
        guard let tab else { return min(max(SimpleMetrics.editingGutter, origin), rightmost) }
        let center = available * CGFloat(tab.index + 1) / CGFloat(SimpleTab.allCases.count + 1)
        return min(max(SimpleMetrics.gutter, center - width / 2), rightmost)
    }

    var rowHeight: CGFloat {
        if tab != nil { return 46 }
        guard foot > 0 else { return Self.row }
        return min(Self.row, max(36, floor((foot - 8 - gaps) / count)))
    }
    var height: CGFloat { across ? 86 : count * rowHeight + gaps }

    /// The item under a finger, measured from the card's bottom left.
    func row(at up: CGFloat, x: CGFloat = 0) -> SimplePlusRow? {
        guard x >= 0, x < width else { return nil }
        if across {
            guard up >= Self.inset, up < height - Self.inset, x >= Self.inset else { return nil }
            let i = Int((x - Self.inset) / tile)
            guard rows.indices.contains(i), !rows[i].disabled else { return nil }
            return rows[i]
        }
        var low = Self.inset
        for r in rows.reversed() {
            if up >= low, up < low + rowHeight { return r.disabled ? nil : r }
            low += rowHeight + (r.startsGroup ? Self.line : 0)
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
    @Environment(\.verticalSizeClass) private var vertical
    @State private var frame = CGRect.zero
    @GestureState private var touching = false
    @State private var tracking = false
    private let holdSlop: CGFloat = 10

    private func present(_ held: Bool) {
        guard nav.plus == nil else { return }
        if held { Haptics.impact(.medium) } else { Haptics.selection() }
        var menu = SimplePlusMenu(rows: rows(), foot: frame.maxY + 13.5, origin: frame.minX - 10)
        menu.across = vertical == .compact && menu.rowHeight < 44
        nav.plus = menu
    }

    /// A press can finish in the menu without a second tap. Use window
    /// coordinates because the overlay is outside the composer's layout.
    private var press: some Gesture {
        func point(_ g: DragGesture.Value) {
            guard tracking, let menu = nav.plus, menu.tab == nil else { return }
            // The card covers its own + button. Until the finger leaves
            // the hold area, the row under that button is not a choice.
            guard hypot(g.translation.width, g.translation.height) > holdSlop else {
                nav.point(at: -1)
                return
            }
            nav.point(at: menu.foot - g.location.y, x: g.location.x - menu.origin)
        }

        return DragGesture(minimumDistance: 0, coordinateSpace: .global)
            .updating($touching) { _, down, _ in down = true }
            .onChanged { point($0) }
            .onEnded { g in
                guard tracking else { return }
                point(g)
                nav.pickPointed()
            }
    }

    var body: some View {
        let opened = nav.plus != nil && nav.plus?.tab == nil
        Button {
            if !tracking { present(false) }
        } label: {
            SimpleRoundGlyph {
                AstraGlyph(.plus, size: 22, turn: .degrees(opened ? 45 : 0))
                    .animation(.spring(duration: 0.26, bounce: 0.22), value: opened)
            }
        }
        .buttonStyle(.pressable)
        .onGeometryChange(for: CGRect.self) { $0.frame(in: .global) } action: { frame = $0 }
        .simultaneousGesture(press)
        .simultaneousGesture(
            LongPressGesture(minimumDuration: 0.33, maximumDistance: holdSlop).onEnded { _ in
                guard nav.plus == nil else { return }
                tracking = true
                present(true)
            }
        )
        .onChange(of: touching) {
            if !touching {
                if tracking, nav.plus?.tab == nil { nav.point(at: -1) }
                tracking = false
            }
        }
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
                    let x = menu.tab.map { geo.size.width * CGFloat($0.index + 1) / CGFloat(SimpleTab.allCases.count + 1) } ?? (menu.origin + 28)
                    let y = menu.tab == nil ? under + 31 : tabs - SimpleMetrics.tabHeight / 2
                    let left = menu.left(in: geo.size.width)
                    (menu.tab == nil ? Color.clear : SimplePalette.page.opacity(0.65))
                        .padding(.bottom, menu.tab == nil ? 0 : under)
                        .contentShape(Rectangle())
                        .onTapGesture { nav.plus = nil }
                        .accessibilityHidden(true)
                        .transition(.opacity)
                    SimplePlusCard(menu: menu, nav: nav)
                        .frame(width: menu.width)
                        .padding(.leading, left)
                        .padding(.bottom, under)
                        .transition(reduceMotion ? AnyTransition.opacity
                            : AnyTransition.scale(scale: 0.5, anchor: UnitPoint(x: x / (left + menu.width), y: 1 - y / (menu.height + under)))
                                .combined(with: .opacity))
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .bottomLeading)
            .onChange(of: geo.size.width) { nav.plus = nil }
            .animation(nav.plus == nil ? .easeIn(duration: 0.1) : reduceMotion ? .easeOut(duration: 0.15) : .spring(duration: 0.2, bounce: 0), value: nav.plus == nil)
        }
        .ignoresSafeArea()
    }
}

private struct SimplePlusCard: View {
    let menu: SimplePlusMenu
    let nav: SimpleNav
    @Namespace private var glassSpace
    @ScaledMetric(relativeTo: .title3) private var icon: CGFloat = 27.5

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 26, style: .continuous)
        Group {
            if menu.across {
                HStack(spacing: 0) {
                    ForEach(menu.rows) { r in
                        action(r).overlay(alignment: .leading) {
                            if r.startsGroup {
                                SimplePalette.menuLine.frame(width: 0.6, height: 42).allowsHitTesting(false)
                            }
                        }
                    }
                }
                .padding(.horizontal, SimplePlusMenu.inset)
            } else {
                VStack(spacing: 0) {
                    ForEach(menu.rows) { r in
                        if r.startsGroup {
                            SimplePalette.menuLine.frame(height: 0.6)
                                .padding(.horizontal, 24)
                                .frame(height: SimplePlusMenu.line)
                        }
                        action(r)
                    }
                }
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

    private func action(_ r: SimplePlusRow) -> some View {
        Button {
            Haptics.selection()
            nav.plus = nil
            r.action()
        } label: {
            Group {
                if menu.across {
                    VStack(spacing: 6) {
                        AstraGlyph(r.icon, size: 24)
                        Text(r.title).font(.allo(.footnote)).minimumScaleFactor(0.75)
                    }
                    .padding(.horizontal, 3)
                    .frame(width: menu.tile, height: menu.height - 2 * SimplePlusMenu.inset)
                } else if menu.tab != nil {
                    HStack(spacing: 12) {
                        if r.icon == .plus {
                            Image(systemName: "plus.circle.fill").font(.system(size: 20))
                        } else {
                            AstraGlyph(r.icon, size: 21).foregroundStyle(r.tint ?? SimplePalette.ink)
                        }
                        Text(r.title).font(.allo(.body))
                        Spacer(minLength: 0)
                    }
                    .padding(.horizontal, 20)
                    .frame(height: menu.rowHeight)
                } else {
                    HStack(spacing: 14.5) {
                        AstraGlyph(r.icon, size: min(icon, menu.rowHeight - 6))
                        Text(r.title).font(.allo(.title3)).minimumScaleFactor(0.75)
                        Spacer(minLength: 0)
                    }
                    .padding(.horizontal, 22)
                    .frame(height: menu.rowHeight)
                }
            }
            .lineLimit(1)
            .foregroundStyle(SimplePalette.ink)
            .background {
                if nav.pointed == r.id {
                    Capsule().fill(Color.primary.opacity(0.1)).padding(.horizontal, 8).padding(.vertical, 2)
                }
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.pressable)
        .disabled(r.disabled)
        .opacity(r.disabled ? 0.35 : 1)
    }
}
