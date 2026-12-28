import SwiftUI

/// A new chat in the simple interface: the Astra logo and a few words for the
/// time of day, and nothing to choose from. The composer under it is the page.
struct SimpleGreeting: View {
    @AppEnvironment private var app
    let model: ThreadModel
    @AppStorage(SimpleUI.nameKey) private var name = ""

    @ScaledMetric(relativeTo: .title2) private var size: CGFloat = 38

    var body: some View {
        VStack(spacing: 12) {
            Image("AstraStar")
                .resizable()
                .scaledToFit()
                .frame(width: min(size, 56), height: min(size, 56))
                .accessibilityHidden(true)
            // The hour turns while the page is open.
            TimelineView(.everyMinute) { context in
                Text(Self.words(hour: Calendar.current.component(.hour, from: context.date), name: name))
                    .font(.title2)
                    .foregroundStyle(SimplePalette.greeting)
                    .multilineTextAlignment(.center)
            }
            note
                .font(.subheadline)
                .foregroundStyle(SimplePalette.secondary)
                .multilineTextAlignment(.center)
        }
        .padding(.horizontal, 32)
        // A little above the middle.
        .padding(.bottom, 19)
        .frame(maxWidth: .infinity)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("simpleGreeting")
    }

    /// What the reader should know before writing: no computer to answer, a
    /// private chat, or the project this one is in.
    @ViewBuilder private var note: some View {
        switch app.status {
        case .connecting:
            Text("Connecting to your computer…")
        case .offline(let why):
            Text(why)
        case .online, .unpaired:
            if model.startsPrivate {
                Text("Private chat: Alma won't use her memory or add to it")
            } else if let project = app.projectWorkspaces.first(where: { $0.id == model.workspaceId }) {
                Text("In \(project.displayName)")
            }
        }
    }

    static func words(hour: Int, name: String) -> String {
        let words = switch hour {
        case 5..<12: String(localized: "Good morning")
        case 12..<18: String(localized: "Good afternoon")
        case 18..<23: String(localized: "Good evening")
        default: String(localized: "Up late?")
        }
        let name = name.trimmingCharacters(in: .whitespacesAndNewlines)
        return name.isEmpty ? words : String(localized: "simple.greeting", defaultValue: "\(words), \(name)")
    }
}
