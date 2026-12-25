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
        NavigationStack(path: Bindable(nav).path) {
            SimpleHome(nav: nav)
                .navigationDestination(for: String.self) { SimplePage(id: $0, nav: nav) }
                // The list comes in from the side its button is on.
                .background(LeadingPush(firstIsLeading: { [nav] in nav.listOpen }).frame(width: 0, height: 0))
        }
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
        if nav.holds(id) { return nav.goHome() }
        if let i = nav.path.firstIndex(of: id) {
            nav.path = Array(nav.path.prefix(through: i))
        } else if push {
            // From a link on a page: over that page, so Back returns there.
            nav.path.append(id)
        } else if PersonalRoute.isPersonalPage(id) || AgentRoute.isAgentPage(id) {
            nav.path = [id]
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
            nav.path = [PersonalRoute.home]
            app.composerIntent = p
        case .agents:
            nav.path = [AgentRoute.home]
        }
    }

    /// The chat on screen, for a link that adds words to it.
    private var here: String? {
        guard let top = nav.path.last else { return nav.home }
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
        case PersonalRoute.threads:
            SimpleListView(nav: nav)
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
