import SwiftUI

/// Settled tools leave a single line in the conversation. Build the
/// individual steps only when the sheet opens, outside the scrolling cell.
struct SimpleWorkLog<Steps: View>: View {
    let title: String
    let failed: Bool
    @ViewBuilder var steps: () -> Steps
    @State private var showing = false
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        Button {
            Haptics.selection()
            showing = true
        } label: {
            HStack(spacing: 6) {
                if failed {
                    Image(systemName: "exclamationmark.circle")
                        .foregroundStyle(Theme.Text.destructive)
                        .accessibilityLabel("Failed")
                }
                Text(title).lineLimit(1)
                AstraGlyph(.chevronDown, size: 16, turn: .degrees(-90))
                    .fixedSize()
            }
            .font(.allo(.subheadline))
            .foregroundStyle(SimplePalette.secondary)
            .frame(maxWidth: .infinity, minHeight: 36, alignment: .leading)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("simpleWorkLog")
        .sheet(isPresented: $showing) {
            NavigationStack {
                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 6) { steps() }
                        .padding(.horizontal, 22)
                        .padding(.vertical, 12)
                }
                .navigationTitle(title)
                .navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    ToolbarItem(placement: .cancellationAction) {
                        Button { showing = false } label: { SimpleBarLabel("Close", .x) }
                    }
                }
            }
            .presentationDetents(typeSize.isAccessibilitySize ? [.large] : [.medium, .large])
            .presentationDragIndicator(.visible)
            .presentationBackground(SimplePalette.page)
        }
    }
}

/// A single call opens directly. For a sequence, each disclosure keeps
/// its own state as the sheet grows from half height to full height.
struct SimpleWorkStep<Detail: View>: View {
    let title: String
    let icon: String
    let failed: Bool
    let single: Bool
    @ViewBuilder var detail: () -> Detail
    @State private var open = false

    var body: some View {
        if single {
            detail()
        } else {
            VStack(alignment: .leading, spacing: 6) {
                Button {
                    Haptics.selection()
                    withAnimation(Motion.snappy) { open.toggle() }
                } label: {
                    HStack(spacing: 12) {
                        Image(systemName: failed ? "exclamationmark.circle" : icon)
                            .foregroundStyle(failed ? Theme.Text.destructive : SimplePalette.secondary)
                            .frame(width: 22)
                        Text(title)
                            .foregroundStyle(SimplePalette.ink)
                            .lineLimit(open ? nil : 1)
                            .frame(maxWidth: .infinity, alignment: .leading)
                        AstraGlyph(.chevronDown, size: 16, turn: .degrees(open ? 0 : -90))
                            .foregroundStyle(SimplePalette.secondary)
                    }
                    .font(.allo(.body))
                    .frame(minHeight: 48)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityValue(open ? "Expanded" : "Collapsed")
                .accessibilityIdentifier("simpleWorkStep")
                if open { detail().padding(.bottom, 14) }
            }
        }
    }
}

/// Keep output selectable and wrap to the phone. A long transcript is
/// shown in bounded pieces; Copy always uses the unabridged original.
struct SimpleWorkText: View {
    let title: String
    let text: String
    var tint: Color? = nil
    var language: String? = nil
    @State private var copied = false

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack {
                Text(title).font(.allo(.subheadline, weight: .medium))
                Spacer()
                Button {
                    UIPasteboard.general.string = text
                    Haptics.selection()
                    copied = true
                } label: {
                    AstraGlyph(copied ? .circleCheck : .copy, size: 18)
                        .frame(width: 44, height: 44)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel(copied ? "Copied" : "Copy")
                .accessibilityHint(Text(title))
                .accessibilityIdentifier("simpleWorkCopy")
                .task(id: copied) {
                    guard copied else { return }
                    try? await Task.sleep(for: .seconds(1.5))
                    if !Task.isCancelled { copied = false }
                }
            }
            .foregroundStyle(SimplePalette.secondary)
            LazyVStack(alignment: .leading, spacing: 0) {
                if let language, text.utf8.count <= 20_000 {
                    HighlightedCode(code: text, language: language, streaming: false)
                        .fixedSize(horizontal: false, vertical: true)
                        .textSelection(.enabled)
                } else {
                    ForEach(ToolDetailSheet.codeRows(text)) { line in
                        Text(CodeURL.linked(line.text, color: tint ?? SimplePalette.ink))
                            .font(.system(.footnote, design: .monospaced))
                            .fixedSize(horizontal: false, vertical: true)
                            .textSelection(.enabled)
                    }
                }
            }
            .padding(14)
            .overlay(RoundedRectangle(cornerRadius: 18).strokeBorder(SimplePalette.line).allowsHitTesting(false))
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}
