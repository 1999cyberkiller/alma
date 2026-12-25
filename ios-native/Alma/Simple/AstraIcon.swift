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

    var symbol: String {
        switch self {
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
        }
    }

    /// The build has the set. Asked of one icon: the script copies all or none.
    static let present = UIImage(named: "astra-menu") != nil

    /// For a menu, a system button or a bar item, which size it themselves.
    var image: Image {
        Self.present ? Image("astra-\(rawValue)").renderingMode(.template) : Image(systemName: symbol)
    }

    /// For a UIKit menu.
    var uiImage: UIImage? {
        Self.present ? UIImage(named: "astra-\(rawValue)")?.withRenderingMode(.alwaysTemplate) : UIImage(systemName: symbol)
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
            if AstraIcon.present {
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

/// A tab's icon: a line, or, selected, filled, with what is cut out of it in
/// the colour of the pill it stands on.
struct AstraTabGlyph: View {
    let icon: AstraIcon
    let selected: Bool
    var size: CGFloat = 24

    var body: some View {
        Group {
            if !selected {
                AstraGlyph(icon, size: size).foregroundStyle(SimplePalette.faint)
            } else if AstraIcon.present {
                ZStack {
                    layer("").foregroundStyle(SimplePalette.ink)
                    if icon != .message { layer("-cut").foregroundStyle(SimplePalette.pill) }
                    if icon == .copy { layer("-front").foregroundStyle(SimplePalette.ink) }
                }
            } else {
                Image(systemName: icon.symbol).symbolVariant(.fill)
                    .font(.system(size: size * 0.8))
                    .foregroundStyle(SimplePalette.ink)
            }
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }

    private func layer(_ part: String) -> some View {
        Image("astra-tab-\(icon.rawValue)\(part)").renderingMode(.template).resizable().scaledToFit()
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
