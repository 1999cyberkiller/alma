import SwiftUI

/// What the + menu has no room for: the model, memory and live translation;
/// then what Alma may do by herself, and on which computer.
struct SimpleMoreSheet: View {
    enum Page: Hashable { case translation, permission, device }

    @AppEnvironment private var app
    @Environment(\.dismiss) private var dismiss
    @Environment(\.dynamicTypeSize) private var typeSize
    let model: ThreadModel
    @State private var picking = false
    @State private var path: [Page] = []

    var body: some View {
        let id = model.thread?.model ?? app.selectedModel
        NavigationStack(path: $path) {
            ScrollView {
                VStack(spacing: 15) {
                    SimpleGroup {
                        row(.cpu, "Model", value: app.models.first { $0.id == id }?.name, identifier: "simpleMore.model") { picking = true }
                        if model.tail.count > 0, let usage = model.contextUsage, usage.contextWindow > 0 {
                            SimpleContextMeter(usage: usage)
                        }
                        SimpleMemoryRow()
                        row(.globe, "Live translation", value: LiveTranslator.shared.mode == .original ? nil : LiveTranslator.shared.mode.label) { path = [.translation] }
                    }
                    SimpleGroup {
                        row(.shield, "Permissions", value: app.settingsKnown ? (app.settings.autoApprove ? String(localized: "Automatic") : String(localized: "Ask every time")) : nil,
                            identifier: "simpleMore.permission") { path = [.permission] }
                        row(.monitor, "Device", value: app.pairing?.title) { path = [.device] }
                    }
                }
                .padding(.horizontal, 20)
                .padding(.top, 14)
                .padding(.bottom, 20)
            }
            .scrollBounceBehavior(.basedOnSize)
            .background(SimplePalette.sheet.ignoresSafeArea())
            .navigationTitle("More")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button { dismiss() } label: { SimpleBarLabel("Close", .x) }
                }
            }
            .navigationDestination(for: Page.self) { page in
                switch page {
                case .translation: SimpleTranslationPage()
                case .permission: SimplePermissionPage()
                case .device: SimpleDevicePage { dismiss() }
                }
            }
        }
        .presentationDetents(typeSize.isAccessibilitySize ? [.large] : [.height(427), .large])
        .presentationDragIndicator(.visible)
        .presentationBackground(SimplePalette.sheet)
        .sheet(isPresented: $picking) {
            ModelPickerView(threadId: model.thread?.id, threadModel: model.thread?.model, threadEffort: model.thread?.reasoningEffort, threadFast: model.thread?.fastMode)
        }
        .task { await app.refreshSettings() }
    }

    private func row(_ icon: AstraIcon, _ title: LocalizedStringKey, value: String?, identifier: String = "", action: @escaping () -> Void) -> some View {
        Button {
            Haptics.selection()
            action()
        } label: {
            SimpleGroupRow(icon: icon, title: title, value: value, opens: true) {}
        }
        .buttonStyle(.pressableRow)
        .accessibilityIdentifier(identifier)
    }
}

/// The model's per-conversation window, independent of billing or subscription limits.
struct SimpleContextMeter: View {
    let usage: ContextUsage

    var body: some View {
        VStack(alignment: .leading, spacing: 7) {
            HStack {
                Text("Context").font(.body)
                Spacer()
                Text(verbatim: "\(usage.shown)%").monospacedDigit()
            }
            .foregroundStyle(SimplePalette.ink)
            ProgressView(value: min(100, max(0, usage.percent)), total: 100)
                .tint(SimplePalette.toggle)
            Text(verbatim: "\(ContextUsage.tokens(usage.totalTokens)) / \(ContextUsage.tokens(usage.contextWindow)) tokens")
                .font(.footnote)
                .foregroundStyle(SimplePalette.secondary)
        }
        .padding(.horizontal, 18)
        .padding(.vertical, 12)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(Text("Context: \(ContextUsage.tokens(usage.totalTokens)) / \(ContextUsage.tokens(usage.contextWindow)) tokens (\(usage.shown)%)"))
    }
}

/// Both entry points change the same setting on the paired computer.
struct SimpleMemoryRow: View {
    @AppEnvironment private var app

    var body: some View {
        SimpleGroupRow(icon: .brain, title: "Memory") {
            Toggle("Memory", isOn: Binding { app.settings.memoryEnabled } set: { app.setMemoryEnabled($0) })
                .labelsHidden()
                .tint(SimplePalette.toggle)
                .padding(.trailing, 3)
                .disabled(!app.settingsKnown || !app.status.isOnline)
                .accessibilityIdentifier("simpleMemory")
        }
    }
}

/// Rows on one white card, a line between them that starts under the words.
struct SimpleGroup<Rows: View>: View {
    @ViewBuilder var rows: Rows

    var body: some View {
        VStack(spacing: 0) { rows }
            .background(SimplePalette.card, in: RoundedRectangle(cornerRadius: 26, style: .continuous))
            .clipShape(RoundedRectangle(cornerRadius: 26, style: .continuous))
    }
}

/// A name, what is set (`value`), and at the end a control or, on a row that
/// opens a page, an arrow.
struct SimpleGroupRow<Trailing: View>: View {
    var icon: AstraIcon? = nil
    let title: LocalizedStringKey
    var value: String? = nil
    var opens = false
    @ViewBuilder var trailing: Trailing
    @Environment(\.dynamicTypeSize) private var typeSize
    @ScaledMetric(relativeTo: .body) private var scaled: CGFloat = 24

    var body: some View {
        let large = typeSize.isAccessibilitySize
        let mark = min(scaled, 38)
        HStack(spacing: 8) {
            if let icon { AstraGlyph(icon, size: mark).padding(.trailing, 7) }
            if large {
                // No room side by side: what is set goes under its name.
                VStack(alignment: .leading, spacing: 2) {
                    Text(title).font(.body)
                    if let value { Text(verbatim: value).font(.callout).foregroundStyle(SimplePalette.secondary) }
                }
                .padding(.vertical, 10)
            } else {
                Text(title).font(.body).lineLimit(1).layoutPriority(1)
            }
            Spacer(minLength: 8)
            if !large, let value { Text(verbatim: value).font(.callout).foregroundStyle(SimplePalette.secondary).lineLimit(1) }
            trailing
            if opens { AstraGlyph(.chevronDown, size: 16, turn: .degrees(-90)).foregroundStyle(SimplePalette.secondary) }
        }
        .foregroundStyle(SimplePalette.ink)
        .padding(.horizontal, 18)
        .frame(minHeight: 51)
        .contentShape(Rectangle())
        .overlay(alignment: .bottom) {
            // The last row's falls under the card's own edge.
            SimplePalette.line.frame(height: 0.6).padding(.leading, icon == nil ? 18 : 33 + mark).padding(.trailing, 19).offset(y: 0.6)
        }
    }
}

/// One of a few, ticked.
struct SimpleChoice: View {
    let title: LocalizedStringKey
    let on: Bool
    let pick: () -> Void

    var body: some View {
        Button {
            Haptics.selection()
            pick()
        } label: {
            SimpleGroupRow(title: title) {
                if on { Image(systemName: "checkmark").fontWeight(.medium).foregroundStyle(SimplePalette.toggle) }
            }
        }
        .buttonStyle(.pressableRow)
        .accessibilityAddTraits(on ? .isSelected : [])
    }
}

struct SimpleSheetPage<Content: View>: View {
    let title: LocalizedStringKey
    var gap: CGFloat = 10
    @ViewBuilder var content: Content

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: gap) { content }
                .padding(.horizontal, 20)
                .padding(.vertical, 14)
        }
        .scrollBounceBehavior(.basedOnSize)
        .background(SimplePalette.sheet.ignoresSafeArea())
        .navigationTitle(title)
        .navigationBarTitleDisplayMode(.inline)
    }
}

struct SimpleNote: View {
    let words: LocalizedStringKey

    var body: some View {
        Text(words).font(.footnote).foregroundStyle(SimplePalette.secondary).padding(.horizontal, 18)
    }
}

/// Agents' replies in another language as they are written
/// (Chat/LiveTranslate.swift).
struct SimpleTranslationPage: View {
    var body: some View {
        let lt = LiveTranslator.shared
        SimpleSheetPage(title: "Live translation") {
            SimpleGroup {
                ForEach(LiveMode.allCases, id: \.self) { mode in
                    SimpleChoice(title: "\(mode.label)", on: lt.mode == mode) { lt.mode = mode }
                }
            }
            SimpleGroup {
                SimpleGroupRow(title: "Translate into") {
                    Picker("Translate into", selection: Binding { lt.target } set: { lt.setLanguages(source: lt.source, target: $0) }) {
                        ForEach(LiveLang.targets, id: \.code) { Text($0.name).tag($0.code) }
                    }
                    .labelsHidden()
                    .tint(SimplePalette.secondary)
                }
            }
            SimpleNote(words: "Agents' replies, translated as they are written.")
        }
    }
}

/// Settings › General › "Auto-approve all tool requests" on the computer.
struct SimplePermissionPage: View {
    @AppEnvironment private var app

    var body: some View {
        SimpleSheetPage(title: "Permissions") {
            SimpleGroup {
                SimpleChoice(title: "Ask every time", on: !app.settings.autoApprove) { app.setAutoApprove(false) }
                SimpleChoice(title: "Automatic", on: app.settings.autoApprove) { app.setAutoApprove(true) }
            }
            .disabled(!app.settingsKnown || !app.status.isOnline)
            SimpleNote(words: "Automatic lets Alma run commands and change files on your computer without asking first. It applies to every chat, on the computer too.")
        }
    }
}

struct SimpleDevicePage: View {
    @AppEnvironment private var app
    let picked: () -> Void
    @State private var adding = false

    var body: some View {
        SimpleSheetPage(title: "Device") {
            SimpleGroup {
                ForEach(app.pairings) { p in
                    SimpleChoice(title: "\(p.title)", on: p.id == app.pairing?.id) {
                        guard p.id != app.pairing?.id else { return }
                        app.switchTo(p.id)
                        picked()
                    }
                }
                Button { adding = true } label: { SimpleGroupRow(title: "Add a Device") { AstraGlyph(.plus, size: 20) } }
                    .buttonStyle(.pressableRow)
            }
            SimpleNote(words: "Chats, projects and files are those of the computer picked here.")
        }
        .sheet(isPresented: $adding) { PairingView(onDone: { adding = false; picked() }) }
    }
}
