import SwiftUI

/// What a paired device opens on: the simple interface on a phone that has
/// it on, the full one everywhere else.
struct HomeRoot: View {
    @AppEnvironment private var app
    @AppStorage(PhoneUse.key) private var phoneUse: PhoneUse = .computer

    private var simple: Bool {
        // Safe mode opens on the full list, which is what it is for; a
        // computer used for herdr alone has no chats to be simple about.
        SimplePrefs.shared.shown && !LaunchGuard.shared.safeMode
            && phoneUse.shown(app.settings, herdrAvailable: app.agents?.available) != .herdr
    }

    var body: some View {
        if simple { SimpleRootView() } else { ThreadsView() }
    }
}

struct SimpleRootView: View {
    @AppEnvironment private var app
    @State private var nav = SimpleNav()

    var body: some View {
        SimpleShell(nav: nav) {
            // The system's tabs keep each page, and what is over it, as it
            // was left, and tell a chat when it is off screen. The bar that
            // picks one is SimpleTabBar, on the pages themselves.
            TabView(selection: Bindable(nav).tab) {
                ForEach(SimpleTab.allCases) { tab in
                    SimpleStack(tab: tab, nav: nav)
                        .toolbar(.hidden, for: .tabBar)
                        .tag(tab)
                }
            }
        }
        .overlay { SimplePlusOverlay(nav: nav) }
        .tint(Theme.accent)
        .background { ThreadCacheWarmer() }
        .sheet(item: Binding(get: { app.pendingShare }, set: { if $0 == nil { app.pendingShare = nil } })) { p in
            ShareTargetSheet(payload: p) { place(p, in: $0) }
        }
        // What asks for a page from outside: a notification, a link in a
        // chat, a shortcut, the keyboard. A cold launch had them before this.
        .task {
            app.landOnChatList = false
            openIntent()
            openRequested()
            #if DEBUG
            if DevSimpleFixture.enabled { DevSimpleFixture.open(nav) }
            #endif
        }
        .onChange(of: app.requestedThreadId) { _, _ in openRequested() }
        .onChange(of: app.pendingIntent) { _, _ in openIntent() }
        .onChange(of: app.composeLink) { _, _ in openComposeLink() }
        .onChange(of: app.keyRequest) { _, r in if let r { key(r.command) } }
    }

    private func openRequested() {
        guard let id = app.requestedThreadId else { return }
        app.requestedThreadId = nil
        let push = app.requestedPush
        app.requestedPush = false
        app.settingsOpen = false
        // Already open: back to it, with the pages under it kept.
        if nav.holds(id) { return nav.open(id) }
        if let i = nav.path.firstIndex(of: id) {
            nav.path = Array(nav.path.prefix(through: i))
            nav.closeList()
        } else if push {
            // From a link on a page: over that page, so Back returns there.
            nav.path.append(id)
        } else if AgentRoute.isAgentPage(id) {
            nav.show(id, in: .code)
        } else if PersonalRoute.isPersonalPage(id) {
            nav.show(id, in: .chat)
        } else {
            nav.open(id)
        }
    }

    private func openIntent() {
        guard let p = app.pendingIntent else { return }
        app.pendingIntent = nil
        guard !p.expired else { return }
        app.settingsOpen = false
        switch p.action {
        case .newChat:
            nav.newChat(app)
            app.composerIntent = p
        case .personalChat, .voiceChat, .send:
            nav.show(PersonalRoute.home, in: .chat)
            app.composerIntent = p
        case .agents:
            nav.pick(.code)
        }
    }

    /// The chat on screen, for a link that adds words to it.
    private var here: String? {
        guard let top = nav.path.last else { return nav.tab == .chat ? nav.home : nil }
        return app.openThreadModel(top) == nil ? nil : top
    }

    private func openComposeLink() {
        guard let c = app.composeLink else { return }
        app.composeLink = nil
        app.settingsOpen = false
        let shown = here
        let id: String
        switch c.target {
        case .new: id = newDraft()
        case .thread(let t): id = t
        case .here: id = shown ?? newDraft()
        }
        if !c.text.isEmpty {
            let words = ShareInbox.Payload(id: "compose-\(c.id.uuidString)", text: c.text, files: [], at: Date())
            app.shareDraft = ShareDraft(threadId: id, payload: words)
        }
        guard id != shown, !nav.holds(id) || !nav.path.isEmpty else { return }
        app.requestedPush = !nav.holds(id)
        app.requestedThreadId = id
    }

    private func place(_ p: ShareInbox.Payload, in id: String?) {
        Haptics.impact(.light)
        let target = id ?? newDraft()
        app.shareDraft = ShareDraft(threadId: target, payload: p)
        app.pendingShare = nil
        app.settingsOpen = false
        nav.open(target)
    }

    private func newDraft() -> String {
        nav.newChat(app)
        return nav.home
    }

    private func key(_ command: KeyRequest.Command) {
        app.keyRequest = nil
        switch command {
        case .newChat: nav.newChat(app)
        case .palette, .search: nav.openList()
        case .open(let i):
            let chats = app.recentChats
            if chats.indices.contains(i) { nav.open(chats[i].id) }
        }
    }
}

/// The page, and the drawer under it. Opening the drawer slides the page
/// aside, corners rounded as the screen's are; its edge stays in view, and a
/// tap or a push on it brings it back.
private struct SimpleShell<Page: View>: View {
    let nav: SimpleNav
    @ViewBuilder var page: Page
    @State private var width: CGFloat = 0
    /// The drawer is built when it is first asked for, and kept: built anew
    /// each time, it held up the first frames of the page's slide.
    @State private var built = false
    /// It is drawn, from the first pull on the page until the page is back.
    @State private var shown = false
    /// How far a finger has the page from where it rests.
    @State private var pull: CGFloat = 0
    @State private var pulling = false
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var reach: CGFloat { max(0, width - SimpleMetrics.drawerPeek) }

    var body: some View {
        let open = nav.drawer
        let shift = min(reach, max(0, (open ? reach : 0) + pull))
        let progress = reach > 0 ? shift / reach : 0
        let motion: Animation? = pulling ? nil : reduceMotion ? .easeOut(duration: 0.15) : .spring(duration: 0.38, bounce: 0)
        ZStack(alignment: .leading) {
            if built || open {
                SimpleDrawer(nav: nav, shown: shown || open)
                    .frame(width: reach)
                    .opacity(shown || open ? 1 : 0)
                    .accessibilityHidden(!open)
                    .transition(.identity)
            }
            page
                .accessibilityHidden(open)
                .overlay {
                    SimplePalette.page
                        .animation(motion) { $0.opacity(0.5 * progress) }
                        .ignoresSafeArea()
                        .allowsHitTesting(false)
                        .accessibilityHidden(true)
                }
                .overlay {
                    // There only while the drawer is open: left in place and
                    // hidden, VoiceOver still found it over every page.
                    if open {
                        Color.clear
                            .contentShape(Rectangle())
                            .ignoresSafeArea()
                            .onTapGesture { nav.closeList() }
                            .gesture(drag(closing: true))
                            .accessibilityElement()
                            .accessibilityLabel("Close")
                            .accessibilityAddTraits(.isButton)
                    }
                }
                .overlay(alignment: .leading) {
                    // Only a tab's own page: over it, the edge is Back's.
                    if !open, nav.path.isEmpty {
                        Color.clear.frame(width: 18).contentShape(Rectangle()).gesture(drag(closing: false))
                    }
                }
                .animation(motion) { $0.clipShape(PageEdge(progress: progress, insets: Self.insets)) }
                .background {
                    if shown || open {
                        PageEdge(progress: max(progress, 0.01), insets: Self.insets)
                            .fill(SimplePalette.page)
                            .shadow(color: .black.opacity(0.18), radius: 10, x: -1)
                            .animation(motion) { $0.opacity(progress > 0 ? 1 : 0) }
                    }
                }
                .animation(motion) { $0.modifier(SlideX(x: shift)) }
        }
        .background(SimplePalette.drawer.ignoresSafeArea())
        .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { width = $0 }
        .onChange(of: open) { _, now in
            if now { show() } else { settle() }
        }
        .accessibilityAction(.escape) { nav.closeList() }
    }

    private func drag(closing: Bool) -> some Gesture {
        DragGesture(minimumDistance: 8, coordinateSpace: .global)
            .onChanged { g in
                if !pulling {
                    pulling = true
                    show()
                    hideKeyboard()
                }
                pull = closing ? min(0, g.translation.width) : max(0, g.translation.width)
            }
            .onEnded { g in
                pulling = false
                pull = 0
                let going = g.predictedEndTranslation.width
                if closing {
                    if going < -reach / 3 { nav.closeList() }
                } else if going > reach / 3 {
                    Haptics.selection()
                    nav.openList()
                } else {
                    settle()
                }
            }
    }

    private func show() {
        built = true
        shown = true
    }

    /// Once the page is back over it.
    private func settle() {
        Task {
            try? await Task.sleep(for: .milliseconds(450))
            if !nav.drawer, !pulling { shown = false }
        }
    }

    /// The window's own insets, never the keyboard's: the page's corners are
    /// the screen's.
    private static var insets: UIEdgeInsets {
        let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
        return (scenes.lazy.compactMap(\.keyWindow).first ?? scenes.first?.windows.first)?.safeAreaInsets ?? .zero
    }
}

/// Moves the page aside. Not `offset`: animated on a page that holds the
/// system's tabs, iOS 27.3 put it straight at its end.
private struct SlideX: GeometryEffect {
    var x: CGFloat

    var animatableData: CGFloat {
        get { x }
        set { x = newValue }
    }

    func effectValue(size: CGSize) -> ProjectionTransform {
        ProjectionTransform(CGAffineTransform(translationX: x, y: 0))
    }
}

/// The page's outline: the screen's, with its round corners, as soon as it
/// has moved; at rest nothing is cut off, the keyboard's room included.
private struct PageEdge: Shape {
    var progress: CGFloat
    let insets: UIEdgeInsets

    var animatableData: CGFloat {
        get { progress }
        set { progress = newValue }
    }

    func path(in rect: CGRect) -> Path {
        guard progress > 0.001 else { return Path(rect.insetBy(dx: -rect.width, dy: -rect.height)) }
        let screen = CGRect(x: rect.minX, y: rect.minY - insets.top, width: rect.width, height: rect.height + insets.top + insets.bottom)
        return Path(roundedRect: screen, cornerRadius: insets.bottom > 0 ? SimpleMetrics.pageCorner : 0, style: .continuous)
    }
}

/// One tab: its own page and what is over it.
private struct SimpleStack: View {
    let tab: SimpleTab
    let nav: SimpleNav

    var body: some View {
        NavigationStack(path: Binding { nav.path(of: tab) } set: { nav.setPath($0, of: tab) }) {
            Group {
                switch tab {
                case .chat: SimpleHome(nav: nav)
                case .projects: SimpleProjectsView(nav: nav)
                case .code: SimpleCodeView(nav: nav)
                case .artifacts: SimpleArtifactsView(nav: nav)
                }
            }
            .toolbar(.hidden, for: .tabBar)
            .navigationDestination(for: String.self) { SimplePage(id: $0, nav: nav).toolbar(.hidden, for: .tabBar) }
        }
    }
}

/// The home page. The one view that reads which chat is home: picking another
/// runs neither the root nor the list.
private struct SimpleHome: View {
    @AppEnvironment private var app
    let nav: SimpleNav

    var body: some View {
        ChatView(model: nav.model(nav.home, app))
            .id(nav.home)
            .environment(\.simpleChat, SimpleChat(isHome: true, nav: nav))
    }
}

/// A page over home. What the simple interface has no button for still opens
/// when a notification, a shortcut or a link asks for it.
private struct SimplePage: View {
    @AppEnvironment private var app
    let id: String
    let nav: SimpleNav

    var body: some View {
        switch id {
        case SimpleRoute.pictures:
            SimplePicturesPage(nav: nav)
        case _ where id.hasPrefix(SimpleRoute.projectPrefix):
            SimpleProjectPage(id: String(id.dropFirst(SimpleRoute.projectPrefix.count)), nav: nav)
        case PersonalRoute.home:
            // The page has no bar to go back with: its search leads to the list.
            PersonalHomeView(onSearch: { nav.openList() }, onMemory: { nav.path.append(PersonalRoute.memory) })
        case PersonalRoute.memory:
            MemoryView()
        case PersonalRoute.sessions:
            BackgroundSessionsView()
        case PersonalRoute.trash:
            RecentlyDeletedView()
        case PersonalRoute.archived:
            ArchivedThreadsView()
        case _ where AgentRoute.isAgentPage(id):
            AgentRoute.page(for: id)
        default:
            ChatView(model: nav.model(id, app))
                .environment(\.simpleChat, SimpleChat(isHome: false, nav: nav))
        }
    }
}
