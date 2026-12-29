import SwiftUI

/// The simple interface's colours and measures. White page, near-black ink,
/// grey for what is second, and colour only where it says something. The dark
/// ones are the same steps on a page of #191919.
enum SimplePalette {
    /// The chat's own, so nothing shifts from one tab to the next. The drawer
    /// has it too: the page's edge tells them apart.
    static let page = Theme.Personal.page
    static let drawer = page
    static let edge = Theme.dyn(0xcbcbcb, 0x414141)
    static let ink = Theme.dyn(0x121212, 0xf5f5f5)
    static let title = Theme.dyn(0x000000, 0xffffff)
    /// A section's name, a time, a row's second line.
    static let secondary = Theme.dyn(0x5e5e5e, 0xa5a5a5)
    /// A placeholder.
    static let faint = Theme.dyn(0x6f6f6f, 0x9f9f9f)
    /// A tab not selected.
    static let tab = Theme.dyn(0x6f6f6f, 0x888888)
    /// The selected tab's pill, the ground behind a picture.
    static let pill = Theme.dyn(0xf2f2f2, 0x292929)
    /// The round buttons inside the composer.
    static let round = Theme.dyn(0xf6f6f6, 0x2d2d2d)
    static let line = Theme.dyn(0xe5e5e5, 0x343434)
    static let card = Theme.dyn(0xffffff, 0x222222)
    /// A card with no edge.
    static let ground = Theme.dyn(0xf2f2f2, 0x222222)
    static let attachment = Theme.dyn(0xf6f6f6, 0x262626)
    /// What an icon stands on, on that ground.
    static let tile = Theme.dyn(0xe5e5e5, 0x343434)
    /// A page seen from above, before what is on it has come.
    static let sheetOfPaper = Theme.dyn(0xffffff, 0x2d2d2d)
    static let cardEdge = Theme.dyn(0xd2d2d2, 0x343434)
    static let question = Theme.dyn(0xe5effb, 0x1d2530)
    static let projectQuestion = Theme.dyn(0xfcebec, 0x40282b)
    static let projectReply = Theme.dyn(0xf6f6f6, 0x262626)
    static let sheet = Theme.dyn(0xf5f5f5, 0x191919)
    static let destructive = Theme.dyn(0xc9423a, 0xeb6e65)
    /// The composer's glass. On the dark page plain glass comes out as light
    /// as a menu's; this tint takes it down to the page.
    static let bar = Theme.dynA(0xffffff, 0, 0x343434, 0.7)
    /// A menu: glass, but enough of a card, by the ground under it, to cover
    /// what it lies on.
    static let menu = Theme.dynA(0xffffff, 0.13, 0x000000, 0)
    static let menuGround = card.opacity(0.86)
    static let menuLine = line
    /// The one filled button on a page.
    static let button = Theme.dyn(0x191919, 0xefefef)
    static let onButton = Theme.dyn(0xffffff, 0x191919)
    static let toggle = Theme.dyn(0x257de0, 0x3a8dea)
    /// Not read yet, or waiting on the reader.
    static let dot = Theme.dyn(0x2b7be5, 0x4a93f0)
    static let online = Theme.dyn(0x1a9f27, 0x35b843)
    static let merged = Theme.dyn(0x6b3fc4, 0x9a78e0)

    /// What a project may be coloured, by its id.
    static let project: [Color] = [
        Theme.dyn(0x4e9a8c, 0x5fae9f), Theme.dyn(0x2b7be5, 0x4a93f0), Theme.dyn(0xc8663f, 0xd9805c), Theme.dyn(0x7a5cc4, 0x9a80da),
        Theme.dyn(0xc9574f, 0xdb746d), Theme.dyn(0xb07f24, 0xcb9d48), Theme.dyn(0xb9577f, 0xd0769a), Theme.dyn(0x5a8a3c, 0x79a85c),
    ]
}

enum SimpleMetrics {
    /// The page's margin for rows, and a step less for cards and the composer.
    static let margin: CGFloat = 28
    static let gutter: CGFloat = 16
    static let editingGutter: CGFloat = 8
    static let row: CGFloat = 48
    static let card: CGFloat = 28
    static let barHeight: CGFloat = 56.5
    static let round: CGFloat = 36
    static let tabHeight: CGFloat = 37
    /// A reply already ends in a row of tall buttons. A question keeps
    /// the full message gap below its last bubble.
    static let turnGap: CGFloat = 9
    static let replyGap: CGFloat = 19
    /// Between the composer, or a page's button, and the tabs under it.
    static let tabGap: CGFloat = 13.5
    /// How much of the page stays in view beside the open drawer.
    static let drawerPeek = DrawerReveal.peek
    static let pageCorner = DrawerReveal.corner
}

/// How long ago, as briefly as a row has room for: minutes, hours, yesterday,
/// the day of the week, then the date.
enum SimpleTime {
    static func words(_ date: Date, now: Date = .now, calendar: Calendar = .current) -> String {
        let locale = AstraLanguage.locale
        let past = now.timeIntervalSince(date)
        if past < 60 { return String(localized: "Just now") }
        if calendar.isDate(date, inSameDayAs: now) {
            return date.formatted(.relative(presentation: .numeric, unitsStyle: .wide).locale(locale))
        }
        let days = calendar.dateComponents([.day], from: calendar.startOfDay(for: date), to: calendar.startOfDay(for: now)).day ?? 0
        if days == 1 { return String(localized: "Yesterday") }
        if days < 7 { return date.formatted(.dateTime.weekday(.abbreviated).locale(locale)) }
        if calendar.isDate(date, equalTo: now, toGranularity: .year) { return date.formatted(.dateTime.month().day().locale(locale)) }
        return date.formatted(.dateTime.year().month().day().locale(locale))
    }
}
