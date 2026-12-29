import SwiftUI

/// Collapse only ordinary project messages. Very large pastes already have
/// a separate reader, and short notes keep their natural width and height.
struct SimpleProjectQuestion: ViewModifier {
    let enabled: Bool
    @State private var expanded = false
    @State private var overflows = false
    @ScaledMetric(relativeTo: .body) private var limit: CGFloat = 150

    func body(content: Content) -> some View {
        if enabled {
            let folded = !expanded && overflows
            let limit = self.limit
            VStack(alignment: .leading, spacing: 0) {
                content
                    .fixedSize(horizontal: false, vertical: true)
                    .onGeometryChange(for: Bool.self) { $0.size.height > limit + 1 } action: { overflows = $0 }
                    .frame(maxHeight: expanded ? nil : limit, alignment: .top)
                    .clipped()
                    .mask {
                        if folded {
                            LinearGradient(colors: [.black, .clear], startPoint: UnitPoint(x: 0.5, y: 0.76), endPoint: .bottom)
                        } else {
                            Color.black
                        }
                    }
                if overflows {
                    Button {
                        expanded.toggle()
                        Haptics.selection()
                    } label: {
                        Text(expanded ? "Show less" : "Show more")
                            .font(.allo(.footnote))
                            .foregroundStyle(SimplePalette.secondary)
                            .frame(maxWidth: .infinity, minHeight: 34, alignment: .leading)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityIdentifier("projectQuestionFold")
                }
            }
        } else {
            content
        }
    }
}

/// Only text blocks wear the light card. Activity and tool controls retain
/// their full width and their own touch targets.
struct SimpleProjectReply: ViewModifier {
    @Environment(\.simpleChat) private var chat

    func body(content: Content) -> some View {
        if chat?.inProject == true {
            content
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 16)
                .padding(.vertical, 12)
                .background(SimplePalette.projectReply, in: RoundedRectangle(cornerRadius: 22, style: .continuous))
        } else if chat != nil {
            content.environment(\.replySpacing, .conversation)
        } else {
            content
        }
    }
}

/// Use the conversation's existing half-hour boundaries and localized dates.
struct ConversationStamp: View {
    let date: Date
    @Environment(\.simpleChat) private var chat

    var body: some View {
        if chat?.inProject == true {
            HStack(spacing: 12) {
                rule
                Text(verbatim: PersonalStamp.label(date))
                    .font(.allo(.footnote))
                    .foregroundStyle(SimplePalette.secondary)
                    .layoutPriority(1)
                    .accessibilityAddTraits(.isHeader)
                rule
            }
            .padding(.horizontal, SimpleMetrics.gutter)
            .padding(.vertical, 8)
        } else {
            PersonalStamp(date: date)
        }
    }

    private var rule: some View {
        Canvas { context, size in
            var path = Path()
            let y = size.height / 2
            path.move(to: CGPoint(x: 0, y: y))
            for x in stride(from: CGFloat(0), to: size.width, by: 16) {
                path.addCurve(to: CGPoint(x: x + 16, y: y),
                              control1: CGPoint(x: x + 6, y: y - 4),
                              control2: CGPoint(x: x + 10, y: y + 4))
            }
            context.stroke(path, with: .color(SimplePalette.cardEdge), lineWidth: 0.75)
        }
        .frame(height: 6)
        .accessibilityHidden(true)
    }
}
