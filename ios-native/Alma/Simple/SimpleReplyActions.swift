import SwiftUI

/// Only under the final block of a finished reply. Older replies keep copy
/// and playback. The full menu, including the time, remains on long press.
struct SimpleReplyActions: View {
    let id: String
    let text: String
    let thread: ThreadModel
    @AppEnvironment private var app
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var copied = false

    var body: some View {
        let latest = thread.tail.lastId == id
        VStack(alignment: .leading, spacing: 18) {
            HStack(spacing: 0) {
                Button {
                    UIPasteboard.general.string = text
                    Haptics.notify(.success)
                    copied = true
                } label: {
                    glyph(copied ? .circleCheck : .copy)
                        .contentTransition(.symbolEffect(.replace))
                }
                .accessibilityLabel(copied ? "Copied" : "Copy")
                .accessibilityIdentifier("simpleReplyCopy")
                .task(id: copied) {
                    guard copied else { return }
                    do { try await Task.sleep(for: .milliseconds(1400)) } catch { return }
                    copied = false
                }

                if latest {
                    ShareLink(item: text) { glyph(.share) }
                        .accessibilityLabel("Share")
                        .accessibilityIdentifier("simpleReplyShare")
                }

                if SpeechText.hasContent(text) {
                    SpeakButton(id: id, text: text, compact: true)
                        .accessibilityIdentifier("simpleReplyPlay")
                }

                if latest {
                    Button {
                        guard !thread.isGenerating, thread.tail.lastId == id else { return }
                        Haptics.impact(.light)
                        Task { await thread.retry(assistantMessageId: id) }
                    } label: {
                        glyph(.refresh)
                    }
                    .disabled(thread.isGenerating || !app.status.isOnline)
                    .accessibilityLabel("Retry")
                    .accessibilityIdentifier("simpleReplyRetry")
                }
            }
            .padding(.leading, -6)
            .buttonStyle(.plain)
            .foregroundStyle(SimplePalette.secondary)
            .animation(reduceMotion ? nil : .snappy(duration: 0.2), value: copied)

            if latest {
                Text("Astra is AI and can make mistakes.")
                    .font(.allo(.footnote))
                    .foregroundStyle(SimplePalette.secondary)
                    .padding(.bottom, 16)
                    .accessibilityIdentifier("simpleReplyNotice")
            }
        }
    }

    private func glyph(_ icon: AstraIcon) -> some View {
        AstraGlyph(icon, size: 17)
            .frame(width: 32, height: 36)
            .contentShape(Rectangle())
    }
}
