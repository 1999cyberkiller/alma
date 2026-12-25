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
                        toggle(.brain, "Memory", isOn: Binding { app.settings.memoryEnabled } set: { app.setMemoryEnabled($0) })
                        row(.globe, "Live translation", value: LiveTranslator.shared.mode == .original ? nil : LiveTranslator.shared.mode.label) { path = [.translation] }
                    }
                    SimpleGroup {
                        row(.shield, "Permissions", value: app.settings.autoApprove ? String(localized: "Automatic") : String(localized: "Ask every time"),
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
        .presentationDetents([typeSize.isAccessibilitySize ? .large : .height(442)])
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

    private func toggle(_ icon: AstraIcon, _ title: LocalizedStringKey, isOn: Binding<Bool>) -> some View {
        SimpleGroupRow(icon: icon, title: title) {
            Toggle(title, isOn: isOn).labelsHidden().tint(SimplePalette.toggle)
                // The arrows' own edge: they are drawn inside their box.
                .padding(.trailing, 3)
                .disabled(!app.settingsKnown || !app.status.isOnline)
        }
    }
}

/// Rows on one white card, a line between them that starts under the words.
struct SimpleGroup<Rows: View>: View {
    @ViewBuilder var rows: Rows

    var body: some View {
        VStack(spacing: 0) { rows }
            .background(SimplePalette.sheetGroup, in: RoundedRectangle(cornerRadius: 26, style: .continuous))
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
        .frame(minHeight: 54)
        .contentShape(Rectangle())
        .overlay(alignment: .bottom) {
            // The last row's falls under the card's own edge.
            SimplePalette.line.frame(height: 0.6).padding(.leading, icon == nil ? 18 : 33 + mark).padding(.trailing, 19).offset(y: 0.6)
        }
    }
}

/// One of a few, ticked.
private struct SimpleChoice: View {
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

private struct SimpleSheetPage<Content: View>: View {
    let title: LocalizedStringKey
    @ViewBuilder var content: Content

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 10) { content }
                .padding(.horizontal, 20)
                .padding(.vertical, 14)
        }
        .scrollBounceBehavior(.basedOnSize)
        .background(SimplePalette.sheet.ignoresSafeArea())
        .navigationTitle(title)
        .navigationBarTitleDisplayMode(.inline)
    }
}

private struct SimpleNote: View {
    let words: LocalizedStringKey

    var body: some View {
        Text(words).font(.footnote).foregroundStyle(SimplePalette.secondary).padding(.horizontal, 18)
    }
}

/// Agents' replies in another language as they are written
/// (Chat/LiveTranslate.swift).
private struct SimpleTranslationPage: View {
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
private struct SimplePermissionPage: View {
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

private struct SimpleDevicePage: View {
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
