import UIKit
import XCTest

/// Recents, Projects and GTD keep one column: Alma's card,
/// the Bots card, the layout switch and the search field have the same
/// left and right edges on all three, so switching the layout moves
/// nothing sideways (Discord: yetone, "太可怕了").
final class SidebarInsetsUITests: XCTestCase {
    override func setUp() { continueAfterFailure = false }

    private struct Edges: CustomStringConvertible {
        var x: [String: (CGFloat, CGFloat)] = [:]
        var description: String { x.keys.sorted().map { "\($0)=\(x[$0]!.0)…\($0 == "" ? 0 : x[$0]!.1)" }.joined(separator: " ") }
    }

    /// The left and right edges of what tops the list: the Bots card
    /// always, and where the layout has them Alma's card (beside a page),
    /// the layout switch and the search field.
    private func edges(_ app: XCUIApplication) -> Edges {
        var e = Edges()
        let bots = app.buttons["Bots"].firstMatch
        XCTAssertTrue(bots.waitForExistence(timeout: 30), "the Bots card is on the list")
        sleep(2)
        // The card's edges, read off what sits a fixed way inside them:
        // its title on the left, Manage on the right (+ comes and goes).
        let manage = app.buttons["Manage"].firstMatch
        XCTAssertTrue(manage.exists, "Manage is on the Bots card")
        e.x["bots"] = (bots.frame.minX, manage.frame.maxX)
        let optional: [(String, XCUIElement)] = [
            ("alma", app.buttons["Astra, your conversation"].firstMatch),
            ("switch", app.buttons["Recents"].firstMatch),
            ("search", app.descendants(matching: .any)["threadsSearch"].firstMatch),
        ]
        for (name, el) in optional where el.exists && el.frame.width > 0 {
            e.x[name] = (el.frame.minX, el.frame.maxX)
        }
        return e
    }

    /// Each layout as it opens (ALMA_DEV_THREADS_LAYOUT): on a phone the
    /// layout is in the foot's menu, beside a page in the switch on top.
    func testLayoutsShareOneColumn() throws {
        XCUIDevice.shared.orientation = .portrait
        var seen: [(String, Edges)] = []
        for layout in ["recents", "projects", "gtd"] {
            let app = XCUIApplication()
            app.launchEnvironment = ["ALMA_DEV_SCREEN": "threads", "ALMA_DEV_NO_SAFE_MODE": "1", "ALMA_DEV_THREADS_BOTS": "1",
                                     "ALMA_DEV_THREADS_LAYOUT": layout,
                                     // Alma's card tops the list beside a page; a phone opens on her home instead.
                                     "ALMA_DEV_THREADS_PERSONAL": UIDevice.current.userInterfaceIdiom == .pad ? "1" : "0"]
            app.launchArguments = ["-AppleLanguages", "(en)", "-AppleLocale", "en_US"]
            app.launch()
            let e = edges(app)
            print("EDGES \(layout): \(e)")
            seen.append((layout, e))
            let shot = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
            shot.name = "ios-sidebar-insets-\(layout)"
            shot.lifetime = .keepAlways
            add(shot)
            app.terminate()
        }

        let first = seen[0].1
        for (layout, e) in seen.dropFirst() {
            for (name, x) in first.x {
                guard let y = e.x[name] else { continue }
                XCTAssertEqual(x.0, y.0, accuracy: 0.5, "\(name)'s left edge moved on \(layout): \(x.0) → \(y.0)")
                // On Projects the switch makes room for the projects menu
                // beside it: its right end gives way, by design.
                if name == "switch" && layout == "projects" { continue }
                XCTAssertEqual(x.1, y.1, accuracy: 0.5, "\(name)'s right edge moved on \(layout): \(x.1) → \(y.1)")
            }
        }
    }
}
