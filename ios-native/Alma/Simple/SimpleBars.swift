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
                let color = SimpleProjectMark.color(id)
                AstraGlyph(SimpleProjectMark.icon(id), size: 18)
                    .foregroundStyle(color)
                    .frame(width: 32, height: 32)
                    .background(color.opacity(0.13), in: Circle())
                Text(verbatim: p.displayName).font(.allo(.subheadline, weight: .medium)).foregroundStyle(SimplePalette.ink).lineLimit(1)
            }
            .padding(.leading, 6)
            .padding(.trailing, 16)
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
    @State private var pulse = 0

    var body: some View {
        Button {
            pulse += 1
            hideKeyboard()
            nav.openList()
        } label: {
            AnimatedMenuGlyph(trigger: pulse, size: 22)
                .foregroundStyle(SimplePalette.ink)
                .overlay(alignment: .topTrailing) {
                    if waiting { Circle().fill(SimplePalette.dot).frame(width: 8, height: 8).offset(x: 3, y: -1) }
                }
                .frame(width: 24, height: 24)
                .contentShape(Rectangle())
        }
        .accessibilityLabel("Chats")
        .accessibilityValue(waiting ? Text("New replies") : Text(verbatim: ""))
        .accessibilityIdentifier("simpleList")
    }
}

/// A chat's bar: the drawer on the left. On the right, before the first
/// message, a private chat; after it, a new chat and the
/// chat's few actions.
struct SimpleChatBar: ViewModifier {
    struct Actions {
        let rename: () -> Void
        let screen: () -> Void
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
                                Button(action: actions.screen) { SimpleBarLabel("Show Screen", .monitor) }
                                menuItems
                            } label: { SimpleBarLabel("More", .ellipsis) }
                            .accessibilityIdentifier("simpleMore")
                        }
                    } else if model.tail.count > 0 {
                        if simple.isHome {
                            ToolbarItemGroup(placement: .topBarTrailing) {
                                Button(action: actions.screen) {
                                    Label { Text("Show Screen") } icon: { AstraIcon.monitor.image }
                                }
                                .accessibilityIdentifier("simpleComputer")
                                newChatButton(simple.nav)
                                Menu { menuItems } label: { SimpleBarLabel("More", .ellipsis) }
                                    .accessibilityIdentifier("simpleMore")
                            }
                        } else {
                            ToolbarItem(placement: .topBarTrailing) {
                                Menu {
                                    newChatButton(simple.nav)
                                    Button(action: actions.screen) { SimpleBarLabel("Show Screen", .monitor) }
                                    menuItems
                                } label: { SimpleBarLabel("More", .ellipsis) }
                                .accessibilityIdentifier("simpleMore")
                            }
                        }
                    } else if simple.isHome {
                        ToolbarItem(placement: .topBarTrailing) {
                            privateButton
                        }
                    }
                }
        } else {
            content
        }
    }

    private var projectID: String? {
        if let thread = model.thread { return app.workspace(for: thread)?.id }
        return model.workspaceId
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
            Label { Text("New Chat") } icon: { AstraIcon.pencil.image }
        }
        .accessibilityIdentifier("simpleNewChat")
    }

    @ViewBuilder private var menuItems: some View {
        if model.startsPrivate || model.thread?.raw["isIncognito"]?.bool == true {
            Section { Label { Text("Private chat") } icon: { AstraIcon.eyeClosed.image } }
        }
        Button(action: actions.rename) { Label { Text("Rename") } icon: { AstraIcon.pencil.image } }
            .disabled(!app.status.isOnline || model.thread == nil)
        Button(action: actions.files) { Label { Text("Files") } icon: { AstraIcon.folder.image } }
        if model.hasSubagentCalls {
            Button(action: actions.subagents) { Label { Text("Subagents") } icon: { AstraIcon.users.image } }
        }
    }
}

// MARK: - The foot

/// One coordinate system for the pill, its label and the four icon fills.
/// Integer positions are icon centres. A finger between two centres lights
/// both neighbours; only the text/haptic decision has hysteresis.
struct SimpleTabPosition {
    let value: CGFloat

    init(_ value: CGFloat) {
        self.value = min(CGFloat(SimpleTab.allCases.count - 1), max(0, value))
    }

    var nearest: SimpleTab { SimpleTab.allCases[Int(value.rounded())] }

    func label(keeping previous: SimpleTab) -> SimpleTab {
        SimpleTab.allCases[SimpleMotion.tab(at: value, current: previous.index, count: SimpleTab.allCases.count)]
    }

    func fill(_ tab: SimpleTab) -> CGFloat {
        let t = max(0, 1 - abs(value - CGFloat(tab.index)))
        return t * t * (3 - 2 * t)
    }

    /// The tag tracks gently near a stop, then catches up across the gap.
    /// Text settles independently so a hold between tabs leaves a whole word.
    var phase: CGFloat {
        let base = floor(value)
        let t = value - base
        return base + t * t * (3 - 2 * t)
    }

    func labelCenter(step: CGFloat) -> CGFloat {
        step * (1 + 0.26 * value + 0.74 * phase)
    }

    func markOpacity(_ tab: SimpleTab) -> CGFloat {
        let t = max(0, 1 - 2 * abs(value - CGFloat(tab.index)))
        return t * (2 - t)
    }
}

/// The four tabs, along the foot of every page. A tap picks one; a finger
/// sliding along them previews each tab in turn; held, a tab shows what was
/// last open in it.
struct SimpleTabBar: View {
    /// Room for a finger over the icons.
    static let over: CGFloat = 6

    @AppEnvironment private var app
    let nav: SimpleNav
    /// Preview the tab under the finger without mounting it or changing its
    /// navigation path. Only the final selection becomes a live page.
    let scrub: (SimpleTab?, CGFloat) -> Void
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var preview: SimpleTab?
    @State private var position: CGFloat = 0
    @State private var dragStretch: CGFloat = 0
    @State private var bounces: [SimpleTab: Int] = [:]
    @State private var pressed: SimpleTab?
    @GestureState private var touching = false
    @ScaledMetric(relativeTo: .caption) private var labelHeight: CGFloat = 27

    private var activePreview: SimpleTab? {
        #if DEBUG
        return preview ?? nav.devScrub
        #else
        return preview
        #endif
    }

    var body: some View {
        GeometryReader { geo in
            let step = geo.size.width / CGFloat(SimpleTab.allCases.count + 1)
            let shownPreview = activePreview
            let active = shownPreview ?? nav.plus?.tab ?? nav.tab
            let cursor = SimpleTabPosition(preview == nil ? CGFloat(active.index) : position)
            let center = step * (1 + cursor.value)
            let height = SimpleMetrics.tabHeight + 7
            let pillBase = min(step - 2, 68)
            let pillWidth = pillBase + (reduceMotion ? 0 : dragStretch)
            let settling = preview == nil && !reduceMotion
            ZStack(alignment: .topLeading) {
                Capsule()
                    .fill(SimplePalette.pill)
                    .frame(width: pillWidth, height: height)
                    .animation(reduceMotion ? nil : .smooth(duration: 0.13), value: dragStretch)
                    .position(x: center, y: Self.over + SimpleMetrics.tabHeight / 2)
                    .animation(settling ? .spring(duration: 0.26, bounce: 0.10) : nil, value: center)
                    .accessibilityHidden(true)
                HStack(spacing: 0) {
                    ForEach(SimpleTab.allCases) { tab in
                        icon(tab, fill: cursor.fill(tab)).frame(maxWidth: .infinity)
                    }
                }
                .padding(.horizontal, step / 2)
                .padding(.top, Self.over - 3.5)
                .frame(maxHeight: .infinity, alignment: .top)
            }
            .contentShape(Rectangle())
            .simultaneousGesture(touch(step, width: geo.size.width))
            .overlay(alignment: .topLeading) {
                let base = Self.over - SimpleMetrics.tabGap - SimpleMetrics.barHeight / 2
                if shownPreview != nil {
                    SimpleSwitchFoot(tab: active)
                        .frame(width: geo.size.width, height: SimpleMetrics.barHeight)
                        .position(x: geo.size.width / 2, y: base)
                        .allowsHitTesting(false)
                        .accessibilityHidden(true)
                }
                name(active)
                    .position(x: cursor.labelCenter(step: step),
                              y: base - SimpleMetrics.barHeight / 2 - labelHeight / 2 - 9)
                    .animation(reduceMotion || shownPreview == nil ? nil : .smooth(duration: 0.085), value: cursor.value)
                    .allowsHitTesting(false)
                    .accessibilityHidden(true)
            }
        }
        .onChange(of: touching) {
            if !touching { finish() }
        }
        .onChange(of: nav.tab) { _, next in
            bounces[next, default: 0] += 1
        }
        #if DEBUG
        .onChange(of: nav.devScrub, initial: true) { _, next in
            scrub(next, 0)
        }
        #endif
        .onDisappear { finish() }
        .accessibilityElement(children: .contain)
        .accessibilityAddTraits(.isTabBar)
    }

    private func finish() {
        dragStretch = 0
        pressed = nil
        guard preview != nil else { return }
        preview = nil
        scrub(nil, 0)
    }

    private func icon(_ tab: SimpleTab, fill: CGFloat) -> some View {
        let on = nav.tab == tab
        let isPressed = pressed == tab && !reduceMotion
        return AstraTabGlyph(icon: tab.icon, fill: fill, bounceTrigger: bounces[tab, default: 0])
            .animation(preview == nil && !reduceMotion ? .smooth(duration: 0.22) : nil, value: fill)
            .scaleEffect(isPressed ? 0.88 : 1.0)
            .animation(reduceMotion ? nil : .spring(duration: 0.18, bounce: 0.3), value: isPressed)
            .frame(maxWidth: .infinity, minHeight: SimpleMetrics.tabHeight + 7)
            .contentShape(Rectangle())
            .accessibilityElement(children: .ignore)
            .accessibilityLabel(tab.title)
            .accessibilityAddTraits(on ? [.isButton, .isSelected] : .isButton)
            .accessibilityAction {
                if tab == nav.tab { bounces[tab, default: 0] += 1 }
                nav.pick(tab)
            }
            .accessibilityIdentifier("simpleTab.\(tab.rawValue)")
            // Bottom-edge drags may not deliver their first change until
            // lift. Let iOS time the hold independently of the scrub.
            .simultaneousGesture(
                LongPressGesture(minimumDuration: 0.35, maximumDistance: 8).onEnded { _ in
                    guard nav.plus == nil, preview == nil else { return }
                    Haptics.tabTick(0.42)
                    nav.plus = SimplePlusMenu(rows: nav.recents(tab, app), tab: tab)
                }
            )
    }

    /// A single strip slides through a fixed aperture. The texts keep a
    /// line-height of separation even if the gesture reverses mid-transition.
    private func name(_ active: SimpleTab) -> some View {
        let visible = activePreview != nil
        return VStack(spacing: 0) {
            ForEach(SimpleTab.allCases) { tab in
                Text(tab.title)
                    .font(.allo(.caption, weight: .semibold))
                    .foregroundStyle(Color(white: 0.10))
                    .fixedSize()
                    .frame(height: labelHeight)
            }
        }
        .fixedSize()
        .offset(y: -CGFloat(active.index) * labelHeight)
        .animation(reduceMotion || !visible ? nil : .smooth(duration: 0.17), value: active)
        .frame(height: labelHeight, alignment: .top)
        .mask(LinearGradient(stops: [
            .init(color: .clear, location: 0), .init(color: .black, location: 0.19),
            .init(color: .black, location: 0.81), .init(color: .clear, location: 1)
        ], startPoint: .top, endPoint: .bottom))
        .padding(.horizontal, 14)
        .frame(minWidth: 56)
        .fixedSize()
        .background(.white, in: Capsule())
        .overlay(Capsule().stroke(.black.opacity(0.07), lineWidth: 0.5))
        .shadow(color: .black.opacity(0.12), radius: 6, y: 2)
        .scaleEffect(visible || reduceMotion ? 1 : 0.78, anchor: .bottom)
        .opacity(visible ? 1 : 0)
        .animation(.smooth(duration: visible ? 0.13 : 0.10), value: visible)
    }

    private func touch(_ step: CGFloat, width: CGFloat) -> some Gesture {
        func along(_ g: DragGesture.Value) -> SimpleTabPosition {
            SimpleTabPosition(g.location.x / max(step, 1) - 1)
        }
        func point(_ g: DragGesture.Value, in menu: SimplePlusMenu) {
            nav.point(at: -g.location.y, x: g.location.x - menu.left(in: width))
        }
        return DragGesture(minimumDistance: 0)
            .updating($touching) { _, on, _ in
                if !on { Haptics.prepare(.light) }
                on = true
            }
            .onChanged { g in
                if let menu = nav.plus {
                    point(g, in: menu)
                } else if preview != nil || abs(g.translation.width) > 8 {
                    let x = along(g)
                    let last = preview ?? nav.tab
                    // A small dead zone at a boundary avoids a repeated haptic.
                    let next = x.label(keeping: last)
                    if next != last {
                        Haptics.tabTick()
                    }
                    let speed = min(14, abs(g.velocity.width) * 0.014)
                    dragStretch = max(4, speed)
                    pressed = nil
                    preview = next
                    position = x.value
                    scrub(next, x.value - CGFloat(next.index))
                } else {
                    pressed = along(g).nearest
                }
            }
            .onEnded { g in
                defer { finish() }
                if let menu = nav.plus {
                    point(g, in: menu)
                    nav.pickPointed()
                } else if let preview {
                    let target = along(g).label(keeping: preview)
                    if target != nav.tab { nav.tab = target }
                    else { bounces[target, default: 0] += 1 }
                } else if abs(g.translation.height) <= 16 {
                    let target = along(g).nearest
                    Haptics.tabTick()
                    if target == nav.tab { bounces[target, default: 0] += 1 }
                    nav.pick(target)
                }
            }
    }
}

/// The cover owns the same fixed footprint as the real dock. While a
/// finger previews a tab no live page or keyboard is mounted underneath it.
private struct SimpleSwitchFoot: View {
    let tab: SimpleTab

    private var hint: LocalizedStringKey {
        switch tab {
        case .chat, .projects: "Ask Astra"
        case .code: "Start a coding task"
        case .artifacts: "Make a picture, a document or a design"
        }
    }

    var body: some View {
        if tab == .projects {
            SimpleWideButton(title: "New Project", icon: .plus) {}
                .transition(.identity)
        } else {
            SimpleComposerLook(hint: hint, write: {}, dictate: {}, speak: {}) {
                SimpleRoundGlyph { AstraGlyph(.plus, size: 22) }
            }
            .transition(.identity)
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
                    .modifier(MessageTypeface())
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
            .frame(width: 23, height: 23)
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
                Text(title).font(.allo(.body, weight: .semibold))
            }
            .foregroundStyle(SimplePalette.onButton)
            .frame(maxWidth: .infinity, minHeight: SimpleMetrics.barHeight)
            .background(SimplePalette.button, in: Capsule())
            .contentShape(Capsule())
        }
        .buttonStyle(.pressable)
        .padding(.horizontal, SimpleMetrics.gutter)
    }
}
