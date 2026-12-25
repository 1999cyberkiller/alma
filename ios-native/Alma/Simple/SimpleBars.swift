// The simple interface's bars. The top is the system's own, so that it is
// iOS 27's glass there, follows the Liquid Glass slider in the system's
// settings, and is a plain bar before iOS 26. The foot is ours: four icons
// on the page itself, no glass under them.

import SwiftUI

extension View {
    /// iOS 27: the navigation bar shrinks away as the page is read down and
    /// comes back as it is read up.
    @ViewBuilder
    func barYieldsToReading() -> some View {
        #if compiler(>=6.4)
        if #available(iOS 27.0, *) {
            toolbarMinimizationBehavior(.onScrollDown, for: .navigationBar)
        } else {
            self
        }
        #else
        self
        #endif
    }

    /// The page's name for Back's menu and VoiceOver, and none in the bar.
    /// An empty principal item, and not `toolbar(removing: .title)`: with
    /// that alone iOS 27.3 still drew the title on a stack's first page.
    func barWithoutTitle(_ title: Text) -> some View {
        navigationTitle(title)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .principal) { Color.clear.frame(width: 1, height: 1).accessibilityHidden(true) }
            }
    }
}

/// A bar button's icon and what VoiceOver reads.
struct SimpleBarLabel: View {
    let title: LocalizedStringKey
    let icon: AstraIcon

    init(_ title: LocalizedStringKey, _ icon: AstraIcon) {
        self.title = title
        self.icon = icon
    }

    var body: some View {
        Label { Text(title) } icon: { icon.image }
            .foregroundStyle(SimplePalette.ink)
    }
}

/// Opens the drawer: the corner of every tab's own page. Its dot: a chat not
/// on screen finished a reply, or waits on an answer.
struct SimpleMenuButton: View {
    let nav: SimpleNav
    var waiting = false

    var body: some View {
        Button {
            Haptics.selection()
            hideKeyboard()
            nav.openList()
        } label: {
            Label {
                Text("Chats")
            } icon: {
                AstraIcon.menu.image
                    .overlay(alignment: .topTrailing) {
                        if waiting { Circle().fill(SimplePalette.dot).frame(width: 8, height: 8).offset(x: 3, y: -1) }
                    }
            }
            .foregroundStyle(SimplePalette.ink)
        }
        .accessibilityValue(waiting ? Text("New replies") : Text(verbatim: ""))
        .accessibilityIdentifier("simpleList")
    }
}

/// A chat's bar: the drawer on the left. On the right, before the first
/// message, a private chat and the model; after it, a new chat and the
/// chat's few actions.
struct SimpleChatBar: ViewModifier {
    struct Actions {
        let rename: () -> Void
        let pickModel: () -> Void
        let files: () -> Void
        let subagents: () -> Void
    }

    @AppEnvironment private var app
    let simple: SimpleChat?
    let model: ThreadModel
    /// Other chats finished a reply, or wait on an answer.
    let othersWaiting: Bool
    let title: String
    let actions: Actions

    func body(content: Content) -> some View {
        if let simple {
            content
                .barWithoutTitle(Text(verbatim: title))
                .toolbar {
                    if simple.isHome {
                        ToolbarItem(placement: .topBarLeading) { SimpleMenuButton(nav: simple.nav, waiting: othersWaiting) }
                    }
                    if model.tail.count > 0 {
                        trailing(simple.nav)
                    } else if simple.isHome {
                        ToolbarItem(placement: .topBarTrailing) { privateButton }
                        ToolbarItem(placement: .topBarTrailing) {
                            Button(action: actions.pickModel) { SimpleBarLabel("Change Model", .cpu) }
                                .accessibilityIdentifier("simpleModel")
                        }
                    }
                }
        } else {
            content
        }
    }

    @ToolbarContentBuilder
    private func trailing(_ nav: SimpleNav) -> some ToolbarContent {
        #if compiler(>=6.4)
        if #available(iOS 27.0, *) {
            ToolbarItem(placement: .topBarPinnedTrailing) { newChatButton(nav) }
            ToolbarOverflowMenu { menuItems }
        } else {
            trailingBefore27(nav)
        }
        #else
        trailingBefore27(nav)
        #endif
    }

    @ToolbarContentBuilder
    private func trailingBefore27(_ nav: SimpleNav) -> some ToolbarContent {
        ToolbarItem(placement: .topBarTrailing) { newChatButton(nav) }
        ToolbarItem(placement: .topBarTrailing) {
            Menu { menuItems } label: { SimpleBarLabel("More", .ellipsis) }
                .accessibilityIdentifier("simpleMore")
        }
    }

    /// Alma neither reads her memory for a private chat nor learns from it.
    /// Chosen before the first message: what was said can't be unsaid.
    private var privateButton: some View {
        let on = model.startsPrivate
        return Button {
            Haptics.selection()
            withAnimation(Motion.snappy) { model.startsPrivate.toggle() }
        } label: {
            Label { Text("Private chat") } icon: { AstraIcon.eyeClosed.image }
                .foregroundStyle(on ? SimplePalette.dot : SimplePalette.ink)
        }
        .accessibilityAddTraits(on ? .isSelected : [])
        .accessibilityIdentifier("simplePrivate")
    }

    private func newChatButton(_ nav: SimpleNav) -> some View {
        Button {
            Haptics.impact(.light)
            nav.newChat(app)
        } label: {
            SimpleBarLabel("New Chat", .pencil)
        }
        .accessibilityIdentifier("simpleNewChat")
    }

    @ViewBuilder private var menuItems: some View {
        if model.startsPrivate || model.thread?.raw["isIncognito"]?.bool == true {
            Section { Label { Text("Private chat") } icon: { AstraIcon.eyeClosed.image } }
        }
        Button(action: actions.rename) { Label { Text("Rename") } icon: { AstraIcon.pencil.image } }
            .disabled(!app.status.isOnline || model.thread == nil)
        Button(action: actions.pickModel) { Label { Text("Change Model") } icon: { AstraIcon.cpu.image } }
        Button(action: actions.files) { Label { Text("Files") } icon: { AstraIcon.folder.image } }
        if model.hasSubagentCalls {
            Button(action: actions.subagents) { Label { Text("Subagents") } icon: { AstraIcon.users.image } }
        }
    }
}

// MARK: - The foot

/// Views spread evenly, each on a fraction of the width: the first of four at
/// a fifth of it.
private struct EvenSpread: Layout {
    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        CGSize(width: proposal.width ?? 320, height: subviews.map { $0.sizeThatFits(.unspecified).height }.max() ?? 0)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        for (i, view) in subviews.enumerated() {
            let x = bounds.minX + bounds.width * CGFloat(i + 1) / CGFloat(subviews.count + 1)
            view.place(at: CGPoint(x: x, y: bounds.midY), anchor: .center, proposal: .unspecified)
        }
    }
}

/// The four pages, along the foot of each one's own page.
struct SimpleTabBar: View {
    let nav: SimpleNav

    var body: some View {
        EvenSpread {
            ForEach(SimpleTab.allCases) { tab in
                Button {
                    Haptics.selection()
                    nav.pick(tab)
                } label: {
                    let on = nav.tab == tab
                    AstraTabGlyph(icon: tab.icon, selected: on)
                        .overlay(alignment: .topTrailing) {
                            if tab == .code, !on { CodeTabDot().offset(x: 3, y: -1.5) }
                        }
                        .frame(width: 68, height: SimpleMetrics.tabHeight)
                        .background(on ? SimplePalette.pill : .clear, in: Capsule())
                        // A finger's height, past the pill.
                        .contentShape(Rectangle().inset(by: -5))
                }
                .buttonStyle(.pressable)
                .accessibilityLabel(tab.title)
                .accessibilityAddTraits(nav.tab == tab ? .isSelected : [])
                .accessibilityIdentifier("simpleTab.\(tab.rawValue)")
            }
        }
        .frame(height: SimpleMetrics.tabHeight)
        .accessibilityElement(children: .contain)
        .accessibilityAddTraits(.isTabBar)
    }
}

/// An agent waits on the reader. A view of its own: only it is drawn again
/// as agents move, not the page the bar is on.
private struct CodeTabDot: View {
    @AppEnvironment private var app

    var body: some View {
        if app.agentFleet()?.needsYou.isEmpty == false {
            Circle().fill(SimplePalette.dot).frame(width: 8, height: 8)
                .accessibilityLabel("Needs input")
        }
    }
}

/// What a tab's own page has at its foot: its button or composer, and the
/// tabs. The tabs go while the keyboard is up.
struct SimpleFoot<Bar: View>: View {
    let nav: SimpleNav
    var keyboard = false
    @ViewBuilder var bar: Bar

    var body: some View {
        VStack(spacing: SimpleMetrics.tabGap) {
            bar
            if !keyboard { SimpleTabBar(nav: nav) }
        }
        .padding(.top, 6)
        // A phone with a home button has no band under the page.
        .padding(.bottom, keyboard || BottomLine.homeInset == 0 ? 8 : 0)
    }
}

/// The composer as another page shows it: the same bar, whose every part
/// opens the real one.
struct SimpleComposerLook<Plus: View>: View {
    let hint: LocalizedStringKey
    let write: () -> Void
    let dictate: () -> Void
    let speak: () -> Void
    /// What + opens.
    @ViewBuilder var plus: Plus
    @Namespace private var glassSpace

    var body: some View {
        HStack(spacing: 8) {
            Menu { plus } label: { SimpleRoundGlyph { AstraGlyph(.plus, size: 22) } }
                .menuOrder(.fixed)
                .accessibilityLabel("Attach")
            Button(action: write) {
                Text(hint)
                    .font(.message)
                    .foregroundStyle(SimplePalette.faint)
                    .lineLimit(1)
                    .padding(.leading, 5)
                    .frame(maxWidth: .infinity, minHeight: SimpleMetrics.round, alignment: .leading)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("simpleComposerLook")
            Button(action: dictate) { SimpleRoundGlyph { AstraGlyph(.mic, size: 22) } }
                .buttonStyle(.pressable)
                .accessibilityLabel("Dictate")
            Button(action: speak) { SimpleSpeakGlyph() }
                .buttonStyle(.pressable)
                .accessibilityLabel("Speak and send")
        }
        .padding(.horizontal, 10)
        .frame(height: SimpleMetrics.barHeight)
        .composerGlassPiece(Capsule(), id: "look", in: glassSpace)
        .padding(.horizontal, SimpleMetrics.gutter)
    }
}

/// A button inside the composer: a round of the page's quietest grey.
struct SimpleRoundGlyph<Glyph: View>: View {
    @ViewBuilder var glyph: Glyph

    var body: some View {
        glyph
            .foregroundStyle(SimplePalette.ink)
            .frame(width: SimpleMetrics.round, height: SimpleMetrics.round)
            .background(SimplePalette.round, in: Circle())
            .contentShape(Circle())
    }
}

/// Speaking to send: the composer's filled button while there is nothing to
/// send yet.
struct SimpleSpeakGlyph: View {
    var body: some View {
        SpeakingWave()
            .fill(SimplePalette.onButton)
            .frame(width: 22, height: 22)
            .frame(width: SimpleMetrics.round, height: SimpleMetrics.round)
            .background(SimplePalette.button, in: Circle())
            .contentShape(Circle())
    }
}

/// A page's one filled button, as wide as the page.
struct SimpleWideButton: View {
    let title: LocalizedStringKey
    let icon: AstraIcon
    let action: () -> Void

    var body: some View {
        Button {
            Haptics.impact(.light)
            action()
        } label: {
            HStack(spacing: 8) {
                AstraGlyph(icon, size: 22)
                Text(title).font(.body.weight(.semibold))
            }
            .foregroundStyle(SimplePalette.onButton)
            .frame(maxWidth: .infinity, minHeight: 48)
            .background(SimplePalette.button, in: Capsule())
            .contentShape(Capsule())
        }
        .buttonStyle(.pressable)
        .padding(.horizontal, 24)
    }
}
