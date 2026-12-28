// The simple interface's bars. The top is the system's own, so that it is
// iOS 27's glass there, follows the Liquid Glass slider in the system's
// settings, and is a plain bar before iOS 26. The foot is ours: four icons
// over every page, no glass under them.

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
    /// `project`: whose chat it is, named there instead.
    func barWithoutTitle(_ title: Text, project: String? = nil) -> some View {
        navigationTitle(title)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .principal) {
                    if let project { SimpleProjectPill(id: project) } else { Color.clear.frame(width: 1, height: 1).accessibilityHidden(true) }
                }
            }
    }
}

/// The project a chat is in, in the middle of its bar.
private struct SimpleProjectPill: View {
    @AppEnvironment private var app
    let id: String
    @Namespace private var glassSpace

    var body: some View {
        if let p = app.projectWorkspaces.first(where: { $0.id == id }) {
            HStack(spacing: 8) {
                AstraGlyph(SimpleProjectMark.icon(id), size: 20).foregroundStyle(SimpleProjectMark.color(id))
                Text(verbatim: p.displayName).font(.subheadline.weight(.medium)).foregroundStyle(SimplePalette.ink).lineLimit(1)
            }
            .padding(.horizontal, 14)
            .frame(minHeight: 44)
            .composerGlassPiece(Capsule(), id: "project", in: glassSpace)
            .accessibilityElement(children: .combine)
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
            let project = simple.isHome ? nil : projectID
            content
                .barWithoutTitle(Text(verbatim: title), project: project)
                .toolbar {
                    if simple.isHome {
                        ToolbarItem(placement: .topBarLeading) { SimpleMenuButton(nav: simple.nav, waiting: othersWaiting) }
                    }
                    if let project {
                        ToolbarItem(placement: .topBarTrailing) {
                            Button {
                                Haptics.selection()
                                let route = SimpleRoute.project(project)
                                if let i = simple.nav.path.lastIndex(of: route) {
                                    simple.nav.path = Array(simple.nav.path.prefix(through: i))
                                } else {
                                    simple.nav.path.append(route)
                                }
                            } label: { Label("Project chats", systemImage: "checklist") }
                            .accessibilityIdentifier("simpleDiscussions")
                        }
                        ToolbarItem(placement: .topBarTrailing) {
                            Menu {
                                Button { simple.nav.newChat(app, in: project, ask: .write) } label: {
                                    Label { Text("New Chat") } icon: { AstraIcon.pencil.image }
                                }
                                menuItems
                            } label: { SimpleBarLabel("More", .ellipsis) }
                        }
                    } else if model.tail.count > 0 {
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

    private var projectID: String? {
        if let thread = model.thread {
            return ThreadGrouping.project(for: thread, in: app.workspaces)?.id
        }
        return model.workspaceId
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

/// The four tabs, along the foot of every page. A tap picks one; a finger
/// sliding along them turns the pages as it goes; held, a tab shows what was
/// last open in it.
struct SimpleTabBar: View {
    /// Room for a finger over the icons.
    static let over: CGFloat = 6

    @AppEnvironment private var app
    let nav: SimpleNav
    /// How far the sliding finger is from the middle of the tab it is on,
    /// in tabs; nil once it lifts.
    let scrub: (CGFloat?) -> Void
    /// One moving pill, even half-way between two pages.
    @State private var position: CGFloat?
    @Environment(\.accessibilityReduceMotion) private var still
    @State private var hold: Task<Void, Never>?
    @GestureState private var touching = false

    var body: some View {
        GeometryReader { geo in
            let step = geo.size.width / CGFloat(SimpleTab.allCases.count + 1)
            HStack(spacing: 0) {
                ForEach(SimpleTab.allCases) { icon($0).frame(maxWidth: .infinity) }
            }
            .padding(.horizontal, step / 2)
            .background {
                Capsule().fill(SimplePalette.pill)
                    .frame(width: min(68, step), height: SimpleMetrics.tabHeight + 7)
                    .position(x: step * ((position ?? CGFloat(nav.tab.index)) + 1), y: SimpleMetrics.tabHeight / 2)
                    .animation(still || position != nil ? nil : .spring(duration: 0.24, bounce: 0.1), value: position)
                    .animation(still || position != nil ? nil : .snappy(duration: 0.22), value: nav.tab)
            }
            .padding(.top, Self.over)
            .frame(maxHeight: .infinity, alignment: .top)
            .contentShape(Rectangle())
            .gesture(touch(step))
            .overlay { name.position(x: step * CGFloat(nav.tab.index + 1), y: -20) }
        }
        .onChange(of: touching) {
            guard !touching else { return }
            hold?.cancel()
            hold = nil
            guard position != nil else { return }
            position = nil
            scrub(nil)
        }
        .accessibilityElement(children: .contain)
        .accessibilityAddTraits(.isTabBar)
    }

    private func icon(_ tab: SimpleTab) -> some View {
        let on = nav.tab == tab
        return AstraTabGlyph(icon: tab.icon, selected: on)
            .frame(width: 68, height: SimpleMetrics.tabHeight)
            .accessibilityElement(children: .ignore)
            .accessibilityLabel(tab.title)
            .accessibilityAddTraits(on ? [.isButton, .isSelected] : .isButton)
            .accessibilityAction { nav.pick(tab) }
            .accessibilityIdentifier("simpleTab.\(tab.rawValue)")
    }

    /// The tab under a sliding finger, by name, clear of the finger.
    private var name: some View {
        ZStack {
            if position != nil {
                Text(nav.tab.title)
                    .contentTransition(.identity)
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(SimplePalette.onButton)
                    .padding(.horizontal, 14)
                    .frame(minWidth: 56, minHeight: 27)
                    .background(SimplePalette.button, in: Capsule())
                    .fixedSize()
                    .transition(.scale(scale: 0.4, anchor: .bottom).combined(with: .opacity))
            }
        }
        .animation(still ? nil : .spring(duration: 0.25, bounce: 0.2), value: position == nil)
        .animation(still ? nil : .spring(duration: 0.25, bounce: 0.2), value: nav.tab)
        .allowsHitTesting(false)
        .accessibilityHidden(true)
    }

    private func touch(_ step: CGFloat) -> some Gesture {
        /// Where a finger is along the bar, counted in tabs.
        func along(_ g: DragGesture.Value) -> CGFloat { min(CGFloat(SimpleTab.allCases.count - 1), max(0, g.location.x / max(1, step) - 1)) }
        func tab(_ g: DragGesture.Value) -> SimpleTab { SimpleTab.allCases[Int(along(g).rounded())] }
        return DragGesture(minimumDistance: 0)
            .updating($touching) { _, on, _ in on = true }
            .onChanged { g in
                if nav.plus != nil {
                    nav.point(at: -g.location.y)
                } else if position != nil || abs(g.translation.width) > 8 {
                    hold?.cancel()
                    let x = along(g)
                    position = x
                    let index = SimpleMotion.tab(at: x, current: nav.tab.index, count: SimpleTab.allCases.count)
                    if index != nav.tab.index {
                        Haptics.selection()
                        nav.tab = SimpleTab.allCases[index]
                    }
                    scrub(x - CGFloat(index))
                } else if hold == nil {
                    Haptics.prepare(.light)
                    let held = tab(g)
                    hold = Task {
                        try? await Task.sleep(for: .milliseconds(350))
                        guard !Task.isCancelled else { return }
                        Haptics.impact(.medium)
                        nav.plus = SimplePlusMenu(rows: nav.recents(held, app), tab: held)
                    }
                }
            }
            .onEnded { g in
                if nav.plus != nil {
                    nav.pickPointed()
                } else if position == nil {
                    Haptics.impact(.light)
                    nav.pick(tab(g))
                }
            }
    }
}

/// The composer as another page shows it: the same bar, whose every part
/// opens the real one.
struct SimpleComposerLook<Plus: View>: View {
    let hint: LocalizedStringKey
    let write: () -> Void
    let dictate: () -> Void
    /// Nil where words are only ever sent: an arrow, with nothing to send yet.
    var speak: (() -> Void)?
    /// Its + and what that opens.
    @ViewBuilder var plus: Plus
    @Namespace private var glassSpace

    var body: some View {
        HStack(spacing: 8) {
            plus
            Button(action: write) {
                Text(hint)
                    .font(.message)
                    .foregroundStyle(SimplePalette.faint)
                    .lineLimit(1)
                    .minimumScaleFactor(0.5)
                    .padding(.leading, 5)
                    .frame(maxWidth: .infinity, minHeight: SimpleMetrics.round, alignment: .leading)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("simpleComposerLook")
            Button(action: dictate) { SimpleRoundGlyph { AstraGlyph(.mic, size: 22) } }
                .buttonStyle(.pressable)
                .accessibilityLabel("Dictate")
            if let speak {
                Button(action: speak) { SimpleSpeakGlyph() }
                    .buttonStyle(.pressable)
                    .accessibilityLabel("Speak and send")
            } else {
                SimpleRoundGlyph { AstraGlyph(.arrowRight, size: 22, turn: .degrees(-90)).opacity(0.5) }.accessibilityHidden(true)
            }
        }
        .padding(.horizontal, 10)
        .frame(height: SimpleMetrics.barHeight)
        .composerGlassPiece(Capsule(), id: "look", in: glassSpace, tint: SimplePalette.bar)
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
