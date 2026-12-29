import UIKit

/// One generator per kind, kept and prepared: a new one each tap had to
/// wake the Taptic Engine first, so the tick came a beat after the finger
/// (postmortem/374).
enum Haptics {
    @MainActor private static let selectionGen = UISelectionFeedbackGenerator()
    @MainActor private static var impactGens: [UIImpactFeedbackGenerator.FeedbackStyle: UIImpactFeedbackGenerator] = [:]
    @MainActor private static let notifyGen = UINotificationFeedbackGenerator()

    @MainActor static func selection() {
        selectionGen.selectionChanged()
        selectionGen.prepare()
    }

    @MainActor private static func generator(_ style: UIImpactFeedbackGenerator.FeedbackStyle) -> UIImpactFeedbackGenerator {
        impactGens[style] ?? {
            let g = UIImpactFeedbackGenerator(style: style)
            impactGens[style] = g
            return g
        }()
    }

    @MainActor static func impact(_ style: UIImpactFeedbackGenerator.FeedbackStyle = .medium) {
        let gen = generator(style)
        gen.impactOccurred()
        gen.prepare()
    }

    /// Another tab: light, but strong enough to be felt through a tap.
    @MainActor static func tabTick(_ strength: CGFloat = 0.65) {
        let gen = generator(.light)
        gen.impactOccurred(intensity: strength)
        gen.prepare()
    }

    /// Awake for a tick that a finger already down is about to need.
    @MainActor static func prepare(_ style: UIImpactFeedbackGenerator.FeedbackStyle) { generator(style).prepare() }

    @MainActor static func notify(_ type: UINotificationFeedbackGenerator.FeedbackType) {
        notifyGen.notificationOccurred(type)
        notifyGen.prepare()
    }
}
