import Foundation

/// Positions are measured in points for the drawer and tab widths for the bar.
enum SimpleMotion {
    /// Cross the middle by a few points before giving a second haptic.
    static func drawerFeedback(_ fraction: CGFloat, wasOpen: Bool) -> Bool {
        wasOpen ? fraction >= 0.45 : fraction > 0.55
    }

    /// A short flick carries the page, a cancelled gesture returns to its origin.
    static func drawerOpens(shift: CGFloat, reach: CGFloat, speed: CGFloat, cancelled: Bool, wasOpen: Bool) -> Bool {
        if cancelled { return wasOpen }
        let travel = min(reach * 0.6, max(-reach * 0.6, speed * 0.18))
        return shift + travel > reach * 0.5
    }

    static func tab(at position: CGFloat, current: Int, count: Int) -> Int {
        guard abs(position - CGFloat(current)) > 0.55 else { return current }
        return min(count - 1, max(0, Int(position.rounded())))
    }
}
