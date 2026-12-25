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
    /// What the greeting calls the reader (Settings); empty: nothing.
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

/// Where the simple interface is: the tab, the chat that is home, the pages
/// over each tab, and whether the drawer is open. An object, so that picking
/// a chat runs the home page and not the drawer it was picked in.
@MainActor @Observable
final class SimpleNav {
    var tab: SimpleTab = .chat
    /// The chat on the home page: a new one until another is picked.
    private(set) var home: String
    /// The drawer with the list of chats, under the page.
    private(set) var drawer = false
    /// Taken by the home composer, which clears it.
    var ask: ComposerAsk?
    /// The + menu, while it is open.
    var plus: SimplePlusMenu?
    @ObservationIgnored let gallery = SimpleGallery()
    private var paths: [SimpleTab: [String]] = [:]
    /// The real id of a new chat, once its row is on the computer.
    @ObservationIgnored private var made: [String: String] = [:]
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
    func openList() {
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

    /// Changes what the page shows. Picked in the drawer, it is put up first
    /// and the page then slides back over with it: a chat's first layout
    /// holds up the main thread, and would eat the start of the slide.
    private func place(_ change: () -> Void) {
        plus = nil
        guard drawer else { return change() }
        let was = (home, tab, path)
        var still = Transaction()
        still.disablesAnimations = true
        withTransaction(still, change)
        guard was != (home, tab, path) else { return closeList() }
        Task {
            try? await Task.sleep(for: .milliseconds(60))
            closeList()
        }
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

    /// A new chat. One nothing was sent in yet is still new.
    func newChat(_ app: AppModel, in project: String? = nil, ask: ComposerAsk? = nil) {
        let model = app.openThreadModel(home)
        let blank = home.hasPrefix("draft-") && made[home] == nil && (model?.tail.count ?? 0) == 0
        if blank, let model, model.workspaceId != project { model.applyProject(project) }
        place {
            if !blank { home = Self.fresh() }
            projects[home] = project
            self.ask = ask
            tab = .chat
            path = []
        }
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
    /// The page is home: its corner opens the drawer, and a new chat has the
    /// tabs under it. Over another page it has the system's Back there.
    let isHome: Bool
    let nav: SimpleNav

    static func == (a: SimpleChat, b: SimpleChat) -> Bool { a.isHome == b.isHome && a.nav === b.nav }
}

extension EnvironmentValues {
    @Entry var simpleChat: SimpleChat? = nil
}
