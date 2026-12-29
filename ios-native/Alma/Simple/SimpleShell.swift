import SwiftUI
import UIKit
import UIKit.UIGestureRecognizerSubclass
import WebKit

/// The page with its tabs, and the drawer under it. UIKit moves them and not
/// SwiftUI: a finger moves one layer, and Core Animation finishes the slide
/// by itself, whatever the main thread is laying out meanwhile.
struct SimpleShell: UIViewControllerRepresentable {
    let app: AppModel
    let nav: SimpleNav
    @Environment(\.scenePhase) private var phase

    func makeUIViewController(context: Context) -> SimpleShellController { SimpleShellController(app, nav) }

    func updateUIViewController(_ shell: SimpleShellController, context: Context) {
        if shell.scene.phase != phase { shell.scene.phase = phase }
    }
}

@MainActor
final class SimpleShellController: UIViewController, UIGestureRecognizerDelegate {
    @Observable final class SceneState { var phase: ScenePhase = .active }

    let scene = SceneState()
    private let app: AppModel
    private let nav: SimpleNav
    /// What moves, with its shadow, and in it all that is cut to the screen's
    /// round corners.
    private let page = Page()
    private let leaf = UIView()
    /// Between the pages and the tabs: what dims or hides a page. Views of
    /// the page's own colour, and never `alpha` on the page: glass is lost
    /// under a view that is partly clear.
    private let veil = UIView()
    private let cover = UIView()
    private lazy var pages = host(SimplePages(nav: nav))
    private lazy var bar = host(
        SimpleTabBar(
            nav: nav,
            scrub: { [weak self] in self?.scrub($0, offset: $1) }
        ),
        insets: false
    )
    private let tabMark = UIView()
    private let previewLayers = SimpleTab.allCases.map { (tab: $0, view: UIImageView()) }
    private var previewStyle: UIUserInterfaceStyle?
    private var preview: SimpleTab?
    private var previewIcons: [String: UIImage] = [:]
    /// Built a moment after the page, and kept: built as it is first pulled
    /// out, it held up the slide.
    private lazy var drawer = host(SimpleDrawer(nav: nav))
    private var drawerInstalled = false
    private let pan = SidePan()
    private lazy var tap = UITapGestureRecognizer(target: self, action: #selector(tapped))
    /// Gestures of the page's own that follow the same finger.
    private var rivals: [UIGestureRecognizer] = []
    private var open = false
    private var start: CGFloat = 0
    /// The side the finger last felt.
    private var felt = false

    private var reach: CGFloat { max(1, view.bounds.width - SimpleMetrics.drawerPeek) }
    private var shift: CGFloat { page.transform.tx }
    /// Not `state != .possible`: a tap leaves the pan failed for a while.
    private var dragging: Bool { pan.state == .began || pan.state == .changed }

    init(_ app: AppModel, _ nav: SimpleNav) {
        self.app = app
        self.nav = nav
        super.init(nibName: nil, bundle: nil)
        nav.slide = { [weak self] in self?.show($0, fresh: $1) }
    }

    required init?(coder: NSCoder) { fatalError() }

    /// A SwiftUI view as a child, with what the app's root gives its own.
    private func host(_ content: some View, insets: Bool = true) -> UIViewController {
        let c = UIHostingController(rootView: Hosted(app: app, scene: scene, content: content))
        c.view.backgroundColor = .clear
        if !insets { c.safeAreaRegions = [] }
        return c
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = UIColor(SimplePalette.drawer)
        view.addSubview(page)
        page.addSubview(leaf)
        page.layer.shadowRadius = 10
        page.layer.shadowOffset = CGSize(width: -1, height: 0)
        leaf.backgroundColor = UIColor(SimplePalette.page)
        leaf.layer.cornerCurve = .continuous
        veil.backgroundColor = UIColor(SimplePalette.page)
        cover.backgroundColor = UIColor(SimplePalette.drawer)
        for v in [veil, cover] { v.isUserInteractionEnabled = false }
        veil.alpha = 0
        for c in [pages, bar] {
            addChild(c)
            leaf.addSubview(c.view)
            c.didMove(toParent: self)
        }
        leaf.insertSubview(veil, aboveSubview: pages.view)
        tabMark.isAccessibilityElement = false
        tabMark.alpha = 0
        tabMark.bounds.size = CGSize(width: 64, height: 64)
        for (_, mark) in previewLayers {
            mark.frame = tabMark.bounds
            mark.contentMode = .scaleAspectFit
            mark.isAccessibilityElement = false
            tabMark.addSubview(mark)
        }
        tabMark.isUserInteractionEnabled = false
        leaf.insertSubview(tabMark, aboveSubview: veil)
        page.close = { [weak self] in self?.nav.closeList() }
        for g in [pan, tap] {
            g.delegate = self
            view.addGestureRecognizer(g)
        }
        pan.addTarget(self, action: #selector(panned))
        Task { [weak self] in
            try? await Task.sleep(for: .milliseconds(180))
            self?.addDrawer()
        }
    }

    private func addDrawer() {
        guard !drawerInstalled else { return }
        drawerInstalled = true
        addChild(drawer)
        view.insertSubview(drawer.view, at: 0)
        view.insertSubview(cover, aboveSubview: drawer.view)
        drawer.didMove(toParent: self)
        drawer.view.isHidden = !open
        viewDidLayoutSubviews()
        drawer.view.layoutIfNeeded()
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        preparePreviews()
        guard let keyboard = view.window.flatMap(KeyboardGuideTracker.install) else { return }
        bar.view.isHidden = keyboard.docked
        let center = NotificationCenter.default
        center.removeObserver(self, name: KeyboardGuideTracker.changed, object: nil)
        center.addObserver(self, selector: #selector(keyboardMoved), name: KeyboardGuideTracker.changed, object: keyboard)
    }

    /// The tabs would show through it.
    @objc private func keyboardMoved(_ note: Notification) {
        bar.view.isHidden = (note.object as? KeyboardGuideTracker)?.docked == true
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        // A phone with a home button has no band under the page.
        let all = view.bounds, band: CGFloat = view.safeAreaInsets.bottom > 0 ? 0 : 8
        let foot = SimpleTabBar.over + SimpleMetrics.tabHeight + view.safeAreaInsets.bottom + band
        page.bounds = all
        page.center = CGPoint(x: all.midX, y: all.midY)
        leaf.frame = all
        pages.view.bounds = all
        pages.view.center = page.center
        veil.frame = all
        if preview == nil { tabMark.center = page.center }
        bar.view.frame = CGRect(x: 0, y: all.height - foot, width: all.width, height: foot)
        // Room for the tabs under every page, whatever is pushed on it. The
        // keyboard covers both.
        let room = SimpleMetrics.tabGap + SimpleMetrics.tabHeight + band
        if pages.additionalSafeAreaInsets.bottom != room { pages.additionalSafeAreaInsets.bottom = room }
        if drawerInstalled {
            drawer.view.bounds = CGRect(x: 0, y: 0, width: reach, height: all.height)
            drawer.view.center = CGPoint(x: reach / 2, y: all.midY)
            cover.frame = all
        }
        if open, !dragging, page.layer.animationKeys() == nil { move(to: reach) }
    }

    override func accessibilityPerformEscape() -> Bool {
        defer { nav.closeList() }
        return open
    }

    // MARK: The drawer

    private func show(_ open: Bool, fresh: Bool) {
        guard open != self.open else { return }
        settle(open, blank: fresh)
        // Seen as soon as it is laid out, with this in the same frame.
        if fresh { UIView.animate(withDuration: 0.2, delay: 0, options: .beginFromCurrentState) { self.veil.alpha = 0 } }
    }

    private func move(to x: CGFloat) {
        // The border tracks the page, including a finger held at the closed edge.
        let edge = min(1, max(0, x / 12))
        leaf.layer.cornerRadius = view.safeAreaInsets.bottom > 0 ? SimpleMetrics.pageCorner * edge : 0
        leaf.layer.borderWidth = 0.7 * edge
        page.layer.shadowOpacity = 0.14 * Float(edge)
        let part = x / reach
        page.transform = CGAffineTransform(translationX: x, y: 0)
        veil.alpha = 0.6 * part
        bar.view.alpha = 1 - 0.6 * part
        cover.alpha = 1 - part
        let inset: CGFloat = UIAccessibility.isReduceMotionEnabled ? 0 : 26
        drawer.view.transform = CGAffineTransform(translationX: -inset * (1 - part), y: 0)
    }

    /// The page leaves its place: the screen's round corners, and an edge.
    private func lift() {
        addDrawer()
        if drawer.view.isHidden { move(to: shift) }
        drawer.view.isHidden = false
        let corner = view.safeAreaInsets.bottom > 0 ? SimpleMetrics.pageCorner : 0
        leaf.clipsToBounds = true
        leaf.layer.borderColor = UIColor(SimplePalette.edge).resolvedColor(with: traitCollection).cgColor
        page.layer.shadowPath = UIBezierPath(roundedRect: page.bounds, cornerRadius: corner).cgPath
    }

    private func settle(_ opens: Bool, speed: CGFloat = 0, blank: Bool = false) {
        lift()
        feel(opens)
        open = opens
        drawer.view.isUserInteractionEnabled = opens
        drawer.view.accessibilityElementsHidden = !opens
        pages.view.isUserInteractionEnabled = !opens
        bar.view.isUserInteractionEnabled = !opens
        page.isAccessibilityElement = opens
        let end = opens ? reach : 0, way = end - shift
        let still = UIAccessibility.isReduceMotionEnabled
        UIView.animate(springDuration: still ? 0.15 : 0.34, bounce: 0, initialSpringVelocity: abs(way) > 1 ? speed / way : 0, delay: 0,
                       options: [.allowUserInteraction, .beginFromCurrentState]) {
            self.move(to: end)
            if blank { self.veil.alpha = 1 }
        } completion: { _ in
            guard !self.open, self.shift == 0, !self.dragging else { return }
            self.drawer.view.isHidden = true
            self.leaf.clipsToBounds = false
        }
        // Off at once, before what is still to be laid out for it.
        CATransaction.flush()
    }

    private func feel(_ open: Bool) {
        guard open != felt else { return }
        felt = open
        Haptics.impact(.medium)
    }

    @objc private func tapped() { nav.closeList() }

    @objc private func panned() {
        switch pan.state {
        case .began:
            Haptics.prepare(.medium)
            // A row pressed as the slide began is not a tap any more.
            for r in rivals {
                r.isEnabled = false
                r.isEnabled = true
            }
            rivals = []
            hideKeyboard()
            // Caught on its way: from where it is seen.
            start = page.layer.presentation()?.affineTransform().tx ?? shift
            lift()
            for v in [page, leaf, veil, bar.view!, cover, drawer.view!] { v.layer.removeAllAnimations() }
            move(to: start)
        case .changed:
            let x = min(reach, max(0, start + pan.translation(in: view).x))
            move(to: x)
            feel(SimpleMotion.drawerFeedback(x / reach, wasOpen: felt))
        case .ended, .cancelled, .failed:
            let speed = pan.state == .ended ? pan.velocity(in: view).x : 0
            let opens = SimpleMotion.drawerOpens(shift: shift, reach: reach, speed: speed, cancelled: pan.state != .ended, wasOpen: open)
            settle(opens, speed: speed)
            if opens { nav.openList() } else { nav.closeList() }
        default: break
        }
    }

    func gestureRecognizer(_ g: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        if open || g === tap { return open && (g !== tap || touch.location(in: page).x > 0) }
        rivals = []
        // Over a tab's own page the way back comes first.
        guard nav.plus == nil, nav.path.isEmpty, touch.location(in: bar.view).y < 0 else { return false }
        var v = touch.view
        while let here = v, here !== view {
            if here is UISlider || here is WKWebView { return false }
            // What scrolls sideways does, until it is at its start.
            if let s = here as? UIScrollView, s.isScrollEnabled, s.contentSize.width > s.bounds.width + 1,
               s.contentOffset.x > 1 - s.adjustedContentInset.left { return false }
            v = here.superview
        }
        return true
    }

    func gestureRecognizerShouldBegin(_ g: UIGestureRecognizer) -> Bool {
        guard g === pan else { return true }
        // A menu can open after touch-down. Its slide belongs to the same
        // finger and must not dismiss the keyboard or start the drawer.
        guard nav.plus == nil else { return false }
        let v = pan.velocity(in: view)
        return abs(v.x) > abs(v.y) && (v.x > 0) != open
    }

    /// Lists wait for the pan, which gives up on them at once (SidePan).
    func gestureRecognizer(_ g: UIGestureRecognizer, shouldBeRequiredToFailBy other: UIGestureRecognizer) -> Bool {
        g === pan && other is UIPanGestureRecognizer && other.view is UIScrollView
    }

    func gestureRecognizer(_ g: UIGestureRecognizer, shouldRecognizeSimultaneouslyWith other: UIGestureRecognizer) -> Bool {
        guard g === pan, !(other is UIPanGestureRecognizer && other.view is UIScrollView) else { return false }
        rivals.append(other)
        return true
    }

    // MARK: The tabs

    private func previewIcon(for tab: SimpleTab) -> UIImage? {
        let style = traitCollection.userInterfaceStyle
        let key = "\(tab.rawValue)|\(style.rawValue)"
        if let cached = previewIcons[key] { return cached }
        let isDark = style == .dark
        let markColor = isDark ? Color(white: 1, opacity: 0.33) : Color(white: 0, opacity: 0.23)
        let cutColor = Color(uiColor: UIColor(SimplePalette.page).resolvedColor(with: traitCollection))
        let renderer = ImageRenderer(
            content: AstraTabGlyph(icon: tab.icon, fill: 1, size: 64, inkOverride: markColor, cutOverride: cutColor)
                .environment(\.colorScheme, isDark ? .dark : .light)
        )
        renderer.scale = max(2, traitCollection.displayScale)
        let image = renderer.uiImage?.withRenderingMode(.alwaysOriginal)
        if let image { previewIcons[key] = image }
        return image
    }

    private func preparePreviews() {
        guard previewStyle != traitCollection.userInterfaceStyle else { return }
        previewStyle = traitCollection.userInterfaceStyle
        for (tab, mark) in previewLayers { mark.image = previewIcon(for: tab) }
    }

    /// Animate the cover once on entry and exit. Inside the gesture, derive
    /// every layer directly from touch, even across several tabs in one frame.
    private func scrub(_ tab: SimpleTab?, offset: CGFloat) {
        let still = UIAccessibility.isReduceMotionEnabled
        let wasScrubbing = preview != nil
        preview = tab
        if let tab {
            preparePreviews()
            let cursor = SimpleTabPosition(CGFloat(tab.index) + offset)
            for (item, mark) in previewLayers {
                // Only the symbol inside this cell is visible. Luminance reaches
                // zero at its boundary, so reversing never shows a pair of marks.
                mark.alpha = cursor.markOpacity(item)
            }
            let dx = still ? 0 : (cursor.value - 1.5) * min(15, view.bounds.width * 0.036)
            tabMark.center = CGPoint(x: page.bounds.midX + dx, y: page.bounds.midY)
            guard !wasScrubbing else { return }
            if !still { tabMark.transform = CGAffineTransform(scaleX: 0.9, y: 0.9) }
            UIView.animate(withDuration: 0.14, delay: 0,
                           options: [.allowUserInteraction, .beginFromCurrentState, .curveEaseOut]) {
                self.veil.alpha = 1
                self.tabMark.alpha = 1
                self.tabMark.transform = .identity
            }
        } else if wasScrubbing {
            UIView.animate(withDuration: 0.20, delay: 0,
                           options: [.allowUserInteraction, .beginFromCurrentState, .curveEaseOut]) {
                self.veil.alpha = 0
                self.tabMark.alpha = 0
                self.tabMark.transform = still ? .identity : CGAffineTransform(scaleX: 0.90, y: 0.90)
            }
        }
    }

    // MARK: Parts

    private struct Hosted<Content: View>: View {
        let app: AppModel
        let scene: SceneState
        let content: Content

        var body: some View {
            content
                .foregroundStyle(Theme.Text.primary)
                .tint(Theme.accent)
                .environment(app)
                .environment(\.openURL, OpenURLAction { ThreadLink.open($0) })
                .environment(\.scenePhase, scene.phase)
                .modifier(TextSizeOverride())
                .modifier(PhoneWidth())
        }
    }

    /// The page. Beside the open drawer it is one button that closes it.
    private final class Page: UIView {
        var close: () -> Void = {}

        override var accessibilityLabel: String? {
            get { String(localized: "Close") }
            set {}
        }
        override var accessibilityTraits: UIAccessibilityTraits {
            get { .button }
            set {}
        }
        override func accessibilityActivate() -> Bool {
            close()
            return true
        }
    }

    /// A pan that gives up on a finger going up or down before a list would
    /// start to scroll, so that no list starts late for it.
    private final class SidePan: UIPanGestureRecognizer {
        private var from = CGPoint.zero

        override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent) {
            maximumNumberOfTouches = 1
            super.touchesBegan(touches, with: event)
            if let t = touches.first { from = t.location(in: nil) }
        }

        override func touchesMoved(_ touches: Set<UITouch>, with event: UIEvent) {
            if state == .possible, let p = touches.first?.location(in: nil), abs(p.y - from.y) > max(6, abs(p.x - from.x)) {
                state = .failed
            } else {
                super.touchesMoved(touches, with: event)
            }
        }
    }
}
