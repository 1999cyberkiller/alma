import SwiftUI
import UIKit
import XCTest
@testable import Alma

/// The end of a reply: the page fell by the room the "Working" capsule had,
/// in one frame, and rose again as the last words came out (postmortem/514).
@MainActor
final class ReplyEndTests: XCTestCase {
    typealias VC = ChatCollectionViewController
    private static var apps: [AppModel] = []
    private var window: UIWindow?

    override func tearDown() {
        window?.isHidden = true
        window = nil
        super.tearDown()
    }

    // MARK: The rule

    func testWhatComesTakesTheRoom() {
        XCTAssertEqual(VC.roomLeft(44, rest: 1000, end: 956), 44, "nothing came yet")
        XCTAssertEqual(VC.roomLeft(44, rest: 1000, end: 976), 24, "a line came")
        XCTAssertEqual(VC.roomLeft(44, rest: 1000, end: 1010), 0, "more than the room")
    }

    func testAPageAwayFromItsEndNeedsNoRoom() {
        XCTAssertEqual(VC.roomLeft(44, rest: 400, end: 956), 0)
        XCTAssertEqual(VC.roomLeft(44, rest: -100, end: -100), 0, "all of it fits")
    }

    /// The room is never given twice: a page shorter than it was keeps
    /// what there is and no more.
    func testNoMoreThanThereIs() {
        XCTAssertEqual(VC.roomLeft(20, rest: 1000, end: 900), 20)
    }

    // MARK: The page

    /// Where the page was, and the words of the reply on the screen, a
    /// frame at a time. The place alone is not enough: an animation UIKit
    /// added to it moves the words in a page that says it has not moved.
    @MainActor private final class Track: NSObject {
        struct Shot { let y: CGFloat; let words: [ObjectIdentifier: CGFloat] }
        private(set) var shots: [Shot] = []
        var ys: [CGFloat] { shots.map(\.y) }
        private weak var cv: UICollectionView?
        private var link: CADisplayLink?
        init(_ cv: UICollectionView) {
            self.cv = cv
            super.init()
            let l = CADisplayLink(target: self, selector: #selector(tick))
            l.add(to: .main, forMode: .common)
            link = l
        }
        @objc private func tick() {
            guard let cv else { return }
            var words: [ObjectIdentifier: CGFloat] = [:]
            for cell in cv.visibleCells {
                for v in ReplyEndTests.words(in: cell) {
                    let l = v.layer.presentation() ?? v.layer
                    words[ObjectIdentifier(v)] = l.convert(CGPoint.zero, to: cv.window?.layer.presentation()).y
                }
            }
            shots.append(Shot(y: cv.contentOffset.y, words: words))
        }
        func stop() { link?.invalidate(); link = nil }
        /// How far the page ever went back down (towards the start).
        var fell: CGFloat { zip(ys, ys.dropFirst()).map { $0 - $1 }.max() ?? 0 }
        /// How far any words of the reply ever went down the screen in a frame.
        var sank: CGFloat {
            zip(shots, shots.dropFirst()).flatMap { a, b in b.words.compactMap { id, y in a.words[id].map { y - $0 } } }.max() ?? 0
        }
    }

    fileprivate static func words(in root: UIView) -> [ProseUIView] {
        if let v = root as? ProseUIView { return [v] }
        return root.subviews.flatMap(words(in:))
    }

    private func page(turns: Int = 6) async throws -> (ThreadModel, ChatListCollectionView) {
        let app = AppModel()
        Self.apps.append(app)
        let tid = "reply-end-\(UUID().uuidString.prefix(8))"
        let m = ThreadModel(threadId: tid, app: app)
        m.devSeed(thread: ChatThread(["id": .string(tid), "title": "End", "isGenerating": false])!,
                  messages: DevBenchScript.history.suffix(turns * 2).compactMap(ChatMessage.init), generating: false)
        let scene = try XCTUnwrap(UIApplication.shared.connectedScenes.first as? UIWindowScene)
        let w = UIWindow(windowScene: scene)
        w.rootViewController = UIHostingController(rootView: NavigationStack { ChatView(model: m) }.environment(app))
        w.makeKeyAndVisible()
        window = w
        try await Task.sleep(for: .seconds(2))
        return (m, try XCTUnwrap(Self.list(in: w)))
    }

    private static func list(in root: UIView) -> ChatListCollectionView? {
        if let cv = root as? ChatListCollectionView { return cv }
        for sub in root.subviews { if let found = list(in: sub) { return found } }
        return nil
    }

    private func end(_ cv: UIScrollView) -> CGFloat {
        max(-cv.adjustedContentInset.top, cv.contentSize.height + cv.adjustedContentInset.bottom - cv.bounds.height)
    }

    /// Streams `text`, and follows the page from just before the turn ends
    /// until it is still again.
    private func finish(_ text: String, _ m: ThreadModel, _ cv: UICollectionView) async throws -> Track {
        let turn = Task { @MainActor in await DevBenchScript.stream(text, burst: false, into: m) }
        while !m.isGenerating { try await Task.sleep(for: .milliseconds(5)) }
        try await Task.sleep(for: .milliseconds(400))
        XCTAssertEqual(cv.contentInset.bottom, 44, accuracy: 1, "room for the capsule while the turn runs")
        let track = Track(cv)
        await turn.value
        try await Task.sleep(for: .milliseconds(600))
        track.stop()
        return track
    }

    func testThePageNeverFallsAsAReplyEnds() async throws {
        let (m, cv) = try await page()
        let track = try await finish(DevBenchScript.short, m, cv)
        XCTAssertGreaterThan(track.ys.count, 60)
        XCTAssertLessThan(track.fell, 1, "the page fell \(track.fell) pt")
        XCTAssertEqual(cv.contentOffset.y, end(cv), accuracy: 1, "it rests at its end")
        XCTAssertLessThan(track.sank, 1, "its words went down \(track.sank) pt")
        XCTAssertLessThan(cv.contentInset.bottom, 44, "what came took none of the room")
    }

    func testNorAsALongOneEnds() async throws {
        let (m, cv) = try await page()
        let track = try await finish(DevBenchScript.prose, m, cv)
        XCTAssertLessThan(track.fell, 1, "the page fell \(track.fell) pt")
        XCTAssertLessThan(track.sank, 1, "its words went down \(track.sank) pt")
        XCTAssertEqual(cv.contentOffset.y, end(cv), accuracy: 1, "it rests at its end")
    }

    /// Scrolled off the end, the page lets go of what was left of it.
    func testScrollingAwayLetsGoOfTheRest() async throws {
        let (m, cv) = try await page()
        _ = try await finish(DevBenchScript.short, m, cv)
        cv.delegate?.scrollViewWillBeginDragging?(cv)
        cv.contentOffset.y -= 200
        cv.delegate?.scrollViewDidEndDragging?(cv, willDecelerate: false)
        XCTAssertEqual(cv.contentInset.bottom, 0, accuracy: 0.6)
    }

    /// A reader further up stays there, and no room is kept for them.
    func testAReaderFurtherUpStays() async throws {
        let (m, cv) = try await page()
        let turn = Task { @MainActor in await DevBenchScript.stream(DevBenchScript.short, burst: false, into: m) }
        while !m.isGenerating { try await Task.sleep(for: .milliseconds(5)) }
        try await Task.sleep(for: .milliseconds(300))
        cv.delegate?.scrollViewWillBeginDragging?(cv)
        cv.contentOffset.y -= 400
        cv.delegate?.scrollViewDidEndDragging?(cv, willDecelerate: false)
        try await Task.sleep(for: .milliseconds(100))
        let y = cv.contentOffset.y
        await turn.value
        XCTAssertEqual(cv.contentOffset.y, y, accuracy: 1)
        XCTAssertEqual(cv.contentInset.bottom, 0, accuracy: 0.6)
    }

    /// The next turn has the whole room again.
    func testTheNextTurnHasTheRoom() async throws {
        let (m, cv) = try await page()
        _ = try await finish(DevBenchScript.short, m, cv)
        m.handle(.local("thread_generating", ["isGenerating": true]))
        try await Task.sleep(for: .milliseconds(400))
        XCTAssertEqual(cv.contentInset.bottom, 44, accuracy: 1)
    }

    /// After a send the exchange is held at the top; a reply too long for
    /// that ends as any other.
    func testALongReplyToASendEndsStill() async throws {
        let (m, cv) = try await page()
        m.devTurn = true
        m.devReply = DevBenchScript.prose
        await m.send(text: "这一步为什么要这样做？", files: [])
        while m.messages.last?.role != .assistant { try await Task.sleep(for: .milliseconds(20)) }
        try await Task.sleep(for: .seconds(4))
        XCTAssertTrue(m.isGenerating)
        let track = Track(cv)
        while m.isGenerating { try await Task.sleep(for: .milliseconds(20)) }
        try await Task.sleep(for: .milliseconds(1500))
        track.stop()
        XCTAssertLessThan(track.sank, 1, "its words went down \(track.sank) pt")
        XCTAssertLessThan(track.fell, 1, "the page fell \(track.fell) pt")
        XCTAssertEqual(cv.contentOffset.y, end(cv), accuracy: 1)
    }

    /// A short one is let go to the composer, with no blank under it.
    func testAShortReplyToASendRestsOnTheComposer() async throws {
        let (m, cv) = try await page()
        m.devTurn = true
        m.devReply = "好的，记下了。"
        await m.send(text: "记一下", files: [])
        while m.isGenerating { try await Task.sleep(for: .milliseconds(20)) }
        try await Task.sleep(for: .milliseconds(1500))
        XCTAssertEqual(cv.contentInset.bottom, 0, accuracy: 0.6)
        XCTAssertEqual(cv.contentOffset.y, end(cv), accuracy: 1)
    }
}
