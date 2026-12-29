import SwiftUI
import UIKit

/// The Astra line icons the simple interface draws: a 24 grid, a 1.5 stroke,
/// and filled only for the selected tab. The set is private, so its files are
/// not in this repository: scripts/sync-astra-icons.mjs reads the names below
/// and copies them in before a build. In a build without them each icon is
/// the SF Symbol named beside it.
enum AstraIcon: String, CaseIterable {
    case menu
    case search
    case filter
    case ellipsis
    case plus
    case x
    case pin
    case settings
    case pencil
    case trash
    case archive
    case message
    case copy
    case users
    case star
    case cpu
    case mic
    case camera
    case image
    case file
    case folder
    case plug
    case brain
    case globe
    case shield
    case monitor
    case refresh
    case arrowRight = "arrow-right"
    case eyeClosed = "eye-closed"
    case chevronDown = "chevron-down"
    case squareTerminal = "square-terminal"
    case codeXml = "code-xml"
    case gitBranch = "git-branch"
    case layoutGrid = "layout-grid"
    case flower
    case moon
    case bookOpen = "book-open"
    case compass
    case chartBar = "chart-bar"
    case leaf
    case coffee
    case rocket
    case palette
    case puzzle
    case mountain
    case sailboat
    case lightbulb
    case umbrella
    case bell
    case sliders
    case share
    case play
    case circleCheck = "circle-check"
    case clock
    case send
    case info
    case user
    case wifi
    case briefcase
    case volume
    case smartphone
    case logOut = "log-out"
    case type
    case layers
    case heart
    case scrollText = "scroll-text"

    var symbol: String {
        switch self {
        case .share: "square.and.arrow.up"
        case .play: "play"
        case .circleCheck: "checkmark.circle"
        case .clock: "clock"
        case .send: "paperplane"
        case .info: "info.circle"
        case .user: "person"
        case .wifi: "wifi"
        case .briefcase: "briefcase"
        case .volume: "speaker.wave.2"
        case .smartphone: "iphone"
        case .logOut: "rectangle.portrait.and.arrow.right"
        case .type: "textformat"
        case .layers: "square.3.layers.3d"
        case .heart: "heart"
        case .scrollText: "doc.text"
        case .menu: "line.3.horizontal"
        case .search: "magnifyingglass"
        case .filter: "line.3.horizontal.decrease"
        case .ellipsis: "ellipsis"
        case .plus: "plus"
        case .x: "xmark"
        case .pin: "pin"
        case .settings: "gearshape"
        case .pencil: "pencil"
        case .trash: "trash"
        case .archive: "archivebox"
        case .message: "bubble.left"
        case .copy: "square.on.square"
        case .users: "person.2"
        case .star: "star"
        case .cpu: "cpu"
        case .mic: "mic"
        case .camera: "camera"
        case .image: "photo"
        case .file: "doc"
        case .folder: "folder"
        case .plug: "powerplug"
        case .brain: "brain"
        case .globe: "globe"
        case .shield: "shield"
        case .monitor: "display"
        case .refresh: "arrow.clockwise"
        case .arrowRight: "arrow.right"
        case .eyeClosed: "eye.slash"
        case .chevronDown: "chevron.down"
        case .squareTerminal: "terminal"
        case .codeXml: "chevron.left.forwardslash.chevron.right"
        case .gitBranch: "arrow.triangle.branch"
        case .layoutGrid: "square.grid.2x2"
        case .flower: "camera.macro"
        case .moon: "moon"
        case .bookOpen: "book"
        case .compass: "safari"
        case .chartBar: "chart.bar"
        case .leaf: "leaf"
        case .coffee: "cup.and.saucer"
        case .rocket: "paperplane"
        case .palette: "paintpalette"
        case .puzzle: "puzzlepiece"
        case .mountain: "mountain.2"
        case .sailboat: "sailboat"
        case .lightbulb: "lightbulb"
        case .umbrella: "umbrella"
        case .bell: "bell"
        case .sliders: "slider.horizontal.3"
        }
    }

    /// Older local sets can predate a document or audio glyph.
    var available: Bool { Self.present && UIImage(named: "astra-\(rawValue)") != nil }

    static let present = UIImage(named: "astra-menu") != nil

    /// For a menu, a system button or a bar item, which size it themselves.
    var image: Image {
        available ? Image("astra-\(rawValue)").renderingMode(.template) : Image(systemName: symbol)
    }
}

// A menu's or a system button's words with the set's icon beside them.
extension Label where Title == Text, Icon == Image {
    init(_ title: LocalizedStringKey, _ icon: AstraIcon) { self.init { Text(title) } icon: { icon.image } }
    init(verbatim title: String, _ icon: AstraIcon) { self.init { Text(verbatim: title) } icon: { icon.image } }
}

extension Button where Label == SwiftUI.Label<Text, Image> {
    init(_ title: LocalizedStringKey, _ icon: AstraIcon, action: @escaping @MainActor () -> Void) {
        self.init(action: action) { SwiftUI.Label(title, icon) }
    }
}

/// An icon at a size of its own, in the colour of what it is in.
struct AstraGlyph: View {
    let icon: AstraIcon
    var size: CGFloat = 24
    /// Quarter turns clockwise: the set has one chevron and one long arrow.
    var turn: Angle = .zero

    init(_ icon: AstraIcon, size: CGFloat = 24, turn: Angle = .zero) {
        self.icon = icon
        self.size = size
        self.turn = turn
    }

    var body: some View {
        Group {
            if icon.available {
                icon.image.resizable().scaledToFit()
            } else {
                Image(systemName: icon.symbol).font(.system(size: size * 0.8))
            }
        }
        .frame(width: size, height: size)
        .rotationEffect(turn)
        .accessibilityHidden(true)
    }
}

/// Scale the opacity of the complete filled artwork, including its cutouts.
/// The original outline and fill have different paths, so both stay mounted.
struct AstraTabGlyph: View {
    let icon: AstraIcon
    let fill: CGFloat
    var size: CGFloat = 24
    var bounceTrigger: Int = 0
    var inkOverride: Color? = nil
    var cutOverride: Color? = nil

    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        ZStack {
            AstraGlyph(icon, size: size)
                .foregroundStyle(inkOverride ?? SimplePalette.tab)
                .opacity(fill < 1 ? 1 : 0)
            filled
                .compositingGroup()
                .opacity(fill)
        }
        .frame(width: size, height: size)
        // The short accent runs only when a choice is committed. Crossing
        // a boundary never starts a delayed task that can outlive the drag.
        .phaseAnimator([false, true], trigger: bounceTrigger) { content, raised in
            let on = raised && !reduceMotion && inkOverride == nil
            content
                .scaleEffect(on ? (icon == .message ? 1.10 : 1.07) : 1)
                .rotationEffect(.degrees(on && icon == .message ? -8 : 0), anchor: .bottomLeading)
                .offset(y: on && icon == .archive ? -2.4 : 0)
        } animation: { raised in
            .spring(duration: raised ? 0.14 : 0.24, bounce: 0.22)
        }
        .accessibilityHidden(true)
    }

    @ViewBuilder private var filled: some View {
        let fg = inkOverride ?? SimplePalette.ink
        let cut = cutOverride ?? SimplePalette.pill
        if AstraIcon.present {
            ZStack {
                layer("").foregroundStyle(fg)
                if icon != .message {
                    layer("-cut").foregroundStyle(cut)
                        .phaseAnimator([false, true], trigger: bounceTrigger) { content, raised in
                            let on = raised && !reduceMotion && inkOverride == nil
                            content.offset(x: on && icon == .squareTerminal ? 1.8 : 0)
                        } animation: { _ in .spring(duration: 0.18, bounce: 0.2) }
                }
                if icon == .copy {
                    layer("-front").foregroundStyle(fg)
                        .phaseAnimator([false, true], trigger: bounceTrigger) { content, raised in
                            let on = raised && !reduceMotion && inkOverride == nil
                            content.offset(x: on ? 1.3 : 0, y: on ? 1.1 : 0)
                        } animation: { _ in .spring(duration: 0.18, bounce: 0.2) }
                }
            }
        } else {
            Image(systemName: icon.symbol).symbolVariant(.fill)
                .font(.system(size: size * 0.8))
                .foregroundStyle(fg)
        }
    }

    private func layer(_ part: String) -> some View {
        Image("astra-tab-\(icon.rawValue)\(part)").renderingMode(.template).resizable().scaledToFit()
    }
}

/// Reveal the three strokes of astra-menu.svg separately. Keep the artwork's
/// shorter third stroke and stagger its motion as in icon-motion.js.
struct AnimatedMenuGlyph: View {
    var trigger: Int = 0
    var size: CGFloat = 22
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        if reduceMotion {
            AstraGlyph(.menu, size: size)
        } else {
            ZStack {
                ForEach(0..<3, id: \.self) { index in
                    AstraGlyph(.menu, size: size)
                        .mask {
                            Rectangle()
                                .frame(height: size / 3)
                                .offset(y: CGFloat(index - 1) * size / 3)
                        }
                        .keyframeAnimator(initialValue: CGFloat(1), trigger: trigger) { stroke, scale in
                            stroke.scaleEffect(x: scale, y: 1, anchor: UnitPoint(x: 3.75 / 24, y: 0.5))
                        } keyframes: { _ in
                            LinearKeyframe(1, duration: Double(index) * 0.045)
                            CubicKeyframe(0.66, duration: 0.12)
                            SpringKeyframe(1, duration: 0.26, spring: .bouncy)
                        }
                }
            }
            .accessibilityHidden(true)
        }
    }
}

/// Speaking: five strokes of the set's weight and round ends. Not in the set.
struct SpeakingWave: Shape {
    func path(in rect: CGRect) -> Path {
        let u = min(rect.width, rect.height) / 24
        let bars: [(x: CGFloat, top: CGFloat, height: CGFloat)] = [(3.5, 11, 2), (7.75, 8.5, 7), (12, 4.75, 14.5), (16.25, 8.5, 7), (20.5, 11, 2)]
        var p = Path()
        for b in bars {
            p.move(to: CGPoint(x: rect.minX + b.x * u, y: rect.minY + b.top * u))
            p.addLine(to: CGPoint(x: rect.minX + b.x * u, y: rect.minY + (b.top + b.height) * u))
        }
        return p.strokedPath(StrokeStyle(lineWidth: 1.7 * u, lineCap: .round))
    }
}
