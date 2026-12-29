import SwiftUI

/// One of the agents' chats on a computer, as a row says it.
struct SimpleSession: Identifiable, Equatable {
    enum Mark { case none, waiting, working, merged }

    /// The herdr tab.
    let id: String
    let workspaceID: String
    let agent: AgentKind?
    let title: String
    let detail: String
    let mark: Mark
    let date: Date?

    /// The recent task is the conversation. Sibling panes remain accessible
    /// from the task's menu without a second list before the transcript.
    let leadID: String
    let hasSiblings: Bool
    var route: String { AgentRoute.pane(leadID) }

    /// Every tab an agent has run in, the last used first.
    @MainActor
    static func all(_ fleet: AgentFleet) -> [SimpleSession] {
        let snapshot = fleet.snapshot
        let found = snapshot.tabs.compactMap { tab -> SimpleSession? in
            let panes = snapshot.panes(in: tab)
            guard let lead = snapshot.leadPane(in: tab), let name = lead.agent ?? lead.sessionAgent else { return nil }
            let agent = AgentKind(rawValue: name)
            let status = panes.lazy.filter { $0.agent != nil }.map { fleet.shownStatus($0) }.min() ?? .unknown
            let pr = fleet.pr(for: tab, in: snapshot)?.target.pr
            let who = agent?.title ?? name
            let mark: Mark
            let state: String
            if status == .blocked {
                (mark, state) = (.waiting, String(localized: "Waiting for you"))
            } else if status == .working {
                (mark, state) = (.working, String(localized: "Working"))
            } else if status == .done, !fleet.isReadDone(tab, in: snapshot) {
                (mark, state) = (.waiting, String(localized: "Done"))
            } else if let pr, pr.state == .merged {
                (mark, state) = (.merged, String(localized: "PR #\(pr.number) merged"))
            } else {
                (mark, state) = (.none, snapshot.workspace(tab.workspaceID)?.label ?? "")
            }
            return SimpleSession(id: tab.id, workspaceID: tab.workspaceID, agent: agent, title: snapshot.title(of: tab),
                                 detail: [state, who].filter { !$0.isEmpty }.joined(separator: " · "), mark: mark,
                                 date: snapshot.lastActive(of: tab), leadID: lead.id, hasSiblings: panes.count > 1)
        }
        return found.enumerated()
            .sorted { a, b in
                let (x, y) = (a.element.date ?? .distantPast, b.element.date ?? .distantPast)
                return x != y ? x > y : a.offset < b.offset
            }
            .map(\.element)
    }
}

/// The agents that write code on the computer: which computer, and their
/// chats. The full page of them (workspaces, archive, boards) is in the menu.
struct SimpleCodeView: View {
    enum Filter: String, CaseIterable {
        case all, waiting, working, merged

        var title: LocalizedStringKey {
            switch self {
            case .all: "All"
            case .waiting: "Needs attention"
            case .working: "Working"
            case .merged: "Merged"
            }
        }

        func includes(_ mark: SimpleSession.Mark) -> Bool {
            switch self {
            case .all: true
            case .waiting: mark == .waiting
            case .working: mark == .working
            case .merged: mark == .merged
            }
        }
    }

    @AppEnvironment private var app
    let nav: SimpleNav
    /// The agent the last task was started with.
    @AppStorage("ui.simple.code.agent") private var lastAgent = AgentKind.claude.rawValue
    @State private var query = ""
    @State private var filter: Filter = .all
    @State private var memo = ObservedMemo<String, [SimpleSession]>()
    @State private var newWorkspace = false
    @State private var addingDevice = false
    @State private var startError: String?

    private var fleet: AgentFleet? { app.agentFleet(only: app.pairing?.id ?? "") }

    var body: some View {
        let fleet = fleet
        let sessions = memo(app.pairing?.id ?? "") {
            app.agentFleet(only: app.pairing?.id ?? "").map { SimpleSession.all($0) } ?? []
        }
        SimpleTabPage(title: "Code", prompt: "Filter sessions", nav: nav, query: $query, refresh: { fleet?.kick() }) {
            SimpleSectionLabel("Device")
            device.padding(.bottom, 2)
            tasks(fleet, sessions)
        } more: {
            Menu {
                Picker("Filter", selection: $filter) {
                    ForEach(Filter.allCases, id: \.self) { value in
                        Text(value.title).tag(value)
                    }
                }
                .pickerStyle(.inline)
                Button {
                    Haptics.selection()
                    newWorkspace = true
                } label: { Label { Text("New Workspace") } icon: { AstraIcon.folder.image } }
                    .disabled(!ready(fleet))
                Button {
                    Haptics.selection()
                    nav.path = [AgentRoute.home]
                } label: { SimpleBarLabel("All agents", .squareTerminal) }
                Button { nav.path = [AgentRoute.spaces] } label: { SimpleBarLabel("Workspaces", .folder) }
                Button { nav.path = [AgentRoute.boards] } label: { SimpleBarLabel("Boards", .layoutGrid) }
                Button { nav.path = [AgentRoute.legion] } label: { SimpleBarLabel("Legion", .users) }
                Button { nav.path = [AgentRoute.archived] } label: { SimpleBarLabel("Archived", .archive) }
            } label: {
                SimpleBarLabel("More", .ellipsis)
            }
            .accessibilityIdentifier("simpleCodeMore")
        } foot: {
            SimpleComposerLook(hint: "Start a coding task", write: { start(fleet, sessions) },
                               dictate: { start(fleet, sessions, voice: .dictate) }) {
                Menu { starters(fleet) } label: { SimpleRoundGlyph { AstraGlyph(.plus, size: 22) } }
                    .menuOrder(.fixed)
                    .accessibilityLabel("Start a coding task")
            }
            .disabled(!ready(fleet))
            .opacity(ready(fleet) ? 1 : 0.4)
        }
        .onChange(of: app.pairing?.id) {
            filter = .all
            query = ""
        }
        .onChange(of: nav.start, initial: true) {
            guard nav.start == .task else { return }
            nav.start = nil
            start(fleet, sessions)
        }
        .sheet(isPresented: $addingDevice) {
            PairingView(onDone: { addingDevice = false })
        }
        .sheet(isPresented: $newWorkspace) {
            if let member = fleet?.primary {
                NewWorkspaceSheet(computers: [member], computerID: member.id, folders: Self.folders) { target, _, pane in
                    if let pane { app.requestedThreadId = AgentRoute.pane(HerdrScope.scoped(pane, target.scope)) }
                }
            }
        }
        .alert("Couldn't start the task", isPresented: Binding(get: { startError != nil }, set: { if !$0 { startError = nil } })) {
            Button("OK", role: .cancel) {}
        } message: {
            Text(startError ?? "")
        }
    }

    // MARK: The computer

    private var device: some View {
        Menu {
            if !app.status.isOnline {
                Button { app.retryConnection() } label: { SimpleBarLabel("Reconnect", .refresh) }
                    .disabled(app.pairing == nil)
            }
            Picker("Device", selection: Binding(get: { app.pairing?.id ?? "" }, set: { id in
                guard !id.isEmpty, id != app.pairing?.id else { return }
                Haptics.selection()
                app.switchTo(id)
            })) {
                ForEach(app.pairings) { p in
                    let offline = p.id == app.pairing?.id && !app.status.isOnline
                    Label { Text(p.title) } icon: { AstraIcon.monitor.image.opacity(offline ? 0.45 : 1) }.tag(p.id)
                }
            }
            .pickerStyle(.inline)
            Divider()
            Button { addingDevice = true } label: { SimpleBarLabel("Add a Device", .plus) }
        } label: { deviceRow }
        .menuOrder(.fixed)
        .buttonStyle(.plain)
        .accessibilityIdentifier("simpleCodeDevice")
    }

    private var deviceRow: some View {
        HStack(spacing: 16) {
            AstraGlyph(.monitor)
                .overlay(alignment: .topTrailing) {
                    Circle().fill(app.status.isOnline ? SimplePalette.online : SimplePalette.faint)
                        .frame(width: 7, height: 7)
                        .offset(x: 2, y: -1)
                }
            Text(app.pairing?.title ?? app.agents?.backend.displayName ?? String(localized: "Your computer"))
                .font(.allo(.body))
                .lineLimit(1)
            Spacer(minLength: 8)
            Group {
                switch app.status {
                case .online: EmptyView()
                case .connecting: Text("Connecting…")
                case .offline: Text("Offline")
                case .unpaired: Text("Not paired")
                }
            }
            .font(.allo(.subheadline))
            .foregroundStyle(SimplePalette.secondary)
            .lineLimit(1)
            VStack(spacing: -4) {
                AstraGlyph(.chevronDown, size: 14, turn: .degrees(180))
                AstraGlyph(.chevronDown, size: 14)
            }
        }
        .foregroundStyle(SimplePalette.ink)
        .padding(.horizontal, SimpleMetrics.margin)
        .frame(minHeight: SimpleMetrics.row)
        .contentShape(Rectangle())
        .accessibilityValue(app.status.isOnline ? Text("Connected") : Text(verbatim: ""))
    }

    // MARK: Their chats

    @ViewBuilder
    private func tasks(_ fleet: AgentFleet?, _ sessions: [SimpleSession]) -> some View {
        let search = query.trimmingCharacters(in: .whitespacesAndNewlines)
        let shown = sessions.filter {
            filter.includes($0.mark) && (search.isEmpty || $0.title.localizedStandardContains(search) || $0.detail.localizedStandardContains(search))
        }
        if let model = fleet?.primary?.model, !model.herdrOnline, let setup = model.herdrSetup, setup.phase != .unsupported {
            CoreSetupRow(setup: setup, agents: model)
                .padding(.horizontal, SimpleMetrics.margin)
                .padding(.top, 30)
        } else if fleet?.herdrOnline == false {
            SimpleEmpty(title: "herdr isn't running on this computer")
        } else if fleet == nil || fleet?.primary?.model.available == false {
            if app.status.isOnline {
                SimpleEmpty(title: "No coding agents on this computer", detail: "Update Alma on the computer, then set up herdr in its settings.")
            }
        } else if !sessions.isEmpty {
            if filter == .all {
                SimpleSectionLabel("Recent tasks")
            } else {
                Button { filter = .all } label: {
                    HStack(spacing: 8) {
                        Text(filter.title)
                        AstraGlyph(.x, size: 15)
                    }
                    .font(.allo(.subheadline))
                    .foregroundStyle(SimplePalette.ink)
                    .padding(.horizontal, 14)
                    .frame(minHeight: 34)
                    .background(SimplePalette.pill, in: Capsule())
                }
                .buttonStyle(.pressable)
                .padding(.horizontal, SimpleMetrics.margin)
                .padding(.top, 23)
                .padding(.bottom, 8)
                .accessibilityHint("Clear filter")
            }
            if shown.isEmpty { SimpleEmpty(title: "No results").padding(.top, -20) }
            ForEach(shown) { s in
                Button {
                    Haptics.selection()
                    nav.path = [s.route]
                } label: { SimpleSessionRow(session: s) }
                    .buttonStyle(.pressableRow)
                    .accessibilityIdentifier("simpleTask.\(s.id)")
                    .contextMenu {
                        if s.hasSiblings {
                            Button { nav.path = [AgentRoute.tab(s.id)] } label: { SimpleBarLabel("查看所有窗格", .layers) }
                        }
                    }
            }
        } else if fleet?.connected == true {
            SimpleEmpty(title: "No tasks yet", detail: "Say what to build or fix below. An agent works on it on your computer.")
        } else {
            AgentsConnectingOverlay { fleet?.kick() }
                .frame(maxWidth: .infinity)
                .padding(.top, 60)
        }
    }

    // MARK: A new one

    private func ready(_ fleet: AgentFleet?) -> Bool {
        fleet?.connected == true && fleet?.herdrOnline == true && !(fleet?.snapshot.workspaces.isEmpty ?? true)
    }

    /// The folders its workspaces are in, to start another in one of them.
    private static func folders(_ snapshot: HerdrSnapshot) -> [String] {
        var seen = Set<String>()
        return snapshot.workspaces.compactMap { snapshot.workspaceFolder(for: $0) }.filter { seen.insert($0).inserted }
    }

    /// Where the last task ran, with the agent it was given to.
    private func start(_ fleet: AgentFleet?, _ sessions: [SimpleSession], voice: WorktreeCreation.Voice? = nil) {
        guard let fleet, let ws = sessions.lazy.compactMap({ fleet.snapshot.workspace($0.workspaceID) }).first ?? fleet.snapshot.workspaces.first else { return }
        let can = fleet.startable(in: ws.id).filter(\.hasChat)
        guard let agent = AgentKind(rawValue: lastAgent).flatMap({ can.contains($0) ? $0 : nil }) ?? can.first else {
            nav.path = [AgentRoute.workspace(ws.id)]
            return
        }
        start(agent, in: ws, fleet, voice: voice)
    }

    private func start(_ agent: AgentKind, in ws: HerdrWorkspace, _ fleet: AgentFleet, voice: WorktreeCreation.Voice? = nil) {
        Haptics.impact(.light)
        lastAgent = agent.rawValue
        AgentsHomeView.openCreating(agent, in: ws, cwd: fleet.snapshot.workspaceFolder(for: ws), agents: fleet, app: app, voice: voice) { startError = $0 }
    }

    /// Which agent, and where: the choices + holds.
    @ViewBuilder
    private func starters(_ fleet: AgentFleet?) -> some View {
        if let fleet {
            ForEach(fleet.snapshot.workspaces) { ws in
                Menu {
                    ForEach(fleet.startable(in: ws.id)) { agent in
                        Button { start(agent, in: ws, fleet) } label: {
                            if let icon = agent.menuUIImage { Label { Text(verbatim: agent.title) } icon: { Image(uiImage: icon) } } else { Text(verbatim: agent.title) }
                        }
                    }
                } label: { Label { Text(verbatim: ws.label) } icon: { AstraIcon.folder.image } }
            }
        }
    }
}

/// A chat with an agent: its name, how it stands under it, and at the end a
/// mark while it waits on the reader, works, or has been merged.
struct SimpleSessionRow: View {
    let session: SimpleSession

    var body: some View {
        HStack(spacing: 12) {
            VStack(alignment: .leading, spacing: 5) {
                Text(verbatim: session.title).modifier(MessageTypeface()).foregroundStyle(SimplePalette.ink)
                    .lineLimit(2).multilineTextAlignment(.leading)
                if !session.detail.isEmpty {
                    Text(verbatim: session.detail).font(.allo(.subheadline)).foregroundStyle(SimplePalette.secondary)
                }
            }
            .lineLimit(1)
            .frame(maxWidth: .infinity, alignment: .leading)
            mark.frame(width: 24, height: 24)
        }
        .padding(.horizontal, SimpleMetrics.margin)
        .padding(.vertical, 13.4)
        .contentShape(Rectangle())
        .accessibilityElement(children: .combine)
    }

    @ViewBuilder private var mark: some View {
        switch session.mark {
        case .none: Circle().strokeBorder(SimplePalette.faint, lineWidth: 1.5).frame(width: 9, height: 9)
        case .waiting: Circle().fill(SimplePalette.dot).frame(width: 8, height: 8)
        case .working: ProgressView().controlSize(.small)
        case .merged: AstraGlyph(.gitBranch, size: 21).foregroundStyle(SimplePalette.merged)
        }
    }
}
