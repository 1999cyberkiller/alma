// Deep-link routes opened from Alma's Home Screen and Lock Screen widgets.
// Compiled into both the app and the widget extension via Shared/ so neither
// needs App Groups or Keychain sharing to launch straight into a chat.

import Foundation

/// What a tap on an Alma widget asks the app to open.
enum AlmaWidgetAction: String, CaseIterable, Sendable, Hashable {
    /// Start a new, empty conversation ready to type.
    case newChat = "new-chat"
    /// Open Alma's main personal conversation ready to type.
    case personalChat = "personal"
    /// Open Alma's main personal conversation already listening.
    case voiceChat = "voice"
    /// Open the Herdr / Agents list.
    case agents = "agents"

    static let scheme = AppLink.scheme
    static let host = "widget"

    var url: URL {
        URL(string: "\(Self.scheme)://\(Self.host)/\(rawValue)")!
    }

    static func parse(_ url: URL) -> AlmaWidgetAction? {
        guard url.scheme?.lowercased() == Self.scheme,
              url.host?.lowercased() == Self.host else { return nil }
        let parts = url.pathComponents.filter { $0 != "/" }
        guard parts.count == 1 else { return nil }
        return AlmaWidgetAction(rawValue: parts[0].lowercased())
    }
}
