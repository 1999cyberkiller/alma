import CoreText
import SwiftUI
import UIKit

/// Allo 1.2.4, the four default-axis weights used for Astra's Latin text.
/// Core Text supplies the user's language and emoji fallback fonts.
enum Allo {
    static let faces = ["Allo-Regular", "Allo-Medium", "Allo-SemiBold", "Allo-Bold"]

    static func register() {
        for face in faces {
            if let url = Bundle.main.url(forResource: face, withExtension: "ttf") {
                CTFontManagerRegisterFontsForURL(url as CFURL, .process, nil)
            }
        }
    }

    static func ui(ofSize size: CGFloat, weight: UIFont.Weight = .regular) -> UIFont {
        let index = weight >= .bold ? 3 : weight >= .semibold ? 2 : weight >= .medium ? 1 : 0
        return UIFont(name: faces[index], size: size) ?? .systemFont(ofSize: size, weight: weight)
    }

    static func preferred(forTextStyle style: UIFont.TextStyle, compatibleWith traits: UITraitCollection? = nil) -> UIFont {
        let reference = UIFont.preferredFont(forTextStyle: style, compatibleWith: traits)
        return ui(ofSize: reference.pointSize, weight: style == .headline ? .semibold : .regular)
    }
}

extension Font {
    private static func alloFace(_ weight: Weight) -> String {
        switch weight {
        case .black, .heavy, .bold: Allo.faces[3]
        case .semibold: Allo.faces[2]
        case .medium: Allo.faces[1]
        default: Allo.faces[0]
        }
    }

    static func allo(size: CGFloat, weight: Weight = .regular) -> Font {
        .custom(alloFace(weight), fixedSize: size)
    }

    static func allo(_ style: TextStyle, weight: Weight? = nil) -> Font {
        let points: CGFloat
        switch style {
        case .largeTitle: points = 34
        case .title: points = 28
        case .title2: points = 22
        case .title3: points = 20
        case .callout: points = 16
        case .subheadline: points = 15
        case .footnote: points = 13
        case .caption: points = 12
        case .caption2: points = 11
        default: points = 17
        }
        return .custom(alloFace(weight ?? (style == .headline ? .semibold : .regular)),
                       size: points, relativeTo: style)
    }
}

/// SwiftUI's relative custom fonts round several Dynamic Type sizes
/// differently from UIKit. Use the actual body point size for both sides
/// of a conversation. Replies keep their existing accessibility cap.
struct MessageTypeface: ViewModifier {
    @Environment(\.dynamicTypeSize) private var size

    func body(content: Content) -> some View {
        let traits = UITraitCollection(preferredContentSizeCategory: UIContentSizeCategory(size))
        let points = UIFont.preferredFont(forTextStyle: .body, compatibleWith: traits).pointSize
        content.font(.allo(size: points))
    }
}
