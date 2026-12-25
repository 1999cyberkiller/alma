// The links that open this app: `astra-app://…`. Compiled into the app, its
// widgets and its share sheet.
//
// `alma://` stays what the computer writes: the pairing code it shows, and
// the references to chats inside messages. The app reads those too, but does
// not claim the scheme, so an Alma installed on the same phone keeps it.

import Foundation

enum AppLink {
    static let scheme = "astra-app"

    /// One of this app's links, or one the computer wrote.
    static func reads(_ scheme: String?) -> Bool {
        guard let scheme = scheme?.lowercased() else { return false }
        return scheme == Self.scheme || scheme == "alma"
    }
}
