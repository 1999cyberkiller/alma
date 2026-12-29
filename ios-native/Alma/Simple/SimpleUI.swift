// The simple interface: a phone's own choice (Settings → Simple interface,
// on by default). Four pages with a bar of four icons under them: a chat,
// the projects, the agents' coding tasks and what was made. The list of
// chats is a drawer under the page. Everything else the phone can do (bots,
// layouts, routines, the computer's screen) stays built but out of sight.
// Off, the phone is ThreadsView, as before.
//
// Everything of it is in this folder. The pages it shares with the full
// interface (ChatView, ComposerView) ask one thing, `\.simpleChat`: set, they
// leave their extra controls out.

import SwiftUI
import UIKit

enum SimpleUI {
    static let key = "ui.simple"
    static let defaultOn = true
    /// Where the words typed into a new chat wait until they are sent: its
    /// row on the computer is only made then, so it has no id of its own.
    static let newChatDraft = "simple-new"

    /// A new project's first message must never include the unsent words
    /// or attachments of a different project.
    static func draftKey(in project: String?) -> String {
        guard let project else { return newChatDraft }
        return newChatDraft + ":" + project
    }

    /// Preserve the locally saved display name when changing interfaces.
    static let nameKey = "ui.simple.name"
}

/// The switch, read from UserDefaults once and then kept in memory, as
/// `EffectsPrefs` keeps its two: chat pages ask it in their bodies (PM-390).
@MainActor @Observable
final class SimplePrefs {
    static let shared = SimplePrefs()

    var on: Bool {
        didSet { if on != oldValue { defaults.set(on, forKey: SimpleUI.key) } }
    }

    @ObservationIgnored private let defaults: UserDefaults

    init(defaults: UserDefaults = .standard, environment: [String: String] = ProcessInfo.processInfo.environment) {
        self.defaults = defaults
        #if DEBUG
        // Test and screenshot runs were written for the full interface: they
        // get it unless they ask for this one (ALMA_DEV_SIMPLE=1).
        if environment["XCTestConfigurationFilePath"] != nil || environment.keys.contains(where: { $0.hasPrefix("ALMA_DEV_") }) {
            on = environment["ALMA_DEV_SIMPLE"] == "1"
            return
        }
        #endif
        on = defaults.object(forKey: SimpleUI.key) == nil ? SimpleUI.defaultOn : defaults.bool(forKey: SimpleUI.key)
    }

    /// A phone only: an iPad and a Duo have room for the list beside the
    /// page, and keep the full interface.
    static let offered = UIDevice.current.userInterfaceIdiom == .phone && !OrientationLock.isDuo

    /// The simple interface is what this device shows.
    var shown: Bool { Self.offered && on }
}

/// The four pages along the foot.
enum SimpleTab: String, CaseIterable, Identifiable {
    case chat, projects, code, artifacts

    var id: String { rawValue }
    var index: Int { Self.allCases.firstIndex(of: self)! }

    var icon: AstraIcon {
        switch self {
        case .chat: .message
        case .projects: .archive
        case .code: .squareTerminal
        case .artifacts: .copy
        }
    }

    var title: LocalizedStringKey {
        switch self {
        case .chat: "Chat"
        case .projects: "Projects"
        case .code: "Code"
        case .artifacts: "Creations"
        }
    }
}

/// Pages of the simple interface's own, as the ids a stack holds.
enum SimpleRoute {
    static let pictures = "simple-pictures"
    static let projectPrefix = "simple-project:"

    static func project(_ id: String) -> String { projectPrefix + id }
}

/// What the home composer is asked to do as it comes on screen: a button on
/// another page that stands for one of its own.
enum ComposerAsk: Equatable {
    case write, dictate, speak, camera, photos, files, skills, more
}

enum SimpleStart { case project, task }

/// Where the simple interface is: the tab, the chat that is home, the pages
/// over each tab, and whether the drawer is open. An object, so that picking
/// a chat runs the home page and not the drawer it was picked in.
@MainActor @Observable
final class SimpleNav {
    var tab: SimpleTab = .chat
    /// The chat on the home page: a new one until another is picked.
    private(set) var home: String
    /// The drawer with the list of chats, under the page.
    private(set) var drawer = false {
        didSet { slide?(drawer, false) }
    }
    /// Moves the page for it: SimpleShell's. `fresh`: it comes back with
    /// something else on it.
    @ObservationIgnored var slide: ((_ open: Bool, _ fresh: Bool) -> Void)?
    /// Taken by the home composer, which clears it.
    var ask: ComposerAsk?
    /// Whether the conversation is presenting its model picker.
    var showingModels = false
    /// The + menu, or a held tab's, while it is open.
    var plus: SimplePlusMenu? {
        didSet { if plus == nil { pointed = nil } }
    }
    /// The row of it under a finger that has not lifted since it opened.
    private(set) var pointed: UUID?
    /// Asked for from another tab, taken by the page it is on.
    var start: SimpleStart?
    #if DEBUG
    /// Forces a scrub preview state for automated screenshot comparison.
    var devScrub: SimpleTab? = nil
    #endif
    @ObservationIgnored let gallery = SimpleGallery()
    @ObservationIgnored let creations = SimpleCreations()
    private var paths: [SimpleTab: [String]] = [:]
    /// The real id of a new chat, once its row is on the computer.
    private var made: [String: String] = [:]
    /// The project a new chat was asked for in, till it has a model to hold it.
    @ObservationIgnored private var projects: [String: String] = [:]

    init() { home = Self.fresh() }

    private static func fresh() -> String { "draft-\(UUID().uuidString)" }

    func path(of tab: SimpleTab) -> [String] { paths[tab] ?? [] }

    func setPath(_ path: [String], of tab: SimpleTab) {
        if self.path(of: tab) != path { paths[tab] = path }
    }

    /// The pages over the tab on screen.
    var path: [String] {
        get { path(of: tab) }
        set { setPath(newValue, of: tab) }
    }

    /// The list belongs to a tab's own page: one over it goes first.
    /// A route such as an agent session is popped when its drawer opens.
    /// Keep its identity for the row highlight until the next opening.
    private(set) var drawerPage: String?

    func isCurrentChat(_ id: String) -> Bool {
        tab == .chat && (drawer ? drawerPage == nil : path.isEmpty) && holds(id)
    }

    func openList() {
        if !drawer { drawerPage = path.last }
        path = []
        drawer = true
    }

    func closeList() {
        if drawer { drawer = false }
    }

    /// The tab's own page, with nothing over it.
    func goHome() {
        plus = nil
        path = []
        closeList()
    }

    /// A tap on the bar: another tab as it was left, or this one's own page.
    func pick(_ tab: SimpleTab) {
        if tab == self.tab { goHome() } else { self.tab = tab }
    }

    /// Changes what the page shows. Picked in the drawer, it is put up as it
    /// is, on the page that is already on its way back.
    private func place(_ change: () -> Void) {
        plus = nil
        var t = Transaction()
        t.disablesAnimations = drawer
        slide?(false, true)
        closeList()
        withTransaction(t, change)
    }

    func openChat(_ id: String, _ app: AppModel) {
        if app.isPersonalDestination(id) { show(PersonalRoute.home, in: .chat) }
        else { open(id) }
    }

    /// Makes `id` home and shows it.
    func open(_ id: String) {
        place {
            if !holds(id) { home = id }
            tab = .chat
            path = []
        }
    }

    /// One page over a tab's own.
    func show(_ page: String, in tab: SimpleTab) {
        place {
            self.tab = tab
            path = [page]
        }
    }

    /// Continue the latest ordinary discussion. Never reveal a private
    /// conversation just because its project was tapped.
    func openProject(_ id: String, _ app: AppModel) {
        let chat = SimpleProjectPage.chats(app, in: id).first {
            !$0.isBackgroundRun && !$0.isHidden && $0.raw["isIncognito"]?.bool != true
        }
        show(chat?.id ?? SimpleRoute.project(id), in: .projects)
    }

    /// A new chat. One nothing was sent in yet is still new.
    func newChat(_ app: AppModel, in project: String? = nil, ask: ComposerAsk? = nil) {
        let model = app.openThreadModel(home)
        var blank = home.hasPrefix("draft-") && made[home] == nil && (model?.tail.count ?? 0) == 0
        if blank, let model, model.workspaceId != project {
            // A mounted composer already holds the previous draft. A fresh
            // model restores the destination's own draft on appearance.
            let old = SimpleUI.draftKey(in: model.workspaceId)
            let next = SimpleUI.draftKey(in: project)
            if ComposerView.hasDraft(old, mac: model.mac) || ComposerView.hasDraft(next, mac: model.mac) {
                blank = false
            } else {
                model.applyProject(project)
            }
        }
        place {
            if !blank { home = Self.fresh() }
            projects[home] = project
            self.ask = ask
            tab = .chat
            path = []
        }
    }

    // MARK: A held tab's menu

    /// What was last open in `tab`, and a new one.
    func recents(_ tab: SimpleTab, _ app: AppModel) -> [SimplePlusRow] {
        var rows: [SimplePlusRow]
        let last: SimplePlusRow
        switch tab {
        case .chat:
            rows = app.recentChats.prefix(4).map { t in SimplePlusRow(title: "\(t.displayTitle)", icon: .message) { self.open(t.id) } }
            last = SimplePlusRow(title: "New Chat", icon: .plus) { self.newChat(app) }
        case .projects:
            rows = SimpleProjectsView.rows(app, pins: [], sort: .recent, search: "").rest.prefix(4).map { r in
                SimplePlusRow(title: "\(r.project.displayName)", icon: SimpleProjectMark.icon(r.id)) { self.openProject(r.id, app) }
            }
            last = SimplePlusRow(title: "New Project", icon: .plus, disabled: !app.status.isOnline) { self.begin(.project, in: .projects) }
        case .code:
            rows = (app.agentFleet(only: app.pairing?.id ?? "").map { SimpleSession.all($0) } ?? []).prefix(4).map { s in
                SimplePlusRow(title: "\(s.title)", icon: .codeXml) { self.show(s.route, in: .code) }
            }
            last = SimplePlusRow(title: "Start a coding task", icon: .plus, disabled: !app.status.isOnline) { self.begin(.task, in: .code) }
        case .artifacts:
            rows = creations.items.prefix(4).map { item in
                SimplePlusRow(title: "\(item.title)", icon: .file) { self.openChat(item.id, app) }
            }
            var sources = Set(creations.items.prefix(4).map(\.id))
            for image in gallery.images where rows.count < 4 && !image.threadId.isEmpty && sources.insert(image.threadId).inserted {
                rows.append(SimplePlusRow(title: "\(ChatThread.displayTitle(image.threadTitle))", icon: .image) {
                    self.openChat(image.threadId, app)
                })
            }
            last = SimplePlusRow(title: "All pictures", icon: .layoutGrid) { self.show(SimpleRoute.pictures, in: .artifacts) }
        }
        rows.append(last)
        return rows
    }

    private func begin(_ what: SimpleStart, in tab: SimpleTab) {
        self.tab = tab
        path = []
        start = what
    }

    /// The finger that opened the menu is `up` points above the tabs.
    func point(at up: CGFloat, x: CGFloat = 0) {
        let row = plus?.row(at: up, x: x)?.id
        guard row != pointed else { return }
        pointed = row
        if row != nil { Haptics.selection() }
    }

    /// It lifts: on a row, that one; else the menu stays, for a tap.
    func pickPointed() {
        guard let row = plus?.rows.first(where: { $0.id == pointed }) else { return }
        plus = nil
        row.action()
    }

    /// The chat `id` was deleted: home, if it was there, is a new one.
    func left(_ id: String) {
        if holds(id) { home = Self.fresh() }
    }

    /// Whether home is the chat `id`, a new chat since given that id included.
    func holds(_ id: String) -> Bool { home == id || made[home] == id }

    /// `id`'s model. A new chat's row waits for its first message, so that
    /// opening the app leaves no empty chat on the computer.
    func model(_ id: String, _ app: AppModel) -> ThreadModel {
        guard id.hasPrefix("draft-") else { return app.threadModel(for: id) }
        if let real = made[id] { return app.openThreadModel(id) ?? app.threadModel(for: real) }
        return app.lazyDraftModel(id, title: ChatThread.untitled) { m in
            if let project = projects[id] { m.applyProject(project) }
            m.onCreated = { [weak self] t in self?.made[id] = t.id }
        }
    }
}

/// Set on a chat page in the simple interface.
struct SimpleChat: Equatable {
    /// The page is home: its corner opens the drawer. Over another page it
    /// has the system's Back there.
    let isHome: Bool
    let nav: SimpleNav

    /// The same conversation may also be opened from the general chat list.
    var inProject = false

    static func == (a: SimpleChat, b: SimpleChat) -> Bool {
        a.isHome == b.isHome && a.inProject == b.inProject && a.nav === b.nav
    }
}

extension EnvironmentValues {
    /// Also passed into the independent hosting configurations of both lists.
    @Entry var simpleTranscript = false
    @Entry var simpleChat: SimpleChat? = nil
}

extension AppModel {
    var personalChatID: String? { PersonalThread.stored(for: pairing?.id) }

    func isPersonalDestination(_ id: String) -> Bool {
        id == PersonalRoute.home || id == personalChatID ||
            (id.hasPrefix("draft-") && id == PersonalThread.draftId(for: pairing?.id))
    }
}
