import SwiftUI

/// A new chat in the simple interface: a flower and a few words for the time
/// of day, and nothing to choose from. The composer under it is the page.
struct SimpleGreeting: View {
    @AppEnvironment private var app

    var body: some View {
        VStack(spacing: 18) {
            PolliaMark()
                .fill(Theme.Personal.teal)
                .frame(width: 34, height: 34)
                .accessibilityHidden(true)
            // The hour turns while the page is open.
            TimelineView(.everyMinute) { context in
                Text(Self.words(hour: Calendar.current.component(.hour, from: context.date)))
                    .font(.system(.title, design: .serif))
                    .foregroundStyle(Theme.Personal.ink)
                    .multilineTextAlignment(.center)
            }
            switch app.status {
            case .connecting:
                Text("Connecting to your computer…").font(.footnote).foregroundStyle(.secondary)
            case .offline(let why):
                Text(why).font(.footnote).foregroundStyle(.secondary).multilineTextAlignment(.center)
            case .online, .unpaired:
                EmptyView()
            }
        }
        .padding(.horizontal, 32)
        .frame(maxWidth: .infinity)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("simpleGreeting")
    }

    static func words(hour: Int) -> LocalizedStringKey {
        switch hour {
        case 5..<12: "Good morning"
        case 12..<18: "Good afternoon"
        case 18..<23: "Good evening"
        default: "Up late?"
        }
    }
}

/// The flower of Pollia japonica (杜若): six petals round an open centre.
struct PolliaMark: Shape {
    func path(in rect: CGRect) -> Path {
        let side = min(rect.width, rect.height)
        let centre = CGPoint(x: rect.midX, y: rect.midY)
        let petal = Path(ellipseIn: CGRect(x: -side * 0.115, y: -side * 0.5, width: side * 0.23, height: side * 0.36))
        var flower = Path()
        for i in 0..<6 {
            let turn = CGAffineTransform(translationX: centre.x, y: centre.y).rotated(by: .pi / 3 * CGFloat(i))
            flower.addPath(petal, transform: turn)
        }
        return flower
    }
}
