import SwiftUI

/// The chats a list shows: the kept ones, then the rest, newest first.
enum SimpleChats {
    struct Sections {
        var kept: [ChatThread] = []
        var recent: [ChatThread] = []
        var archived = 0
    }

    /// Keep the full history accessible while searching.
    @MainActor
    static func sections(_ app: AppModel, search: String) -> Sections {
        var s = Sections()
        let personal = app.personalChatID
        for t in app.threads where t.id != personal {
            let kept = app.isFavorited(t) || t.sidebarPinSlot != nil
            // Runs Alma started by herself, unless the reader kept one.
            if t.isBackgroundRun, !kept { continue }
            if search.isEmpty {
                if t.isArchived { s.archived += 1; continue }
            } else if !t.displayTitle.localizedStandardContains(search) {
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
        case all, unread, working, later

        var title: LocalizedStringKey {
            switch self {
            case .all: "All"
            case .unread: "Unread"
            case .working: "Working"
            case .later: "Later"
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
    @State private var expanded = false
    @State private var batchArchive = false
    @State private var today = Calendar.current.startOfDay(for: Date())
    @State private var query = ""
    @State private var filter: Filter = .all
    @State private var rename = RenameDraft()
    @AppStorage(MacScope.active("threads.later")) private var laterRaw = ""
    @State private var keyboard = false
    @AppStorage("ui.simple.pinnedFolded") private var folded = false
    @State private var gearAngle: Double = 0
    @State private var composeTilt: Double = 0
    @FocusState private var searching: Bool
    /// Worked out again only when the chats or the search change, not on
    /// every render (postmortem/374).
    @State private var memo = ObservedMemo<String, Contents>()

    /// A page's margin here, and the width a row's mark has at the other end.
    private static let margin: CGFloat = 24

    /// Calendar days, not a fixed number of seconds (DST and time-zone changes).
    static func cutoff(at now: Date, calendar: Calendar = .current) -> Date {
        let day = calendar.startOfDay(for: now)
        return calendar.date(byAdding: .day, value: -1, to: day) ?? day
    }

    var body: some View {
        let search = query.trimmingCharacters(in: .whitespacesAndNewlines)
        let c = memo("\(filter.rawValue)|\(laterRaw)|\(app.personalChatID ?? "")|\(search)") {
            Self.contents(app, search: search, filter: filter, later: ThreadLater.decode(laterRaw))
        }
        let cutoff = Self.cutoff(at: today)
        let recent = search.isEmpty && filter == .all && !expanded
            ? c.recent.prefix(while: { $0.date >= cutoff }) : c.recent[...]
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
                ForEach(recent) { entry in
                    switch entry {
                    case .chat(let t): chat(t, pinned: false)
                    case .session(let s): session(s)
                    }
                }
                if recent.count < c.recent.count {
                    Button {
                        withAnimation(.easeOut(duration: 0.18)) { expanded = true }
                    } label: {
                        HStack(spacing: 6) {
                            Text("Show more").font(.allo(.callout))
                            AstraGlyph(.chevronDown, size: 15)
                        }
                        .foregroundStyle(SimplePalette.secondary)
                        .frame(maxWidth: .infinity, minHeight: SimpleMetrics.row, alignment: .leading)
                        .contentShape(Rectangle())
                    }
                    .padding(.horizontal, Self.margin)
                    .buttonStyle(.pressableRow)
                    .accessibilityIdentifier("simpleDrawer.showMore")
                }
            }
            // Space below the last row above the bottom bar inset.
            .padding(.bottom, 16)
        }
        .scrollDismissesKeyboard(.immediately)
        .scrollIndicators(.hidden)
        .simpleBareEdges()
        .refreshable { await app.refreshThreads() }
        .safeAreaInset(edge: .top, spacing: 0) {
            Text(verbatim: "Astra")
                .font(.custom("TimesNewRomanPSMT", size: 34, relativeTo: .largeTitle))
                .foregroundStyle(SimplePalette.ink)
                .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
                .padding(.horizontal, Self.margin)
                .padding(.top, 2)
                .padding(.bottom, 6)
                .background(alignment: .bottom) { SimpleTopGlass(page: SimplePalette.drawer) }
                .accessibilityAddTraits(.isHeader)
        }
        .simpleFootBand(page: SimplePalette.drawer) { foot }
        .modifier(KeyboardDocked(docked: $keyboard))
        .background(SimplePalette.drawer.ignoresSafeArea())
        .renameThreadSheet($rename)
        .sheet(isPresented: $batchArchive) { SimpleArchivePicker() }
        // It is kept while it is shut, but opens on every chat.
        .onReceive(NotificationCenter.default.publisher(for: .NSCalendarDayChanged)) { _ in
            today = Calendar.current.startOfDay(for: Date())
        }
        .task(id: nav.drawer) {
            today = Calendar.current.startOfDay(for: Date())
            guard !nav.drawer else { return }
            searching = false
            try? await Task.sleep(for: .milliseconds(500))
            guard !Task.isCancelled else { return }
            expanded = false
            query = ""
            filter = .all
        }
    }

    // MARK: Rows

    private var alma: some View {
        Button {
            nav.show(PersonalRoute.home, in: .chat)
        } label: {
            line { Image("AstraStar").resizable().frame(width: 27, height: 27).frame(width: 24) } title: { Text(verbatim: "Astra") } mark: { EmptyView() }
        }
        .buttonStyle(.pressableRow)
        .padding(.top, 11)
        .accessibilityIdentifier("simpleAlma")
    }

    private func header(_ title: LocalizedStringKey, @ViewBuilder _ corner: () -> some View) -> some View {
        HStack {
            Text(title)
                .font(.allo(.subheadline, weight: .semibold))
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
            Button { batchArchive = true } label: { SimpleBarLabel("批量归档", .archive) }
                .disabled(!app.status.isOnline)
                .accessibilityIdentifier("simpleArchivePicker")
            Button { nav.show(PersonalRoute.sessions, in: .chat) } label: { SimpleBarLabel("Background Sessions", .clock) }
            Button { nav.show(PersonalRoute.memory, in: .chat) } label: { SimpleBarLabel("About you", .brain) }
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
            nav.openProject(p.id, app)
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
        SimpleChatRow(thread: t, icon: pinned ? .message : nil, rename: $rename, nav: nav) { nav.openChat(t.id, app) }
            .padding(.horizontal, Self.margin)
            .drawerSelection(nav.isCurrentChat(t.id))
    }

    private func session(_ s: SimpleSession) -> some View {
        Button {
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
        .drawerSelection(nav.tab == .code && (nav.drawer ? nav.drawerPage : nav.path.last) == s.route)
        .accessibilityHint(Text(verbatim: s.detail))
    }

    private func line(@ViewBuilder _ icon: () -> some View, @ViewBuilder title: () -> some View, @ViewBuilder mark: () -> some View) -> some View {
        SimpleLine(icon: icon(), title: title(), mark: mark()).padding(.horizontal, Self.margin)
    }

    // MARK: The foot

    private var foot: some View {
        HStack(spacing: 12) {
            if !searching {
                SimpleGlassButton(title: "Settings", icon: .settings, size: 48, spinAngle: gearAngle) {
                    withAnimation(.spring(duration: 0.36, bounce: 0.18)) { gearAngle += 90 }
                    app.settingsOpen = true
                }
                .accessibilityIdentifier("simpleSettings")
                .transition(.scale(scale: 0.78).combined(with: .opacity))
            }
            SimpleSearchField(query: $query, focused: $searching, height: 48, identifier: "simpleDrawerSearch")
            if searching || !query.isEmpty {
                SimpleGlassButton(title: "Close", icon: .x, size: 48) {
                    query = ""
                    searching = false
                }
                .transition(.scale(scale: 0.78).combined(with: .opacity))
            } else {
                Button {
                    withAnimation(.spring(duration: 0.14, bounce: 0.25)) { composeTilt = -12 }
                    Task { @MainActor in
                        try? await Task.sleep(for: .milliseconds(110))
                        withAnimation(.spring(duration: 0.26, bounce: 0.32)) { composeTilt = 0 }
                    }
                    nav.newChat(app)
                } label: {
                    AstraGlyph(.pencil, size: 23, turn: .degrees(composeTilt))
                        .foregroundStyle(SimplePalette.onButton)
                        .frame(width: 49, height: 49)
                        .background(SimplePalette.button, in: Circle())
                        .contentShape(Circle())
                }
                .buttonStyle(.pressable)
                .accessibilityLabel("New Chat")
                .accessibilityIdentifier("simpleCompose")
                .transition(.scale(scale: 0.78).combined(with: .opacity))
            }
        }
        .animation(Motion.snappy, value: searching)
        .padding(.horizontal, Self.margin)
        .padding(.top, 14)
        // Round buttons in a round corner: they sit a little into the
        // system's margin, as near the screen's foot as its side.
        .padding(.bottom, keyboard || BottomLine.homeInset == 0 ? 8 : 4)
        .background {
            LinearGradient(stops: [
                .init(color: SimplePalette.drawer.opacity(0), location: 0),
                .init(color: SimplePalette.drawer.opacity(0.32), location: 0.35),
                .init(color: SimplePalette.drawer.opacity(0.72), location: 0.72),
                .init(color: SimplePalette.drawer.opacity(0.95), location: 1),
            ], startPoint: .top, endPoint: .bottom)
            .padding(.top, -28)
            .ignoresSafeArea(edges: .bottom)
            .allowsHitTesting(false)
        }
    }

    // MARK: What it lists

    @MainActor
    static func contents(_ app: AppModel, search: String, filter: Filter, later: [String: Date] = [:]) -> Contents {
        let s = SimpleChats.sections(app, search: search)
        func passes(_ t: ChatThread) -> Bool {
            switch filter {
            case .all: true
            case .unread: app.unseenReplies[t.id] != nil || app.waitingKind(for: t.id) != nil
            case .working: app.isThreadWorking(t)
            case .later: (later[t.id] ?? .distantPast) > .now
            }
        }
        var c = Contents(archived: s.archived)
        c.kept = s.kept.filter { passes($0) }
        if filter == .all {
            let byId = Dictionary(app.projectWorkspaces.map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
            c.projects = SimplePins.shared.ids(app.pairing?.id).compactMap { byId[$0] }
                .filter { search.isEmpty || $0.displayName.localizedStandardContains(search) }
        }
        let sessions = (app.agentFleet(only: app.pairing?.id ?? "").map { SimpleSession.all($0) } ?? []).filter { a in
            // A computer that doesn't say when a chat moved has no place for
            // it in a list by time; the Code page lists it.
            guard a.date != nil, search.isEmpty || a.title.localizedStandardContains(search) || a.detail.localizedStandardContains(search) else { return false }
            switch filter {
            case .all: return true
            case .unread: return a.mark == .waiting
            case .working: return a.mark == .working
            case .later: return false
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

/// Uses the same eligibility and lead-first cascade as the full thread list.
/// Filtering never drops a selection or includes the personal conversation.
private struct SimpleArchivePicker: View {
    @AppEnvironment private var app
    @Environment(\.dismiss) private var close
    @State private var selected = Set<String>()
    @State private var search = ""
    @State private var busy = false
    @State private var undo: [String] = []
    @State private var failed = false

    var body: some View {
        let rows = SimpleChats.sections(app, search: search.trimmingCharacters(in: .whitespacesAndNewlines))
        let eligible = (rows.kept + rows.recent).filter { app.canArchive($0) }
        NavigationStack {
            SimpleSheetPage(title: "批量归档") {
                if !undo.isEmpty {
                    Button {
                        busy = true
                        Task {
                            for id in undo { await app.unarchiveThread(id) }
                            undo = []
                            busy = false
                        }
                    } label: {
                        SimpleGroup { SimpleGroupRow(icon: .refresh, title: "撤销归档") {} }
                    }
                }
                if eligible.isEmpty { SimpleNote(words: "没有可归档的对话") }
                LazyVStack(spacing: 0) {
                    ForEach(eligible) { thread in
                        let on = selected.contains(thread.id)
                        Button {
                            if on { selected.remove(thread.id) } else { selected.insert(thread.id) }
                        } label: {
                            SimpleGroupRow(icon: on ? .circleCheck : .message, title: "\(thread.displayTitle)") {}
                        }
                        .accessibilityIdentifier("simpleArchive.\(thread.id)")
                        .accessibilityAddTraits(on ? .isSelected : [])
                    }
                }
                .background(SimplePalette.card, in: RoundedRectangle(cornerRadius: 26, style: .continuous))
                .clipShape(RoundedRectangle(cornerRadius: 26, style: .continuous))
            }
            .buttonStyle(.pressableRow)
            .disabled(busy)
            .searchable(text: $search, prompt: "Search")
            .interactiveDismissDisabled(busy)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button { close() } label: { SimpleBarLabel("Close", .x) }.disabled(busy)
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("归档 \(selected.count)") {
                        busy = true
                        Task {
                            let done = await app.archiveThreads(selected)
                            undo = done.undo
                            failed = done.count < selected.count
                            selected = []
                            busy = false
                        }
                    }
                    .disabled(selected.isEmpty || busy || !app.status.isOnline)
                }
            }
            .alert("部分对话未能归档", isPresented: $failed) { Button("OK", role: .cancel) {} }
        }
        .presentationBackground(SimplePalette.sheet)
    }
}

private extension View {
    func drawerSelection(_ selected: Bool) -> some View {
        background {
            if selected {
                RoundedRectangle(cornerRadius: 15, style: .continuous)
                    .fill(SimplePalette.pill)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 2)
            }
        }
        .accessibilityAddTraits(selected ? .isSelected : [])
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
                .font(.allo(.body))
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
    @AppStorage(MacScope.active("threads.later")) private var laterRaw = ""
    let thread: ChatThread
    var icon: AstraIcon? = nil
    var showsTime = false
    @Binding var rename: RenameDraft
    let nav: SimpleNav
    let action: () -> Void

    var body: some View {
        Button(action: action) {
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
                .font(.allo(.body))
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
                    Text(SimpleTime.words(thread.updatedAt)).font(.allo(.subheadline)).foregroundStyle(SimplePalette.secondary).fixedSize()
                }
            }
            .frame(minWidth: 24)
            .padding(.leading, 8)
        }
        .frame(minHeight: SimpleMetrics.row)
        .contentShape(Rectangle())
    }

    private func setLater(_ date: Date?) {
        let known = Set(app.threads.map(\.id))
        var current = ThreadLater.decode(laterRaw).filter { $0.value > .now && known.contains($0.key) }
        current[thread.id] = date
        laterRaw = ThreadLater.encode(current)
    }

    @ViewBuilder private var menu: some View {
        let kept = app.isFavorited(thread)
        Button { rename.begin(thread.id, title: thread.title) } label: { Label { Text("Rename") } icon: { AstraIcon.pencil.image } }
            .disabled(!app.status.isOnline)
        Button {
            Haptics.selection()
            Task { await app.toggleFavorite(thread) }
        } label: { Label { Text(kept ? "Unpin" : "Pin") } icon: { AstraIcon.pin.image } }
        if app.unseenReplies[thread.id] != nil {
            Button { app.markReplySeen(thread.id) } label: { SimpleBarLabel("Mark as Read", .circleCheck) }
        }
        Menu {
            if (ThreadLater.decode(laterRaw)[thread.id] ?? .distantPast) > .now {
                Button { setLater(nil) } label: { SimpleBarLabel("Remove from Later", .x) }
            }
            ForEach(LaterChoice.all(from: .now), id: \.date) { choice in
                Button(choice.title) { setLater(choice.date) }
            }
        } label: { SimpleBarLabel("Later", .clock) }
        if showsTime {
            Menu {
                ForEach(ThreadGrouping.gtdStatuses, id: \.id) { status in
                    Button {
                        Haptics.selection()
                        Task { await app.setThreadStatus(thread.id, to: status.id) }
                    } label: {
                        Label(status.title, systemImage: thread.gtdStatus == status.id ? "checkmark" : status.symbol)
                    }
                    .disabled(status.id == "archived" && !app.canArchive(thread))
                }
            } label: { Label("Set Status", systemImage: "checklist") }
            .disabled(!app.status.isOnline)
        } else if app.canArchive(thread) {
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
