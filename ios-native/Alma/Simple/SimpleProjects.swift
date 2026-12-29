import SwiftUI

/// The projects kept at the top, by the phone alone: the computer's sidebar
/// has an order but no pins.
@MainActor @Observable
final class SimplePins {
    static let shared = SimplePins()
    static let key = "simple.pinnedProjects"

    private var lists: [String: [String]] = [:]
    @ObservationIgnored private let defaults: UserDefaults

    init(defaults: UserDefaults = .standard) { self.defaults = defaults }

    /// The pinned projects of the computer `mac`, in the order they were pinned.
    func ids(_ mac: String?) -> [String] {
        let key = MacScope.key(Self.key, mac)
        return lists[key] ?? defaults.stringArray(forKey: key) ?? []
    }

    func toggle(_ id: String, _ mac: String?) {
        var list = ids(mac)
        if let i = list.firstIndex(of: id) { list.remove(at: i) } else { list.append(id) }
        let key = MacScope.key(Self.key, mac)
        lists[key] = list
        defaults.set(list, forKey: key)
    }
}

/// A project's icon and colour. Nobody picks them: its id does, the same
/// every time.
enum SimpleProjectMark {
    static let icons: [AstraIcon] = [.flower, .moon, .bookOpen, .compass, .chartBar, .leaf, .coffee, .rocket,
                                     .palette, .puzzle, .mountain, .sailboat, .lightbulb, .umbrella]

    /// FNV-1a: Swift's own hash differs from one launch to the next.
    static func hash(_ id: String) -> Int {
        var h: UInt32 = 2_166_136_261
        for b in id.utf8 { h = (h ^ UInt32(b)) &* 16_777_619 }
        return Int(h >> 1)
    }

    @MainActor static func icon(_ id: String) -> AstraIcon { SimpleProjectIcons.shared.icon(id) }
    static func color(_ id: String) -> Color { SimplePalette.project[hash(id) / icons.count % SimplePalette.project.count] }
}

/// Which icon each project got, kept on the phone: two projects share one
/// only when there are more projects than icons.
@MainActor
final class SimpleProjectIcons {
    static let shared = SimpleProjectIcons()
    static let key = "simple.projectIcons"

    private var given: [String: Int]
    private let defaults: UserDefaults

    init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
        given = defaults.dictionary(forKey: Self.key) as? [String: Int] ?? [:]
    }

    /// The one its id points at, or the next one along used least.
    func icon(_ id: String) -> AstraIcon {
        let icons = SimpleProjectMark.icons
        if let i = given[id], icons.indices.contains(i) { return icons[i] }
        var uses = [Int](repeating: 0, count: icons.count)
        for i in given.values where icons.indices.contains(i) { uses[i] += 1 }
        let first = SimpleProjectMark.hash(id) % icons.count, fewest = uses.min() ?? 0
        let i = icons.indices.map { (first + $0) % icons.count }.first { uses[$0] == fewest } ?? first
        given[id] = i
        defaults.set(given, forKey: Self.key)
        return icons[i]
    }
}

/// The projects on the computer: the pinned ones, then the rest.
struct SimpleProjectsView: View {
    enum Sort: String { case recent, name, manual }

    struct Row: Identifiable {
        let project: Workspace
        let used: Date?
        var id: String { project.id }
    }

    @AppEnvironment private var app
    let nav: SimpleNav
    @State private var reordering = false
    @AppStorage("ui.simple.projects.sort") private var sort: Sort = .recent
    @State private var query = ""
    @State private var memo = ObservedMemo<String, (pinned: [Row], rest: [Row])>()

    var body: some View {
        let search = query.trimmingCharacters(in: .whitespacesAndNewlines)
        let rows = memo("\(sort.rawValue)|\(search)") {
            Self.rows(app, pins: SimplePins.shared.ids(app.pairing?.id), sort: sort, search: search)
        }
        SimpleTabPage(title: "Projects", prompt: "Search projects", nav: nav, query: $query, refresh: { await app.refreshThreads() }) {
            if !rows.pinned.isEmpty {
                SimpleSectionLabel("Pinned")
                ForEach(rows.pinned) { row($0, pinned: true) }
            }
            if !rows.rest.isEmpty {
                SimpleSectionLabel("All")
                ForEach(rows.rest) { row($0, pinned: false) }
            }
            if rows.pinned.isEmpty, rows.rest.isEmpty {
                if !search.isEmpty {
                    SimpleEmpty(title: "No results")
                } else if app.threadsLoaded {
                    SimpleEmpty(title: "No projects yet", detail: "A project is a folder on your computer. Chats in it can read and change its files.")
                }
            }
        } more: {
            Menu {
                Picker("Sort by", selection: $sort) {
                    Text("Recently used").tag(Sort.recent)
                    Text("Name").tag(Sort.name)
                    Text("Project Order").tag(Sort.manual)
                }
                .pickerStyle(.inline)
                Button { sort = .manual; reordering = true } label: { SimpleBarLabel("Reorder Projects…", .sliders) }
            } label: {
                SimpleBarLabel("Sort by", .filter)
            }
            .accessibilityIdentifier("simpleProjectSort")
        } foot: {
            SimpleWideButton(title: "New Project", icon: .plus) { nav.start = .project }
                .disabled(!app.status.isOnline)
                .opacity(app.status.isOnline ? 1 : 0.4)
                .accessibilityIdentifier("simpleNewProject")
        }
        .sheet(isPresented: $reordering) { ProjectOrderView() }
        .sheet(isPresented: Binding { nav.start == .project } set: { if !$0 { nav.start = nil } }) {
            SimpleNewProject { made, goal in
                if goal.isEmpty {
                    nav.show(SimpleRoute.project(made.id), in: .projects)
                } else {
                    nav.newChat(app, in: made.id, ask: .write)
                    let draft = ShareInbox.Payload(id: "project-\(UUID().uuidString)", text: goal, files: [], at: Date())
                    app.shareDraft = ShareDraft(threadId: nav.home, payload: draft)
                }
            }
        }
    }

    private func row(_ r: Row, pinned: Bool) -> some View {
        Button {
            Haptics.selection()
            nav.openProject(r.id, app)
        } label: {
            HStack(spacing: 16) {
                AstraGlyph(SimpleProjectMark.icon(r.id)).foregroundStyle(SimpleProjectMark.color(r.id))
                Text(r.project.displayName)
                    .font(.allo(.body))
                    .foregroundStyle(SimplePalette.ink)
                    .lineLimit(1)
                Spacer(minLength: 8)
                if let used = r.used {
                    Text(SimpleTime.words(used)).font(.allo(.subheadline)).foregroundStyle(SimplePalette.secondary).fixedSize()
                }
            }
            .padding(.horizontal, SimpleMetrics.margin)
            .frame(minHeight: SimpleMetrics.row)
            .contentShape(Rectangle())
        }
        .buttonStyle(.pressableRow)
        .contextMenu {
            Button {
                Haptics.impact(.light)
                nav.newChat(app, in: r.id, ask: .write)
            } label: { Label { Text("New Chat") } icon: { AstraIcon.pencil.image } }
            Button { nav.show(SimpleRoute.project(r.id), in: .projects) } label: {
                Label("Project chats", systemImage: "checklist")
            }
            pinButton(r.id, pinned: pinned)
        }
    }

    private func pinButton(_ id: String, pinned: Bool) -> some View {
        Button {
            Haptics.selection()
            withAnimation(Motion.snappy) { SimplePins.shared.toggle(id, app.pairing?.id) }
        } label: {
            Label { Text(pinned ? "Unpin" : "Pin") } icon: { AstraIcon.pin.image }
        }
    }

    static func rows(_ app: AppModel, pins: [String], sort: Sort, search: String) -> (pinned: [Row], rest: [Row]) {
        let map = Dictionary(app.workspaces.map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
        var used: [String: Date] = [:]
        let personal = app.personalChatID
        for t in app.threads where t.id != personal && !t.isBackgroundRun {
            guard let wid = t.workspaceId, map[wid] != nil else { continue }
            let root = ThreadGrouping.rootId(of: wid, in: map)
            used[root] = max(used[root] ?? .distantPast, t.updatedAt)
        }
        let order = sort == .manual ? ThreadGrouping.ordered(app.projectWorkspaces, order: app.projectOrder, id: \.id, name: \.displayName) : []
        let index = Dictionary(order.enumerated().map { ($1.id, $0) }, uniquingKeysWith: { a, _ in a })
        let all = app.projectWorkspaces
            .filter { search.isEmpty || $0.displayName.localizedStandardContains(search) }
            .map { Row(project: $0, used: used[$0.id]) }
            .sorted { a, b in
                if sort == .manual { return index[a.id, default: Int.max] < index[b.id, default: Int.max] }
                if sort == .recent, a.used != b.used { return (a.used ?? .distantPast) > (b.used ?? .distantPast) }
                return a.project.displayName.localizedStandardCompare(b.project.displayName) == .orderedAscending
            }
        let rank = Dictionary(pins.enumerated().map { ($1, $0) }, uniquingKeysWith: { a, _ in a })
        return (all.filter { rank[$0.id] != nil }.sorted { rank[$0.id]! < rank[$1.id]! }, all.filter { rank[$0.id] == nil })
    }
}

/// One project: its chats, and a new one in it.
struct SimpleProjectPage: View {
    @AppEnvironment private var app
    let id: String
    let nav: SimpleNav
    @State private var rename = RenameDraft()
    @State private var query = ""
    @State private var searching = false
    @FocusState private var focused: Bool
    @State private var folded: Set<String> = []
    @State private var folders = false
    @State private var memo = ObservedMemo<String, [String: [ChatThread]]>()

    var body: some View {
        let project = app.workspaces.first { $0.id == id }
        let name = project?.displayName ?? String(localized: "Project")
        let search = query.trimmingCharacters(in: .whitespacesAndNewlines)
        let groups = memo("\(id)|\(search)") {
            let matches = Self.chats(app, in: id).filter { search.isEmpty || $0.displayTitle.localizedStandardContains(search) }
            return Dictionary(grouping: matches) { t in
                switch t.gtdStatus {
                case "todo", "in_progress", "done": t.gtdStatus
                default: "inbox"
                }
            }
        }
        let pinned = SimplePins.shared.ids(app.pairing?.id).contains(id)
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 0) {
                SimplePageTitle(Text("Project chats"))
                SimpleLinkNote()
                if groups.isEmpty {
                    if app.threadsLoaded { SimpleEmpty(title: search.isEmpty ? "No chats yet" : "No results") }
                } else {
                    ForEach(ThreadGrouping.gtdStatuses, id: \.id) { status in
                        if let rows = groups[status.id] {
                            section(status.id, title: status.title, rows: rows, filtered: !search.isEmpty)
                        }
                    }
                }
            }
            .padding(.bottom, 24)
        }
        .scrollDismissesKeyboard(.immediately)
        .simpleScrollEdges()
        .background(SimplePalette.page.ignoresSafeArea())
        .refreshable { await app.refreshThreads() }
        .simpleFootBand {
            if searching {
                SimpleSearchBar(prompt: "Search chats", query: $query, focused: $focused) { searching = false }
            } else {
                SimpleWideButton(title: "New Chat", icon: .plus) { nav.newChat(app, in: id, ask: .write) }
                    .padding(.top, 6)
            }
        }
        .barWithoutTitle(Text(verbatim: name), project: id)
        .barYieldsToReading()
        .toolbar {
            ToolbarItem(placement: .topBarTrailing) {
                Button {
                    if searching { focused = true } else { searching = true }
                } label: { SimpleBarLabel("Search", .search) }
                .accessibilityIdentifier("simpleSearch")
            }
            ToolbarItem(placement: .topBarTrailing) {
                Menu {
                    if project != nil {
                        Button { folders = true } label: { SimpleBarLabel("More Folders…", .folder) }
                            .disabled(!app.status.isOnline)
                    }
                    Button {
                        Haptics.selection()
                        SimplePins.shared.toggle(id, app.pairing?.id)
                    } label: { Label { Text(pinned ? "Unpin" : "Pin") } icon: { AstraIcon.pin.image } }
                } label: {
                    SimpleBarLabel("More", .ellipsis)
                }
            }
        }
        .sheet(isPresented: $folders) {
            if let project {
                MoreFoldersSheet(title: project.displayName, initial: project.folders, browsable: project.remoteHostId == nil) { paths in
                    try await app.setProjectFolders(project.id, paths)
                }
            }
        }
        .renameThreadSheet($rename)
    }

    @ViewBuilder
    private func section(_ key: String, title: String, rows: [ChatThread], filtered: Bool) -> some View {
        let collapsed = !filtered && folded.contains(key)
        Button {
            Haptics.selection()
            withAnimation(Motion.snappy) {
                if collapsed { folded.remove(key) } else { folded.insert(key) }
            }
        } label: {
            HStack(spacing: 6) {
                Text(verbatim: "\(title) · \(rows.count)")
                if !filtered { AstraGlyph(.chevronDown, size: 14, turn: .degrees(collapsed ? -90 : 0)) }
            }
            .font(.allo(.subheadline))
            .foregroundStyle(SimplePalette.secondary)
            .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
            .contentShape(Rectangle())
        }
        .buttonStyle(.pressableRow)
        .padding(.top, 18)
        .padding(.horizontal, SimpleMetrics.margin)
        .disabled(filtered)
        .accessibilityValue(collapsed ? Text("Collapsed") : Text("Expanded"))
        .accessibilityIdentifier("simpleGroup.\(key)")
        if !collapsed {
            ForEach(rows) { t in
                SimpleChatRow(thread: t, showsTime: true, rename: $rename, nav: nav) {
                    // Returning from a chat's list replaces the previous discussion.
                    // Keep the project root as Back for a list opened directly.
                    if nav.path.count == 2, nav.path.last == SimpleRoute.project(id) {
                        nav.path = [t.id]
                    } else {
                        nav.path.append(t.id)
                    }
                }
                .accessibilityIdentifier("simpleProjectChat.\(t.id)")
                .padding(.horizontal, SimpleMetrics.margin)
            }
        }
    }

    static func chats(_ app: AppModel, in id: String) -> [ChatThread] {
        let map = Dictionary(app.workspaces.map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
        let personal = app.personalChatID
        return app.threads.filter { t in
            guard t.id != personal, !t.isArchived, !t.isBackgroundRun || app.isFavorited(t), let wid = t.workspaceId, map[wid] != nil else { return false }
            return ThreadGrouping.rootId(of: wid, in: map) == id
        }
    }
}
