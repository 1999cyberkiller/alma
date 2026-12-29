import XCTest
@testable import Alma

final class SimpleMotionTests: XCTestCase {
    func testScrubDoesNotChatterAtTheBoundary() {
        let positions: [CGFloat] = [0.49, 0.52, 0.56, 0.51, 0.48, 0.44]
        var last = 0
        let visited = positions.map { point in
            last = SimpleMotion.tab(at: point, current: last, count: 4)
            return last
        }
        XCTAssertEqual(visited, [0, 0, 1, 1, 1, 0])
        XCTAssertEqual(SimpleMotion.tab(at: 4, current: 0, count: 4), 3)
        XCTAssertEqual(SimpleMotion.tab(at: -1, current: 3, count: 4), 0)
    }

    func testRevealFollowsThePageBothWays() {
        let height: CGFloat = 800
        func top(_ progress: CGFloat) -> CGFloat { DrawerReveal.offset(progress: progress, height: height) }
        XCTAssertEqual(top(-0.1) + height * DrawerReveal.feather, 0)
        XCTAssertEqual(top(1.1), height)
        XCTAssertEqual(top(0.5) + height * DrawerReveal.feather / 2, height / 2)
        // At half travel, the first 200 points are clear and the last
        // 200 are still covered. Reversing across the midpoint retraces it.
        let drag: [CGFloat] = [0.25, 0.5, 0.75, 0.5, 0.25]
        XCTAssertEqual(drag.map(top), [-100, 200, 500, 200, -100])
    }

    func testDrawerFeedbackCrossesTheMiddleOnlyOnce() {
        XCTAssertFalse(SimpleMotion.drawerFeedback(0.52, wasOpen: false))
        XCTAssertTrue(SimpleMotion.drawerFeedback(0.56, wasOpen: false))
        XCTAssertTrue(SimpleMotion.drawerFeedback(0.49, wasOpen: true))
        XCTAssertFalse(SimpleMotion.drawerFeedback(0.44, wasOpen: true))
    }

    func testDrawerFlickAndCancellation() {
        XCTAssertFalse(SimpleMotion.drawerOpens(shift: 60, reach: 360, speed: 0, cancelled: false, wasOpen: false))
        XCTAssertTrue(SimpleMotion.drawerOpens(shift: 60, reach: 360, speed: 900, cancelled: false, wasOpen: false))
        XCTAssertFalse(SimpleMotion.drawerOpens(shift: 300, reach: 360, speed: -900, cancelled: false, wasOpen: true))
        XCTAssertFalse(SimpleMotion.drawerOpens(shift: 300, reach: 360, speed: 900, cancelled: true, wasOpen: false))
        XCTAssertTrue(SimpleMotion.drawerOpens(shift: 60, reach: 360, speed: -900, cancelled: true, wasOpen: true))
    }
}
