import SwiftUI

/// Settings, as they are when they open: the sheet stays the one it opened
/// as while its own switch is turned.
struct SettingsSheet: View {
    @State private var simple = SimplePrefs.shared.shown

    var body: some View {
        if simple { SimpleSettingsView() } else { SettingsView() }
    }
}

/// The settings a phone needs day to day, on cards: who is asking, which
/// computer, the look and notifications. The rest is a page further in.
struct SimpleSettingsView: View {
    @AppEnvironment private var app
    @Environment(\.dismiss) private var dismiss
    @AppStorage(Appearance.key) private var appearance = "system"
    @AppStorage(TextSize.defaultsKey) private var textSize = TextSize.standard.rawValue
    @AppStorage(NotifyPrefs.levelKey) private var notifyLevel: NotifyLevel = .all
    @AppStorage(SimpleUI.nameKey) private var name = ""
    @Bindable private var prefs = SimplePrefs.shared

    private static let looks: [(id: String, title: LocalizedStringKey)] = [("system", "System"), ("light", "Light"), ("dark", "Dark")]

    var body: some View {
        NavigationStack {
            SimpleSheetPage(title: "Settings", gap: 24) {
                SimpleGroup { NavigationLink { namePage } label: { profile } }
                SimpleGroup {
                    NavigationLink { SimpleDevicePage { dismiss() } } label: { row(.monitor, "Device", app.pairing?.title) }
                }
                SimpleGroup {
                    NavigationLink { lookPage } label: { row(.palette, "Appearance", appearanceTitle) }
                    NavigationLink { notifyPage } label: { row(.bell, "Notifications", notifies ? notifyLevel.title : String(localized: "Off")) }
                }
                SimpleGroup {
                    SimpleMemoryRow()
                    NavigationLink { SimpleTranslationPage() } label: {
                        row(.globe, "Live translation", LiveTranslator.shared.mode.label)
                    }
                    .accessibilityIdentifier("settings.translation")
                    NavigationLink { SimplePermissionPage() } label: {
                        row(.shield, "Permissions", permissionTitle)
                    }
                    .accessibilityIdentifier("settings.permissions")
                }
                VStack(alignment: .leading, spacing: 10) {
                    SimpleGroup {
                        SimpleGroupRow(icon: .flower, title: "Simple interface") {
                            Toggle("Simple interface", isOn: $prefs.on).labelsHidden().tint(SimplePalette.toggle).accessibilityIdentifier("settings.simple")
                        }
                        NavigationLink { SettingsView(embedded: true) } label: { row(.sliders, "All Settings", nil) }
                            .accessibilityIdentifier("settings.all")
                    }
                    if !prefs.on { SimpleNote(words: "The full interface is back when you close Settings.") }
                }
            }
            .buttonStyle(.pressableRow)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button { dismiss() } label: { SimpleBarLabel("Close", .x) }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    NavigationLink {
                        SimpleSheetPage(title: "About") {
                            SimpleGroup {
                                SimpleGroupRow(icon: .star, title: "Version", value: Bundle.main.versionString) {}
                                SimpleGroupRow(icon: .monitor, title: "Connection") {
                                    status.font(.callout).foregroundStyle(SimplePalette.secondary)
                                }
                                NavigationLink { ConnectionLogView() } label: { row(.sliders, "Connection log", nil) }
                            }
                        }
                    } label: { Label("About", systemImage: "info.circle") }
                    .accessibilityIdentifier("settings.about")
                }
            }
        }
        .presentationDetents([.large])
        .presentationBackground(SimplePalette.sheet)
        .task { await app.refreshNotificationStatus() }
        .task(id: app.connectionGeneration) { await app.refreshSettings() }
    }

    private var appearanceTitle: String {
        switch appearance {
        case "light": String(localized: "Light")
        case "dark": String(localized: "Dark")
        default: String(localized: "System")
        }
    }

    private var permissionTitle: String? {
        guard app.settingsKnown else { return nil }
        return app.settings.autoApprove ? String(localized: "Automatic") : String(localized: "Ask every time")
    }

    private func row(_ icon: AstraIcon, _ title: LocalizedStringKey, _ value: String?) -> some View {
        SimpleGroupRow(icon: icon, title: title, value: value, opens: true) {}
    }

    private var profile: some View {
        HStack(spacing: 14) {
            Image("AstraStar").resizable().frame(width: 28, height: 28)
                .frame(width: 44, height: 44)
                .background(SimplePalette.pill, in: Circle())
            VStack(alignment: .leading, spacing: 2) {
                (name.isEmpty ? Text("Your Name") : Text(verbatim: name)).font(.body).foregroundStyle(SimplePalette.ink)
                status.font(.subheadline).foregroundStyle(SimplePalette.secondary)
            }
            .lineLimit(1)
            Spacer(minLength: 8)
            AstraGlyph(.chevronDown, size: 16, turn: .degrees(-90)).foregroundStyle(SimplePalette.secondary)
        }
        .padding(.horizontal, 18)
        .frame(minHeight: 74)
        .contentShape(Rectangle())
    }

    private var status: Text {
        switch app.status {
        case .online: Text("Connected")
        case .connecting: Text("Connecting…")
        case .offline(let why): Text(why)
        case .unpaired: Text("Not paired")
        }
    }

    private var notifies: Bool {
        switch app.notificationStatus {
        case .authorized, .provisional, .ephemeral: true
        default: false
        }
    }

    // MARK: Pages

    private var namePage: some View {
        SimpleSheetPage(title: "Your Name") {
            SimpleGroup {
                TextField("Your Name", text: $name, prompt: Text("Optional"))
                    .textContentType(.nickname)
                    .submitLabel(.done)
                    .padding(.horizontal, 18)
                    .frame(minHeight: 51)
                    .accessibilityIdentifier("settings.name")
            }
            SimpleNote(words: "Shown in the greeting of a new chat. Kept on this phone.")
        }
    }

    private var lookPage: some View {
        SimpleSheetPage(title: "Appearance", gap: 24) {
            SimpleGroup {
                ForEach(Self.looks, id: \.id) { look in
                    SimpleChoice(title: look.title, on: appearance == look.id) { appearance = look.id }
                }
            }
            VStack(alignment: .leading, spacing: 10) {
                SimpleNote(words: "Text Size")
                SimpleGroup {
                    ForEach(TextSize.allCases) { size in
                        SimpleChoice(title: size.title, on: textSize == size.rawValue) { textSize = size.rawValue }
                    }
                }
            }
        }
    }

    private var notifyPage: some View {
        SimpleSheetPage(title: "Notifications") {
            SimpleGroup {
                if notifies {
                    ForEach(NotifyLevel.allCases, id: \.self) { level in
                        SimpleChoice(title: "\(level.title)", on: notifyLevel == level) {
                            notifyLevel = level
                            app.notifyPrefsChanged()
                        }
                    }
                } else if app.notificationStatus == .denied {
                    Button { PushCenter.shared.openSystemSettings() } label: { SimpleGroupRow(title: "Turn on in iOS Settings", opens: true) {} }
                } else {
                    Button { Task { await app.requestNotifications() } } label: { SimpleGroupRow(title: "Enable notifications") {} }
                }
            }
        }
    }
}

/// The switch between the two interfaces, in the full settings.
struct SimpleInterfaceToggle: View {
    @Bindable private var prefs = SimplePrefs.shared

    var body: some View {
        Toggle("Simple interface", isOn: $prefs.on)
            .toggleStyle(.almaSwitch)
            .accessibilityIdentifier("settings.simple")
    }
}
