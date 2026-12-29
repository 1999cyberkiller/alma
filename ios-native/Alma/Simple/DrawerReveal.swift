import SwiftUI

/// Coordinates of the opaque sheet over the drawer. Its top fades from
/// clear to solid over half a screen. Translating that sheet with the page
/// reveals the rows in screen order, even after scrolling or folding pins.
enum DrawerReveal {
    static let feather: CGFloat = 0.5
    static let peek: CGFloat = 46
    static let corner: CGFloat = 55

    // The last rows should be readable before the spring finishes settling.
    // Extend the travel instead of clamping early: a drag and a CA animation
    // must give the same reveal at every point, including on interruption.
    static let clearance: CGFloat = 0.125

    static func offset(progress: CGFloat, height: CGFloat) -> CGFloat {
        let p = min(1, max(0, progress))
        return height * (p * (1 + feather + clearance) - feather)
    }
}
