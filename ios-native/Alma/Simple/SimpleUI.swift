// The simple interface: a phone's own choice (Settings → Simple interface,
// on by default) to show one conversation and little else. A chat is home,
// the list of chats comes in from the left, and everything the phone can
// also do (Alma's page, herdr, bots, layouts, the computer's screen) stays
// built but out of sight. Off, the phone is ThreadsView, as before.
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

/// Where the simple interface is: the chat that is home, and the pages over
/// it. An object, so that picking a chat runs the home page and not the list
/// it was picked in.
@MainActor @Observable
final class SimpleNav {
    /// The chat on the home page: a new one until another is picked.
    private(set) var home: String
    /// The pages over it. The list of chats, first, comes in from the left.
    var path: [String] = []
    /// The real id of a new chat, once its row is on the computer.
    @ObservationIgnored private var made: [String: String] = [:]

    init() { home = Self.fresh() }

    private static func fresh() -> String { "draft-\(UUID().uuidString)" }

    var listOpen: Bool { path.first == PersonalRoute.threads }

    func openList() {
        if path != [PersonalRoute.threads] { path = [PersonalRoute.threads] }
    }

    func goHome() {
        if !path.isEmpty { path = [] }
    }

    /// Makes `id` home and shows it. The list, if open, leaves the way it came.
    func open(_ id: String) {
        if !holds(id) { home = id }
        goHome()
    }

    /// A new chat. One nothing was sent in yet is still new.
    func newChat(_ app: AppModel) {
        let blank = home.hasPrefix("draft-") && made[home] == nil && (app.openThreadModel(home)?.tail.count ?? 0) == 0
        if !blank { home = Self.fresh() }
        goHome()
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
        return app.lazyDraftModel(id, title: ChatThread.untitled) { [weak self] m in
            m.onCreated = { t in self?.made[id] = t.id }
        }
    }
}

/// Set on a chat page in the simple interface.
struct SimpleChat: Equatable {
    /// The page is home: its corner opens the list. Over another page it
    /// has the system's Back there.
    let isHome: Bool
    let nav: SimpleNav

    static func == (a: SimpleChat, b: SimpleChat) -> Bool { a.isHome == b.isHome && a.nav === b.nav }
}

extension EnvironmentValues {
    @Entry var simpleChat: SimpleChat? = nil
}
