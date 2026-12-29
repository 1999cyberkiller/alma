import SwiftUI

/// What the + menu has no room for: memory and live translation;
/// then what Alma may do by herself, and on which computer.
struct SimpleMoreSheet: View {
    let model: ThreadModel
    enum Page: Hashable { case translation, permission, device }

    @AppEnvironment private var app
    @Environment(\.dismiss) private var dismiss
    @Environment(\.dynamicTypeSize) private var typeSize
    @State private var path: [Page] = []

    var body: some View {
        NavigationStack(path: $path) {
            ScrollView {
                VStack(spacing: 15) {
                    SimpleGroup {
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
                .environment(\.defaultMinListRowHeight, 56)
            }
            .modifier(SimpleSheetScrolling())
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
        .presentationDetents(typeSize.isAccessibilitySize ? [.large] : [.height(452), .large])
        .presentationDragIndicator(.visible)
        .presentationBackground(SimplePalette.sheet)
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
                Text("Context").font(.allo(.body))
                Spacer()
                Text(verbatim: "\(usage.shown)%").font(.allo(.body)).monospacedDigit()
            }
            .foregroundStyle(SimplePalette.ink)
            ProgressView(value: min(100, max(0, usage.percent)), total: 100)
                .tint(SimplePalette.toggle)
            Text("\(ContextUsage.tokens(usage.totalTokens)) / \(ContextUsage.tokens(usage.contextWindow)) tokens")
                .font(.allo(.footnote))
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
    var badge: String? = nil
    var tint: Color? = nil
    var opens = false
    @ViewBuilder var trailing: Trailing
    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.defaultMinListRowHeight) private var least
    @ScaledMetric(relativeTo: .body) private var scaled: CGFloat = 24

    var body: some View {
        let large = typeSize.isAccessibilitySize
        let mark = min(scaled, 34)
        let ink = tint ?? SimplePalette.ink
        HStack(spacing: 8) {
            if let icon { AstraGlyph(icon, size: mark).foregroundStyle(ink).padding(.trailing, 8) }
            if let value {
                // The short layout must fit both pieces of text at full width.
                // Move a long value below its label instead of truncating it.
                ViewThatFits(in: .horizontal) {
                    if !large {
                        HStack(spacing: 8) {
                            Text(title).font(.allo(.body)).fixedSize()
                            Spacer(minLength: 8)
                            Text(verbatim: value).font(.allo(.callout))
                                .foregroundStyle(SimplePalette.secondary).fixedSize()
                        }
                    }
                    VStack(alignment: .leading, spacing: 2) {
                        Text(title).font(.allo(.body))
                        Text(verbatim: value).font(.allo(.callout))
                            .foregroundStyle(SimplePalette.secondary)
                    }
                    .multilineTextAlignment(.leading)
                    .fixedSize(horizontal: false, vertical: true)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.vertical, 10)
                }
            } else {
                Text(title).font(.allo(.body))
                    .multilineTextAlignment(.leading)
                    .fixedSize(horizontal: false, vertical: true)
                    .padding(.vertical, 8)
                Spacer(minLength: 8)
            }
            if let badge {
                Text(verbatim: badge)
                    .font(.allo(.caption, weight: .medium))
                    .foregroundStyle(SimplePalette.secondary)
                    .padding(.horizontal, 8)
                    .padding(.vertical, 3)
                    .background(SimplePalette.pill, in: Capsule())
                    .lineLimit(1)
            }
            trailing
            if opens { AstraGlyph(.chevronDown, size: 17, turn: .degrees(-90)).foregroundStyle(SimplePalette.secondary) }
        }
        .foregroundStyle(ink)
        .padding(.horizontal, 20)
        .frame(minHeight: max(51.3, least))
        .contentShape(Rectangle())
        .overlay(alignment: .bottom) {
            // The last row's falls under the card's own edge.
            SimplePalette.line.frame(height: 0.6).padding(.leading, icon == nil ? 20 : 36 + mark).padding(.trailing, 20).offset(y: 0.6)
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

/// A short settings page still moves under a finger, but has no scroll thumb.
/// Re-evaluate only when the contents grow past the available height (text
/// size, rotation, software keyboard or expanding rows), never on each offset.
struct SimpleSheetScrolling: ViewModifier {
    @State private var overflows = false

    @ViewBuilder func body(content: Content) -> some View {
        let scroll = content.scrollBounceBehavior(.always, axes: .vertical)
        if #available(iOS 18, *) {
            scroll
                .onScrollGeometryChange(for: Bool.self) { geometry in
                    let insets = geometry.contentInsets
                    return geometry.contentSize.height + insets.top + insets.bottom > geometry.containerSize.height + 1
                } action: { _, value in
                    overflows = value
                }
                .scrollIndicators(overflows ? .automatic : .hidden, axes: .vertical)
                .simpleScrollEdges(page: SimplePalette.sheet, bottom: true)
        } else {
            // UIKit automatically hides an indicator that would fill its track.
            scroll.simpleScrollEdges(page: SimplePalette.sheet, bottom: true)
        }
    }
}

extension View {
    /// Keep native reordering, text editing and swipe actions on list pages.
    func astraMenuList() -> some View {
        listStyle(.insetGrouped)
            .scrollContentBackground(.hidden)
            .background(SimplePalette.sheet.ignoresSafeArea())
            .modifier(SimpleSheetScrolling())
            .foregroundStyle(SimplePalette.ink)
            .font(.allo(.body))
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
                .padding(.vertical, 16)
        }
        .modifier(SimpleSheetScrolling())
        .background(SimplePalette.sheet.ignoresSafeArea())
        .navigationTitle(title)
        .navigationBarTitleDisplayMode(.inline)
    }
}

struct SimpleNote: View {
    let words: LocalizedStringKey

    var body: some View {
        Text(words).font(.allo(.footnote)).foregroundStyle(SimplePalette.secondary).padding(.horizontal, 18)
    }
}

/// Agents' replies in another language as they are written
/// (Chat/LiveTranslate.swift).
struct SimpleTranslationPage: View {
    var body: some View {
        let lt = LiveTranslator.shared
        return SimpleSheetPage(title: "Live translation", gap: 16) {
            SimpleGroup {
                ForEach(LiveMode.allCases, id: \.self) { mode in
                    SimpleChoice(title: "\(mode.label)", on: lt.mode == mode) { lt.mode = mode }
                }
            }
            SimpleGroup {
                SimpleGroupRow(icon: .globe, title: "Translate from") {
                    Picker("Translate from", selection: Binding(get: { lt.source }, set: { lt.setLanguages(source: $0, target: lt.target) })) {
                        ForEach(LiveLang.sources, id: \.code) { Text($0.name).tag($0.code) }
                    }
                    .labelsHidden()
                    .tint(SimplePalette.secondary)
                    .accessibilityIdentifier("settings.liveTranslate.source")
                }
                SimpleGroupRow(icon: .message, title: "Translate into") {
                    Picker("Translate into", selection: Binding(get: { lt.target }, set: { lt.setLanguages(source: lt.source, target: $0) })) {
                        ForEach(LiveLang.targets, id: \.code) { Text($0.name).tag($0.code) }
                    }
                    .labelsHidden()
                    .tint(SimplePalette.secondary)
                    .accessibilityIdentifier("settings.liveTranslate.target")
                }
            }
            if lt.same {
                Text("Source and target are the same language, so nothing is translated")
                    .font(.allo(.footnote))
                    .foregroundStyle(.red)
                    .padding(.horizontal, 18)
                    .accessibilityIdentifier("settings.liveTranslate.same")
            } else {
                SimpleNote(words: "Agents' replies, translated as they are written.")
            }
        }
        .onAppear { lt.refreshModel() }
    }
}

struct SimplePermissionPage: View {
    @AppEnvironment private var app

    var body: some View {
        SimpleSheetPage(title: "Permissions") { SimplePermissionChoices() }
    }
}

struct SimplePermissionChoices: View {
    @AppEnvironment private var app
    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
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
