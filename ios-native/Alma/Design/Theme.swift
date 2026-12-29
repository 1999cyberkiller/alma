// Design tokens for the pages the simple interface doesn't draw itself: its
// own greys (SimplePalette), which have no hue, hairlines in place of
// shadows, near-black for text and for the accent. Type and spacing stay
// system so Dynamic Type still applies.

import SwiftUI
import UIKit

enum Theme {
    /// Near-black, near-white in the dark.
    static let accent = Color("AccentColor")

    /// Raw tokens, named as Magpie's. Prefer the semantic groups below at call sites.
    enum Palette {
        static let background = Personal.page
        static let foreground = dyn(0x121212, 0xf5f5f5)
        static let foreground2 = dyn(0x3f3f3f, 0xcfcfcf)
        static let card = dyn(0xffffff, 0x222222)
        static let popover = dyn(0xffffff, 0x262626)
        static let primary = dyn(0x191919, 0xefefef)
        static let primaryForeground = dyn(0xffffff, 0x191919)
        static let secondary = dyn(0xf2f2f2, 0x292929)
        static let muted = dyn(0xf2f2f2, 0x292929)
        static let pillHover = dyn(0xe9e9e9, 0x343434)
        static let mutedForeground = dyn(0x6f6f6f, 0x9f9f9f)
        static let control = dyn(0x5e5e5e, 0xa5a5a5)
        static let border = dyn(0xe5e5e5, 0x343434)
        static let line2 = dyn(0xeeeeee, 0x2b2b2b)
        static let input = dyn(0xe5e5e5, 0x343434)
        static let selection = dyn(0xefefef, 0x2f2f2f)
        static let destructive = dyn(0xc9423a, 0xeb6e65)
        static let chatUser = dyn(0xf2f2f2, 0x292929)
        static let chatUserForeground = dyn(0x121212, 0xf5f5f5)
    }

    enum Bubble {
        static let user = SimplePalette.question
        static let userText = SimplePalette.ink
    }

    enum Text {
        static let primary = Palette.foreground
        static let secondary = Palette.mutedForeground
        static let tertiary = Palette.mutedForeground.opacity(0.7)
        /// A title that isn't the one picked (the chat list's layouts).
        static let unpicked = dyn(0xb4b4b4, 0x5f5f5f)
        static let destructive = Palette.destructive
    }

    enum Surface {
        static let background = Palette.background
        /// Grouped lists (settings, pickers): Magpie's window grey, white
        /// cells on it.
        static let grouped = SimplePalette.sheet
        static let cell = SimplePalette.card
        /// A card on the white page (the Projects list's groups): the
        /// window grey, a step back from the canvas.
        static let card = dyn(0xf6f6f6, 0x222222)
        static let composer = Palette.muted
        /// A quiet fill for chips, tool rows and placeholders: --pill.
        static let code = Palette.muted
        /// A code block: --card-2 inside a --line-2 hairline.
        static let codeBlock = dyn(0xf6f6f6, 0x222222)
        static let codeEdge = Palette.line2
        /// An inline `code` span: a wash of the text colour, so it shows on
        /// the white thread and on the grey personal page alike.
        static let inlineCode = dynA(0x161616, 0.075, 0xffffff, 0.115)
        static let separator = Palette.border
    }

    /// What a mark says about work: waiting on the reader, done, failed.
    /// The desktop's quiet tones (hdsOrange500, hdsEmerald500, hdsRed500),
    /// a step deeper in light so a small number still reads. Never the
    /// system's orange, green and red: side by side in a list they shout.
    enum Status {
        static let waiting = dyn(0xae7d53, 0xcba887)
        static let done = dyn(0x5b8a74, 0x7ba791)
        static let failed = dyn(0xa9605a, 0xc98a84)
        /// A merged pull request: done with, a lavender that steps back.
        static let merged = dyn(0x786ba3, 0x9e94c2)
    }

    /// Swipe actions: Magpie has no rainbow, so what isn't a warning is
    /// graphite. Each is dark enough for the action's white label.
    enum Swipe {
        static let neutral = dyn(0x5e5e5e, 0x4a4a4a) // later, move, read, restore
        static let quiet = dyn(0x858585, 0x3f3f3f) // archive
        static let pin = dyn(0xc9923a, 0x9c7535) // pin, favorite
        static let done = dyn(0x4f9a6b, 0x3f7d57) // handled, accept
        static let destructive = dyn(0xc9423a, 0xb44a45)
    }

    /// No shadow in the light look: a hairline sets an edge. Dark keeps a
    /// shadow where a floating thing needs lifting off what's under it.
    static func shade(_ darkAlpha: Double) -> Color {
        dynA(0x000000, 0, 0x000000, darkAlpha)
    }

    /// The personal-agent look (home, chat, routines, memory): the white
    /// canvas, solid cards on it with a hairline edge, the reader's turn in
    /// the pill grey, ink as the only accent. No glass, no shadow.
    enum Personal {
        static let page = dyn(0xffffff, 0x191919)
        static let ink = dyn(0x1d1d1d, 0xededed)
        /// Secondary text on a card.
        static let muted = dyn(0x4c4c4c, 0xbababa)
        /// Secondary text straight on the page.
        static let mutedOnPage = dyn(0x4c4c4c, 0xbababa)
        /// The flat disc the mascot sits in.
        static let mascotDisc = dyn(0xeaeaea, 0x2e2e2e)
        /// The same on the iPad's grey sidebar, where that one is the page.
        static let sidebarDisc = dyn(0xd9d9d9, 0x3e3e3e)
        static let sidebarRing = dyn(0xcecece, 0x4c4c4c)
        /// A card, and the reader's own bubble (a pill a step down).
        static let glass = dyn(0xffffff, 0x202020) // --card
        static let glassLight = dyn(0xf1f1f1, 0x292929)
        /// The reader's turn: a wash of blue.
        static let turn = dyn(0xe6eefa, 0x1d2530)
        static let glassEdge = dyn(0xe5e5e5, 0x343434)
        static let shadow = Color.clear
        static let shadowNear = Color.clear
        /// A well inside a card (numbers, short lists), and the raised chip
        /// / selected segment.
        static let well = dyn(0xf6f6f6, 0x1f1f1f)
        static let chip = dyn(0xffffff, 0x343434)
        static let chipEdge = dyn(0xe5e5e5, 0x3c3c3c)
        static let hairline = dyn(0xe5e5e5, 0x343434)
        /// Alma's card on top of the chat list: white, its hairline edge.
        static let entryCard = dyn(0xffffff, 0x222222)
        static let entryEdge = dyn(0xe5e5e5, 0x343434)
        static let entryShadowNear = Color.clear
        static let entryShadow = Color.clear
        /// The primary button: a graphite capsule (--accent).
        static let primary = dyn(0x191919, 0xefefef)
        static let onPrimary = dyn(0xffffff, 0x191919)

        /// What a tile is about: hues taken down a step, quiet beside the
        /// graphite.
        static let blue = dyn(0x5b7fbf, 0x6f8fcc)
        static let amber = dyn(0xc9923a, 0xc99a4c)
        static let violet = dyn(0x7e72c4, 0x8f84cf)
        static let graphite = dyn(0x474747, 0x5c5c5c)
        static let coral = dyn(0xc8705a, 0xcf7f6a)
        static let teal = dyn(0x4e9a8c, 0x5ea597)
        static let navy = dyn(0x3a4f80, 0x51679a)
        static let red = dyn(0xc9574f, 0xd9685f)
        /// Something went wrong, said quietly: not an alarm.
        static let rust = Status.failed
        /// Waiting on the user.
        static let ochre = Status.waiting
    }

    /// The laptop deck under a folded phone's picture: a pale grey base,
    /// white keys standing a hair off it; graphite keys on near-black in
    /// dark. The deck picks its own look (◐ on its strip), so these follow
    /// the deck's colour scheme, not the app's.
    enum Deck {
        static let base = dyn(0xe9e9e9, 0x161616)
        static let key = dyn(0xffffff, 0x2e2e2e)
        static let keyEdge = dyn(0xd0d0d0, 0x0b0b0b)
        static let keyDown = dyn(0xcacaca, 0x4b4b4b)
        static let legend = dyn(0x1d1d1d, 0xededed)
        static let onLocked = dyn(0xffffff, 0x181818)
        /// The strip's and the dock's round buttons, a step off the base.
        static let control = dyn(0xffffff, 0x272727)
        static let controlFg = dyn(0x474747, 0xc8c8c8)
        /// The trackpad standing in for the keys.
        static let pad = dyn(0xf4f4f4, 0x1f1f1f)
        static let padEdge = dyn(0xdadada, 0x2d2d2d)
        static let hint = dyn(0x868686, 0x8c8c8c)
        /// The mic, the one filled button: graphite, as Alma's primary.
        static let mic = dyn(0x474747, 0xc8c8c8)
        static let onMic = dyn(0xffffff, 0x181818)
    }

    enum Radius {
        static let bubble: CGFloat = 24
        static let composer: CGFloat = 22
        static let code: CGFloat = 20
    }

    enum Spacing {
        static let gutter: CGFloat = 16
        static let messageGap: CGFloat = 18
        /// The widest a conversation runs: on an iPad's full width a
        /// line of text would cross the whole screen.
        static let readable: CGFloat = 780
    }

    /// A colour that resolves per trait collection, like a CSS custom property
    /// that flips under `.dark`.
    static func dyn(_ light: UInt32, _ dark: UInt32) -> Color {
        Color(uiColor: UIColor { traits in
            UIColor(hex: traits.userInterfaceStyle == .dark ? dark : light)
        })
    }

    /// `dyn` with an alpha per appearance, for glass and hairlines.
    static func dynA(_ light: UInt32, _ lightAlpha: CGFloat, _ dark: UInt32, _ darkAlpha: CGFloat) -> Color {
        Color(uiColor: UIColor { traits in
            traits.userInterfaceStyle == .dark
                ? UIColor(hex: dark).withAlphaComponent(darkAlpha)
                : UIColor(hex: light).withAlphaComponent(lightAlpha)
        })
    }
}

extension UIColor {
    convenience init(hex: UInt32) {
        self.init(
            red: CGFloat((hex >> 16) & 0xff) / 255,
            green: CGFloat((hex >> 8) & 0xff) / 255,
            blue: CGFloat(hex & 0xff) / 255,
            alpha: 1
        )
    }
}

extension Font {
    static let code = Font.system(.subheadline, design: .monospaced)
}

extension UIFont.TextStyle {
    /// `Font.code`'s, for what measures it.
    static let code = subheadline
}

extension View {
    /// A reading column: at most `Theme.Spacing.readable` wide, centred.
    /// Narrower than that (every iPhone) it changes nothing.
    func readableColumn() -> some View {
        frame(maxWidth: Theme.Spacing.readable).frame(maxWidth: .infinity)
    }
}
