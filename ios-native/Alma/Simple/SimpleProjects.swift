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
    enum Sort: String { case recent, name }

    struct Row: Identifiable {
        let project: Workspace
        let used: Date?
        var id: String { project.id }
    }

    @AppEnvironment private var app
    let nav: SimpleNav
    @AppStorage("ui.simple.projects.sort") private var sort: Sort = .recent
    @State private var query = ""
    @State private var creating = false
    @State private var memo = ObservedMemo<String, (pinned: [Row], rest: [Row])>()

    var body: some View {
        let search = query.trimmingCharacters(in: .whitespaces)
        let rows = memo("\(sort.rawValue)|\(search)") {
            Self.rows(app, pins: SimplePins.shared.ids(app.pairing?.id), sort: sort, search: search)
        }
        SimpleTabPage(title: "Projects", nav: nav, query: $query, refresh: { await app.refreshThreads() }) {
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
                }
                .pickerStyle(.inline)
            } label: {
                SimpleBarLabel("Sort by", .filter)
            }
            .accessibilityIdentifier("simpleProjectSort")
        } foot: {
            SimpleWideButton(title: "New Project", icon: .plus) { creating = true }
                .disabled(!app.status.isOnline)
                .opacity(app.status.isOnline ? 1 : 0.4)
                .accessibilityIdentifier("simpleNewProject")
        }
        .sheet(isPresented: $creating) {
            NewProjectSheet { made in nav.show(SimpleRoute.project(made.id), in: .projects) }
        }
    }

    private func row(_ r: Row, pinned: Bool) -> some View {
        Button {
            Haptics.selection()
            nav.path = [SimpleRoute.project(r.id)]
        } label: {
            HStack(spacing: 16) {
                AstraGlyph(SimpleProjectMark.icon(r.id)).foregroundStyle(SimpleProjectMark.color(r.id))
                Text(r.project.displayName)
                    .font(.body)
                    .foregroundStyle(SimplePalette.ink)
                    .lineLimit(1)
                Spacer(minLength: 8)
                if let used = r.used {
                    Text(SimpleTime.words(used)).font(.subheadline).foregroundStyle(SimplePalette.secondary).fixedSize()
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
        for t in app.threads where !t.isBackgroundRun {
            guard let wid = t.workspaceId, map[wid] != nil else { continue }
            let root = ThreadGrouping.rootId(of: wid, in: map)
            used[root] = max(used[root] ?? .distantPast, t.updatedAt)
        }
        let all = app.projectWorkspaces
            .filter { search.isEmpty || $0.displayName.localizedCaseInsensitiveContains(search) }
            .map { Row(project: $0, used: used[$0.id]) }
            .sorted { a, b in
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
    @State private var memo = ObservedMemo<String, [ChatThread]>()

    var body: some View {
        let project = app.workspaces.first { $0.id == id }
        let name = project?.displayName ?? String(localized: "Project")
        let chats = memo(id) { Self.chats(app, in: id) }
        let pinned = SimplePins.shared.ids(app.pairing?.id).contains(id)
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 0) {
                HStack(spacing: 12) {
                    AstraGlyph(SimpleProjectMark.icon(id), size: 28).foregroundStyle(SimpleProjectMark.color(id))
                    Text(verbatim: name)
                        .font(.title2.weight(.semibold))
                        .foregroundStyle(SimplePalette.title)
                        .lineLimit(2)
                }
                .padding(.horizontal, SimpleMetrics.margin)
                .padding(.top, 14)
                .accessibilityElement(children: .combine)
                .accessibilityAddTraits(.isHeader)
                SimpleLinkNote()
                if chats.isEmpty {
                    if app.threadsLoaded { SimpleEmpty(title: "No chats yet") }
                } else {
                    SimpleSectionLabel("Chats")
                    ForEach(chats) { t in
                        SimpleChatRow(thread: t, showsTime: true, rename: $rename, nav: nav) { nav.path.append(t.id) }
                            .padding(.horizontal, SimpleMetrics.margin)
                    }
                }
            }
            .padding(.bottom, 24)
        }
        .softScrollEdges()
        .simpleTopFade()
        .background(SimplePalette.page.ignoresSafeArea())
        .refreshable { await app.refreshThreads() }
        .simpleFootBand {
            SimpleWideButton(title: "New Chat", icon: .plus) { nav.newChat(app, in: id, ask: .write) }
                .padding(.top, 6)
                .padding(.bottom, BottomLine.homeInset == 0 ? 8 : 0)
        }
        .barWithoutTitle(Text(verbatim: name))
        .barYieldsToReading()
        .toolbar {
            ToolbarItem(placement: .topBarTrailing) {
                Menu {
                    Button {
                        Haptics.selection()
                        SimplePins.shared.toggle(id, app.pairing?.id)
                    } label: { Label { Text(pinned ? "Unpin" : "Pin") } icon: { AstraIcon.pin.image } }
                } label: {
                    SimpleBarLabel("More", .ellipsis)
                }
            }
        }
        .renameThreadSheet($rename)
    }

    static func chats(_ app: AppModel, in id: String) -> [ChatThread] {
        let map = Dictionary(app.workspaces.map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
        return app.threads.filter { t in
            guard !t.isArchived, !t.isBackgroundRun || app.isFavorited(t), let wid = t.workspaceId, map[wid] != nil else { return false }
            return ThreadGrouping.rootId(of: wid, in: map) == id
        }
    }
}
