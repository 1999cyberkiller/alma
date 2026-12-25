import SwiftUI

/// The chats a list shows: the kept ones, then the rest, newest first.
enum SimpleChats {
    struct Sections {
        var kept: [ChatThread] = []
        var recent: [ChatThread] = []
        var archived = 0
    }

    /// Chats put off until later in the full interface are listed too: there
    /// is no Later here to find them under.
    @MainActor
    static func sections(_ app: AppModel, search: String) -> Sections {
        var s = Sections()
        for t in app.threads {
            let kept = app.isFavorited(t) || t.sidebarPinSlot != nil
            // Runs Alma started by herself, unless the reader kept one.
            if t.isBackgroundRun, !kept { continue }
            if search.isEmpty {
                if t.isArchived { s.archived += 1; continue }
            } else if !t.displayTitle.localizedCaseInsensitiveContains(search) {
                continue
            }
            if kept { s.kept.append(t) } else { s.recent.append(t) }
        }
        return s
    }
}

/// The drawer under the page: Alma, what was pinned, and every chat, with the
/// agents' ones among them, by title. No layouts, groups or badges; what a
/// title can't say is one mark at its end.
struct SimpleDrawer: View {
    enum Filter: String, CaseIterable {
        case all, unread, working

        var title: LocalizedStringKey {
            switch self {
            case .all: "All"
            case .unread: "Unread"
            case .working: "Working"
            }
        }
    }

    enum Entry: Identifiable {
        case chat(ChatThread)
        case session(SimpleSession)

        var id: String {
            switch self {
            case .chat(let t): t.id
            case .session(let s): s.route
            }
        }

        var date: Date {
            switch self {
            case .chat(let t): t.updatedAt
            case .session(let s): s.date ?? .distantPast
            }
        }
    }

    struct Contents {
        var projects: [Workspace] = []
        var kept: [ChatThread] = []
        var recent: [Entry] = []
        var archived = 0
    }

    @AppEnvironment private var app
    let nav: SimpleNav
    let shown: Bool
    @State private var query = ""
    @State private var filter: Filter = .all
    @State private var rename = RenameDraft()
    @State private var keyboard = false
    @AppStorage("ui.simple.pinnedFolded") private var folded = false
    @FocusState private var searching: Bool
    @Namespace private var glassSpace
    /// Worked out again only when the chats or the search change, not on
    /// every render (postmortem/374).
    @State private var memo = ObservedMemo<String, Contents>()

    /// A page's margin here, and the width a row's mark has at the other end.
    private static let margin: CGFloat = 24

    var body: some View {
        let search = query.trimmingCharacters(in: .whitespaces)
        let c = memo("\(filter.rawValue)|\(search)") { Self.contents(app, search: search, filter: filter) }
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 0) {
                if search.isEmpty { alma }
                if !c.projects.isEmpty || !c.kept.isEmpty {
                    header("Pinned") {
                        Button {
                            Haptics.selection()
                            withAnimation(Motion.snappy) { folded.toggle() }
                        } label: {
                            AstraGlyph(.chevronDown, size: 17, turn: .degrees(folded ? 0 : 180)).corner()
                        }
                        .buttonStyle(.pressable)
                        .accessibilityLabel(folded ? "Expand" : "Collapse")
                    }
                    if !folded || !search.isEmpty {
                        ForEach(c.projects) { project($0) }
                        ForEach(c.kept) { t in chat(t, pinned: true) }
                    }
                }
                header("Recents") { filterMenu(archived: c.archived) }
                if c.recent.isEmpty, app.threadsLoaded {
                    Text(search.isEmpty && filter == .all ? "No chats yet" : "No results")
                        .foregroundStyle(SimplePalette.secondary)
                        .padding(.horizontal, Self.margin)
                        .frame(minHeight: SimpleMetrics.row)
                }
                ForEach(c.recent) { entry in
                    switch entry {
                    case .chat(let t): chat(t, pinned: false)
                    case .session(let s): session(s)
                    }
                }
            }
            .padding(.bottom, 16 + 54)
        }
        .scrollDismissesKeyboard(.immediately)
        .softScrollEdges()
        .refreshable { await app.refreshThreads() }
        .topBand {
            Text(verbatim: "Astra")
                .font(.title.weight(.bold))
                .foregroundStyle(SimplePalette.ink)
                .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
                .padding(.horizontal, Self.margin)
                .accessibilityAddTraits(.isHeader)
        }
        // Laid over the rows, not in the scroll view's own band: from there
        // VoiceOver went on finding its buttons with the drawer shut.
        .overlay(alignment: .bottom) { foot.simpleFootFade(SimplePalette.drawer) }
        .modifier(KeyboardDocked(docked: $keyboard))
        .background(SimplePalette.drawer.ignoresSafeArea())
        .renameThreadSheet($rename)
        // It is kept while it is shut, but opens on every chat.
        .onChange(of: shown) {
            guard !shown else { return }
            searching = false
            query = ""
            filter = .all
        }
    }

    // MARK: Rows

    private var alma: some View {
        Button {
            Haptics.selection()
            nav.show(PersonalRoute.home, in: .chat)
        } label: {
            line { Image("AstraStar").resizable().frame(width: 27, height: 27).frame(width: 24) } title: { Text(verbatim: "Alma") } mark: { EmptyView() }
        }
        .buttonStyle(.pressableRow)
        .padding(.top, 11)
        .accessibilityIdentifier("simpleAlma")
    }

    private func header(_ title: LocalizedStringKey, @ViewBuilder _ corner: () -> some View) -> some View {
        HStack {
            Text(title)
                .font(.subheadline.weight(.semibold))
                .accessibilityAddTraits(.isHeader)
            Spacer()
            corner()
        }
        .foregroundStyle(SimplePalette.secondary)
        .padding(.horizontal, Self.margin)
        .frame(minHeight: SimpleMetrics.row)
        .padding(.top, 24)
    }

    private func filterMenu(archived: Int) -> some View {
        Menu {
            Picker("Filter", selection: $filter) {
                ForEach(Filter.allCases, id: \.self) { Text($0.title).tag($0) }
            }
            .pickerStyle(.inline)
            if archived > 0 {
                Button { nav.show(PersonalRoute.archived, in: .chat) } label: { Label { Text("Archived") } icon: { AstraIcon.archive.image } }
            }
            Button { nav.show(PersonalRoute.trash, in: .chat) } label: { Label { Text("Recently Deleted") } icon: { AstraIcon.trash.image } }
        } label: {
            AstraGlyph(.filter, size: 20)
                .foregroundStyle(filter == .all ? SimplePalette.secondary : SimplePalette.dot)
                .corner()
        }
        .accessibilityLabel("Filter")
        .accessibilityIdentifier("simpleFilter")
    }

    private func project(_ p: Workspace) -> some View {
        Button {
            Haptics.selection()
            nav.show(SimpleRoute.project(p.id), in: .projects)
        } label: {
            line { AstraGlyph(SimpleProjectMark.icon(p.id)).foregroundStyle(SimpleProjectMark.color(p.id)) }
                title: { Text(verbatim: p.displayName) } mark: { EmptyView() }
        }
        .buttonStyle(.pressableRow)
        .contextMenu {
            Button {
                Haptics.selection()
                withAnimation(Motion.snappy) { SimplePins.shared.toggle(p.id, app.pairing?.id) }
            } label: { Label { Text("Unpin") } icon: { AstraIcon.pin.image } }
        }
    }

    @ViewBuilder
    private func chat(_ t: ChatThread, pinned: Bool) -> some View {
        SimpleChatRow(thread: t, icon: pinned ? .message : nil, rename: $rename, nav: nav) { nav.open(t.id) }
            .padding(.horizontal, Self.margin)
    }

    private func session(_ s: SimpleSession) -> some View {
        Button {
            Haptics.selection()
            nav.show(s.route, in: .code)
        } label: {
            line { EmptyView() } title: { Text(verbatim: s.title) } mark: {
                switch s.mark {
                case .waiting: SimpleDot()
                case .working: BotActivityDot()
                case .none, .merged: AstraGlyph(.codeXml, size: 19).foregroundStyle(SimplePalette.faint)
                }
            }
        }
        .buttonStyle(.pressableRow)
        .accessibilityHint(Text(verbatim: s.detail))
    }

    private func line(@ViewBuilder _ icon: () -> some View, @ViewBuilder title: () -> some View, @ViewBuilder mark: () -> some View) -> some View {
        SimpleLine(icon: icon(), title: title(), mark: mark()).padding(.horizontal, Self.margin)
    }

    // MARK: The foot

    private var foot: some View {
        HStack(spacing: 12) {
            if !searching {
                Button {
                    Haptics.selection()
                    app.settingsOpen = true
                } label: {
                    AstraGlyph(.settings)
                        .foregroundStyle(SimplePalette.ink)
                        .frame(width: 48, height: 48)
                        .contentShape(Circle())
                }
                .buttonStyle(.pressable)
                .composerGlassPiece(Circle(), id: "settings", in: glassSpace)
                .accessibilityLabel("Settings")
                .accessibilityIdentifier("simpleSettings")
            }
            HStack(spacing: 4) {
                TextField("Search", text: $query, prompt: Text("Search").foregroundStyle(SimplePalette.faint))
                    .font(.body)
                    .submitLabel(.search)
                    .autocorrectionDisabled()
                    .focused($searching)
                    .accessibilityIdentifier("simpleDrawerSearch")
                if searching || !query.isEmpty {
                    Button {
                        query = ""
                        searching = false
                    } label: {
                        AstraGlyph(.x, size: 18).foregroundStyle(SimplePalette.faint)
                            .frame(width: 32, height: 48)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.pressable)
                    .accessibilityLabel("Close")
                }
            }
            .padding(.leading, 17)
            .padding(.trailing, 6)
            .frame(height: 48)
            .contentShape(Capsule())
            .onTapGesture { searching = true }
            .composerGlassPiece(Capsule(), id: "search", in: glassSpace)
            if !searching {
                Button {
                    Haptics.impact(.light)
                    nav.newChat(app)
                } label: {
                    AstraGlyph(.pencil, size: 23)
                        .foregroundStyle(SimplePalette.onButton)
                        .frame(width: 49, height: 49)
                        .background(SimplePalette.button, in: Circle())
                        .contentShape(Circle())
                }
                .buttonStyle(.pressable)
                .accessibilityLabel("New Chat")
                .accessibilityIdentifier("simpleCompose")
            }
        }
        .animation(Motion.snappy, value: searching)
        .padding(.horizontal, Self.margin)
        .padding(.top, 6)
        // Round buttons in a round corner: they sit a little into the
        // system's margin, as near the screen's foot as its side.
        .padding(.bottom, keyboard || BottomLine.homeInset == 0 ? 8 : -6)
    }

    // MARK: What it lists

    @MainActor
    static func contents(_ app: AppModel, search: String, filter: Filter) -> Contents {
        let s = SimpleChats.sections(app, search: search)
        func passes(_ t: ChatThread) -> Bool {
            switch filter {
            case .all: true
            case .unread: app.unseenReplies[t.id] != nil || app.waitingKind(for: t.id) != nil
            case .working: app.isThreadWorking(t)
            }
        }
        var c = Contents(archived: s.archived)
        c.kept = s.kept.filter { passes($0) }
        if filter == .all {
            let byId = Dictionary(app.projectWorkspaces.map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
            c.projects = SimplePins.shared.ids(app.pairing?.id).compactMap { byId[$0] }
                .filter { search.isEmpty || $0.displayName.localizedCaseInsensitiveContains(search) }
        }
        let sessions = (app.agentFleet(only: app.pairing?.id ?? "").map { SimpleSession.all($0) } ?? []).filter { a in
            // A computer that doesn't say when a chat moved has no place for
            // it in a list by time; the Code page lists it.
            guard a.date != nil, search.isEmpty || a.title.localizedCaseInsensitiveContains(search) else { return false }
            switch filter {
            case .all: return true
            case .unread: return a.mark == .waiting
            case .working: return a.mark == .working
            }
        }
        // Both lists are newest first already: one pass keeps them so.
        var chats = s.recent.filter { passes($0) }[...], agents = sessions[...]
        while let a = agents.first {
            if let t = chats.first, t.updatedAt >= a.date ?? .distantPast {
                c.recent.append(.chat(t))
                chats = chats.dropFirst()
            } else {
                c.recent.append(.session(a))
                agents = agents.dropFirst()
            }
        }
        c.recent += chats.map { .chat($0) }
        return c
    }
}

/// A row of a list by title: an icon if it has one, the title, and a mark.
struct SimpleLine<Icon: View, Title: View, Mark: View>: View {
    let icon: Icon
    let title: Title
    let mark: Mark

    var body: some View {
        HStack(spacing: 0) {
            if Icon.self != EmptyView.self { icon.frame(width: 24, height: 24).padding(.trailing, 16) }
            title
                .font(.body)
                .foregroundStyle(SimplePalette.ink)
                .lineLimit(1)
                .frame(maxWidth: .infinity, alignment: .leading)
            if Mark.self != EmptyView.self { mark.frame(minWidth: 24, minHeight: 24).padding(.leading, 8) }
        }
        .frame(minHeight: SimpleMetrics.row)
        .contentShape(Rectangle())
    }
}

/// Not read yet, or waiting on the reader.
struct SimpleDot: View {
    var color = SimplePalette.dot

    var body: some View { Circle().fill(color).frame(width: 8, height: 8) }
}

/// One chat: its title, and a dot while it works (moving), waits on the
/// reader (amber) or has a reply not read yet (blue). Held, what can be done
/// with it.
struct SimpleChatRow: View {
    @AppEnvironment private var app
    let thread: ChatThread
    var icon: AstraIcon? = nil
    var showsTime = false
    @Binding var rename: RenameDraft
    let nav: SimpleNav
    let action: () -> Void

    var body: some View {
        Button {
            Haptics.selection()
            action()
        } label: {
            label.beforeTap { app.readyThread(thread.id) }
        }
        .buttonStyle(.pressableRow)
        .contextMenu { menu }
    }

    private var label: some View {
        let waiting = app.waitingKind(for: thread.id)
        let unread = app.unseenReplies[thread.id] != nil && !app.shouldSuppressLeadChildUnread(thread)
        return HStack(spacing: 0) {
            if let icon { AstraGlyph(icon).foregroundStyle(SimplePalette.ink).padding(.trailing, 16) }
            Text(thread.displayTitle)
                .font(.body)
                .foregroundStyle(SimplePalette.ink)
                .lineLimit(1)
                .frame(maxWidth: .infinity, alignment: .leading)
            Group {
                if let waiting {
                    SimpleDot(color: Theme.Status.waiting).accessibilityLabel(waiting == .approval ? "Needs approval" : "Waiting for answer")
                } else if app.isThreadWorking(thread) {
                    BotActivityDot().accessibilityLabel("Working…")
                } else if unread {
                    SimpleDot().accessibilityLabel("Unread")
                } else if showsTime {
                    Text(SimpleTime.words(thread.updatedAt)).font(.subheadline).foregroundStyle(SimplePalette.secondary).fixedSize()
                }
            }
            .frame(minWidth: 24)
            .padding(.leading, 8)
        }
        .frame(minHeight: SimpleMetrics.row)
        .contentShape(Rectangle())
    }

    @ViewBuilder private var menu: some View {
        let kept = app.isFavorited(thread)
        Button { rename.begin(thread.id, title: thread.title) } label: { Label { Text("Rename") } icon: { AstraIcon.pencil.image } }
            .disabled(!app.status.isOnline)
        Button {
            Haptics.selection()
            Task { await app.toggleFavorite(thread) }
        } label: { Label { Text(kept ? "Unpin" : "Pin") } icon: { AstraIcon.pin.image } }
        if !thread.isArchived, !thread.isGenerating, !app.hasActiveSubagent(thread.id) {
            Button { Task { await app.archiveThread(thread.id) } } label: { Label { Text("Archive") } icon: { AstraIcon.archive.image } }
                .disabled(!app.status.isOnline)
        }
        // Off the list at once; the computer keeps it 30 days in Recently Deleted.
        Button(role: .destructive) {
            Haptics.impact(.medium)
            nav.left(thread.id)
            Task { await app.deleteThread(thread.id) }
        } label: { Label { Text("Delete") } icon: { AstraIcon.trash.image } }
    }
}

private extension View {
    /// A button at the end of a header, centred over the rows' marks.
    func corner() -> some View {
        frame(width: 24, height: 44).contentShape(Rectangle().inset(by: -8))
    }
}
