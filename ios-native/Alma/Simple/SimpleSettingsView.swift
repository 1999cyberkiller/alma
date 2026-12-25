import SwiftUI

/// Settings, as they are when they open: the sheet stays the one it opened
/// as while its own switch is turned.
struct SettingsSheet: View {
    @State private var simple = SimplePrefs.shared.shown

    var body: some View {
        if simple { SimpleSettingsView() } else { SettingsView() }
    }
}

/// The settings a phone needs day to day: the computer, the look, and
/// notifications. The rest is a page further in.
struct SimpleSettingsView: View {
    @AppEnvironment private var app
    @Environment(\.dismiss) private var dismiss
    @AppStorage("appearance") private var appearance = "system"
    @AppStorage(TextSize.defaultsKey) private var textSize = TextSize.standard.rawValue
    @AppStorage(NotifyPrefs.levelKey) private var notifyLevel: NotifyLevel = .all
    @AppStorage(SimpleUI.nameKey) private var name = ""
    @Bindable private var prefs = SimplePrefs.shared
    @State private var adding = false

    var body: some View {
        NavigationStack {
            List {
                Section {
                    ForEach(app.pairings) { computer($0) }
                    Button { adding = true } label: { Label("Add a Device", systemImage: "plus") }
                } header: {
                    Text(app.pairings.count > 1 ? "Your Devices" : "Your Device")
                }
                Section {
                    LabeledContent("Your Name") {
                        TextField("Your Name", text: $name, prompt: Text("Optional"))
                            .multilineTextAlignment(.trailing)
                            .textContentType(.nickname)
                            .submitLabel(.done)
                            .accessibilityIdentifier("settings.name")
                    }
                } footer: {
                    Text("Shown in the greeting of a new chat. Kept on this phone.")
                }
                Section("Appearance") {
                    Picker("Theme", selection: $appearance) {
                        Text("System").tag("system")
                        Text("Light").tag("light")
                        Text("Dark").tag("dark")
                    }
                    .pickerStyle(.segmented)
                    Picker("Text Size", selection: $textSize) {
                        ForEach(TextSize.allCases) { Text($0.title).tag($0.rawValue) }
                    }
                }
                Section { notifications }
                    .onChange(of: notifyLevel) { app.notifyPrefsChanged() }
                Section {
                    SimpleInterfaceToggle()
                    NavigationLink("All Settings") { SettingsView(embedded: true) }
                        .accessibilityIdentifier("settings.all")
                } footer: {
                    Text(prefs.on
                         ? "Chats, projects, coding agents and what was made. Turn it off to bring back bots, list layouts, routines and the computer's screen."
                         : "The full interface is back when you close Settings.")
                }
            }
            .listStyle(.insetGrouped)
            .scrollContentBackground(.hidden)
            .background(Theme.Surface.grouped)
            .listRowBackground(Theme.Surface.cell)
            .navigationTitle("Settings")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) { Button("Done") { dismiss() } }
            }
            .sheet(isPresented: $adding) {
                PairingView(onDone: { adding = false; dismiss() })
            }
        }
        .presentationDetents([.large])
        .task { await app.refreshNotificationStatus() }
    }

    private func computer(_ p: Pairing) -> some View {
        let current = p.id == app.pairing?.id
        return Button {
            guard !current else { return }
            Haptics.selection()
            app.switchTo(p.id)
        } label: {
            HStack {
                VStack(alignment: .leading, spacing: SettingsGrid.subtitleGapY) {
                    Text(p.title).foregroundStyle(Theme.Text.primary).lineLimit(1)
                    if current { status.font(.footnote).lineLimit(2) }
                }
                Spacer(minLength: SettingsGrid.trailingMinX)
                if current {
                    Image(systemName: "checkmark").fontWeight(.semibold).foregroundStyle(Theme.accent)
                }
            }
            .contentShape(Rectangle())
        }
        .accessibilityAddTraits(current ? .isSelected : [])
    }

    private var status: Text {
        switch app.status {
        case .online: Text("Connected").foregroundStyle(.secondary)
        case .connecting: Text("Connecting…").foregroundStyle(.secondary)
        case .offline(let why): Text(why).foregroundStyle(Theme.Status.waiting)
        case .unpaired: Text("Not paired").foregroundStyle(.secondary)
        }
    }

    @ViewBuilder private var notifications: some View {
        switch app.notificationStatus {
        case .authorized, .provisional, .ephemeral:
            Picker("Notify", selection: $notifyLevel) {
                ForEach(NotifyLevel.allCases, id: \.self) { Text($0.title).tag($0) }
            }
        case .denied:
            Button("Turn on in iOS Settings") { PushCenter.shared.openSystemSettings() }
        default:
            Button("Enable notifications") { Task { await app.requestNotifications() } }
        }
    }
}

/// The switch between the two interfaces, in both settings.
struct SimpleInterfaceToggle: View {
    @Bindable private var prefs = SimplePrefs.shared

    var body: some View {
        Toggle("Simple interface", isOn: $prefs.on)
            .toggleStyle(.almaSwitch)
            .accessibilityIdentifier("settings.simple")
    }
}
