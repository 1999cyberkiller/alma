import SwiftUI
import UIKit
import UserNotifications

/// Settings, as they are when they open: the sheet stays the one it opened
/// as while its own switch is turned.
struct SettingsSheet: View {
    @State private var simple = SimplePrefs.shared.shown

    var body: some View {
        if simple { SimpleSettingsView() } else { SettingsView() }
    }
}

/// The switch between the two interfaces, in settings.
struct SimpleInterfaceToggle: View {
    @Bindable private var prefs = SimplePrefs.shared

    var body: some View {
        Toggle("Simple interface", isOn: $prefs.on)
            .toggleStyle(.almaSwitch)
            .accessibilityIdentifier("settings.simple")
    }
}

/// Claude-inspired grouped-card settings for the simple iPhone interface.
/// Every Alma setting stays reachable through concise category cards and
/// focused subpages, each prefixed with an Astra line icon.
struct SimpleSettingsView: View {
    @AppEnvironment private var app
    @Environment(\.dismiss) private var dismiss
    @AppStorage(SimpleUI.nameKey) private var displayName = ""
    @AppStorage(Appearance.key) private var appearance = "system"
    @AppStorage(LaunchPage.key) private var launchPage: LaunchPage = .home
    @AppStorage(PhoneUse.key) private var phoneUse: PhoneUse = .computer
    @AppStorage(GamesHint.offKey) private var gamesHintOff = false
    @AppStorage(TerminalFont.defaultsKey) private var terminalFontRaw = TerminalFont.jetbrains.rawValue
    @AppStorage(TerminalScheme.defaultsKey) private var terminalSchemeRaw = "mac"
    @AppStorage(TerminalInput.lineModeKey) private var terminalLineInput = false
    @AppStorage(TerminalTextSize.defaultsKey) private var terminalTextSize = Double(TerminalTextSize.standard)
    @AppStorage(DictationEngine.defaultsKey) private var dictationEngineRaw = DictationEngine.alma.rawValue
    @AppStorage(VoiceOut.autoReadKey) private var voiceOutAutoRead = false
    @AppStorage(VoiceOut.phoneFirstKey) private var voiceOutPhoneFirst = false
    @AppStorage(ScreenLiveModel.naturalScrollKey) private var screenNaturalScroll = true
    @AppStorage(ScreenLiveModel.fitPhoneKey) private var screenFitPhone = ScreenLiveModel.fitPhoneDefault
    @AppStorage(ScreenLiveModel.fitSizeKey) private var screenFitSize = ScreenFitSize.balanced.rawValue
    @AppStorage(ScreenLiveModel.fitPhoneErrorKey) private var screenFitPhoneError: String?
    @AppStorage(ComposerPrefs.keepKeyboardKey) private var keepKeyboardAfterSend = false
    @Bindable private var effects = EffectsPrefs.shared
    @Bindable private var prefs = SimplePrefs.shared
    @AppStorage(TextSize.defaultsKey) private var textSize = TextSize.standard.rawValue
    @AppStorage(RoutePreference.defaultsKey) private var routePreference: RoutePreference = .automatic
    @AppStorage(LocalRouteNotice.key) private var localRouteNotice = true
    @AppStorage(NotifyPrefs.levelKey) private var notifyLevel: NotifyLevel = .all
    @AppStorage(NotifyPrefs.soundKey) private var notifySound = true
    @AppStorage(NotifyPrefs.batchKey) private var notifyBatch = 0

    @State private var forgetting: Pairing?
    @State private var adding = false
    @State private var showingAbout = false
    @State private var foldingFailed = false

    private var shownNow: PhoneUse {
        if phoneUse != .computer || app.settingsKnown, let s = phoneUse.shown(app.settings, herdrAvailable: app.agents?.available) { return s }
        return Stored.string(MacScope.active(PhoneUse.shownKey)).flatMap(PhoneUse.init(rawValue:)) ?? .both
    }

    private var notificationStatus: UNAuthorizationStatus {
        #if DEBUG
        if ProcessInfo.processInfo.environment["ALMA_DEV_NOTIFY"] == "on" { return .authorized }
        #endif
        return app.notificationStatus
    }

    private var notifies: Bool {
        switch notificationStatus {
        case .authorized, .provisional, .ephemeral: true
        default: false
        }
    }

    private var statusSummary: String {
        switch app.status {
        case .online:
            switch app.route {
            case .direct?:
                switch app.road {
                case .vpn?: String(localized: "Connected · Direct over VPN")
                case .lan?: String(localized: "Connected · Local network")
                case .tailscale?: String(localized: "Connected · Direct over Tailscale")
                case .internet?: String(localized: "Connected · Direct over the internet")
                case nil: String(localized: "Connected · Direct")
                }
            case .relay?: String(localized: "Connected · Via relay")
            case nil: String(localized: "Connected")
            }
        case .connecting: String(localized: "Connecting…")
        case .offline(let m): m
        case .unpaired: String(localized: "Not paired")
        }
    }

    private var statusDotColor: Color {
        switch app.status {
        case .online: Theme.Status.done
        case .connecting: Theme.Status.waiting
        case .offline, .unpaired: Color(.systemGray3)
        }
    }

    private var appearanceLabel: String {
        switch appearance {
        case "light": String(localized: "Light")
        case "dark": String(localized: "Dark")
        default: String(localized: "System")
        }
    }

    private var routeLabel: String {
        switch routePreference {
        case .automatic: String(localized: "Automatic")
        case .noTailnet: String(localized: "Skip Tailscale")
        case .relayOnly: String(localized: "Relay only")
        case .tailnetOnly: String(localized: "Tailscale only")
        }
    }

    private func watchPresence() async {
        while !Task.isCancelled {
            await app.probePresence(minGap: .seconds(5))
            try? await Task.sleep(for: .seconds(20))
        }
    }

    var body: some View {
        NavigationStack {
            SimpleSheetPage(title: "Settings", gap: 16) {
                // Card 1: Profile
                SimpleGroup {
                    NavigationLink { profilePage } label: { profileRow }
                        .accessibilityIdentifier("settings.profile")
                }

                // Card 2: Device & Connection
                SimpleGroup {
                    NavigationLink { devicePage } label: {
                        navRow(.monitor, "Device", value: app.pairing?.title)
                    }
                    .accessibilityIdentifier("settings.devices")
                    NavigationLink { routePage } label: {
                        navRow(.wifi, "Connection Route", value: routeLabel)
                    }
                }

                // Card 3: Core preferences
                SimpleGroup {
                    NavigationLink { appearancePage } label: {
                        navRow(.palette, "Appearance", value: appearanceLabel)
                    }
                    .accessibilityIdentifier("settings.appearance")
                    NavigationLink { featuresPage } label: {
                        navRow(.briefcase, "Features & Chats")
                    }
                    NavigationLink { notificationsPage } label: {
                        navRow(.bell, "Notifications", value: notifies ? notifyLevel.title : String(localized: "Off"))
                    }
                    NavigationLink { privacyPage } label: {
                        navRow(.shield, "Permissions & Privacy",
                               value: app.pairing == nil || !app.settingsKnown ? nil : (app.settings.autoApprove ? String(localized: "Automatic") : String(localized: "Ask every time")))
                    }
                    .accessibilityIdentifier("settings.permissions")
                }

                // Card 4: Extensions & Code
                SimpleGroup {
                    NavigationLink { extensionsPage } label: {
                        let pending = app.bots.supported ? app.bots.pendingProposals.count : 0
                        navRow(.plug, "Extensions & Plugins", badge: pending > 0 ? String(localized: "\(pending) new") : nil)
                    }
                    NavigationLink { terminalPage } label: {
                        navRow(.codeXml, "Terminal & Code")
                    }
                }

                // Card 5: Voice, Translation & Advanced
                SimpleGroup {
                    NavigationLink { voicePage } label: {
                        navRow(.mic, "Voice & Dictation", value: (DictationEngine(rawValue: dictationEngineRaw) ?? .alma).title)
                    }
                    NavigationLink { SimpleTranslationPage() } label: {
                        let mode = LiveTranslator.shared.mode
                        navRow(.globe, "Live translation", value: mode.label)
                    }
                    .accessibilityIdentifier("settings.translation")
                    NavigationLink { advancedPage } label: {
                        navRow(.sliders, "Advanced")
                    }
                }

                // Card 6: Forget current device (mirrors Claude's bottom Sign Out card)
                if let p = app.pairing {
                    SimpleGroup {
                        Button {
                            Haptics.impact(.medium)
                            forgetting = p
                        } label: {
                            SimpleGroupRow(icon: .logOut, title: "Forget This Device", tint: SimplePalette.destructive) {}
                        }
                        .accessibilityIdentifier("settings.forget")
                    }
                }
            }
            .buttonStyle(.pressableRow)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button { dismiss() } label: { SimpleBarLabel("Close", .x) }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button {
                        Haptics.selection()
                        showingAbout = true
                    } label: {
                        SimpleBarLabel("About", .info)
                    }
                    .accessibilityIdentifier("settings.about")
                }
            }
            .navigationDestination(isPresented: $showingAbout) { aboutPage }
        }
        .scrollBounceBehavior(.always, axes: .vertical)
        .presentationContentInteraction(.scrolls)
        .presentationDetents([.large])
        .presentationBackground(SimplePalette.sheet)
        .task {
            AppIconStore.shared.refresh()
            #if DEBUG
            if ProcessInfo.processInfo.environment["ALMA_DEV_SCREEN"] == "addmac" { adding = true }
            #endif
            async let update: Void = app.refreshDesktopUpdate()
            let agents = app.agents
            async let sleep: Void? = agents?.loadSleepSetting()
            await app.refreshNotificationStatus()
            await update
            _ = await sleep
        }
        .task(id: app.connectionGeneration) { await app.refreshSettings() }
        .task(id: app.pairings.map(\.id) + [app.pairing?.id ?? ""]) { await watchPresence() }
        .confirmationDialog(
            "Forget \(forgetting?.title ?? String(localized: "this device"))?",
            isPresented: Binding(get: { forgetting != nil }, set: { if !$0 { forgetting = nil } }),
            titleVisibility: .visible,
            presenting: forgetting
        ) { p in
            Button("Forget", role: .destructive) {
                if p.id == app.pairing?.id { dismiss() }
                app.forget(p.id)
            }
        } message: { _ in
            Text("You'll need to scan the QR code again to reconnect.")
        }
        .sheet(isPresented: $adding) {
            PairingView(onDone: { adding = false; dismiss() })
        }
    }

    // MARK: - Top-level card rows

    private func navRow(_ icon: AstraIcon, _ title: LocalizedStringKey, value: String? = nil, badge: String? = nil) -> some View {
        SimpleGroupRow(icon: icon, title: title, value: value, badge: badge, opens: true) {}
    }

    private var profileRow: some View {
        HStack(spacing: 14) {
            Image("AstraStar").resizable().scaledToFit()
                .frame(width: 26, height: 26)
                .frame(width: 44, height: 44)
                .background(SimplePalette.pill, in: Circle())
            VStack(alignment: .leading, spacing: 2) {
                (displayName.isEmpty ? Text("Your Name") : Text(verbatim: displayName))
                    .font(.allo(.body, weight: .semibold))
                    .foregroundStyle(SimplePalette.ink)
                HStack(spacing: 6) {
                    Circle().fill(statusDotColor).frame(width: 7, height: 7).accessibilityHidden(true)
                    Text(verbatim: [app.pairing?.title, statusSummary].compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: " · "))
                        .font(.allo(.subheadline))
                        .foregroundStyle(SimplePalette.secondary)
                }
            }
            .lineLimit(1)
            Spacer(minLength: 8)
            AstraGlyph(.chevronDown, size: 15, turn: .degrees(-90))
                .foregroundStyle(SimplePalette.secondary.opacity(0.8))
        }
        .padding(.horizontal, 18)
        .frame(minHeight: 74)
        .contentShape(Rectangle())
    }

    // MARK: - Subpages

    private var profilePage: some View {
        SimpleSheetPage(title: "Your Profile", gap: 16) {
            VStack(alignment: .leading, spacing: 8) {
                SimpleGroup {
                    TextField("Your Name", text: $displayName, prompt: Text("Optional"))
                        .textContentType(.nickname)
                        .submitLabel(.done)
                        .font(.allo(.body))
                        .padding(.horizontal, 18)
                        .frame(minHeight: 52)
                        .accessibilityIdentifier("settings.name")
                }
                SimpleNote(words: "Stored on this phone only.")
            }
        }
    }

    private var devicePage: some View {
        SimpleSheetPage(title: app.pairings.count > 1 ? "Your Devices" : "Your Device", gap: 16) {
            VStack(alignment: .leading, spacing: 8) {
                SimpleGroup {
                    ForEach(app.pairings) { p in
                        Button {
                            guard p.id != app.pairing?.id else { return }
                            Haptics.selection()
                            app.switchTo(p.id)
                        } label: {
                            HStack(spacing: 12) {
                                AstraGlyph(.monitor, size: 22)
                                    .foregroundStyle(SimplePalette.ink)
                                VStack(alignment: .leading, spacing: 2) {
                                    Text(verbatim: p.title)
                                        .font(.allo(.body))
                                        .foregroundStyle(SimplePalette.ink)
                                        .lineLimit(1)
                                    if p.id == app.pairing?.id {
                                        HStack(spacing: 5) {
                                            Circle().fill(statusDotColor).frame(width: 7, height: 7)
                                            Text(verbatim: statusSummary)
                                                .font(.allo(.footnote))
                                                .foregroundStyle(SimplePalette.secondary)
                                                .lineLimit(1)
                                        }
                                    } else if let state = app.presence[p.id] {
                                        HStack(spacing: 5) {
                                            Circle().fill(state == .online ? Theme.Status.done : Color(.systemGray3)).frame(width: 7, height: 7)
                                            Text(state == .online ? "Online" : "Offline")
                                                .font(.allo(.footnote))
                                                .foregroundStyle(SimplePalette.secondary)
                                        }
                                    } else {
                                        Text("Paired \(p.pairedAt.formatted(.dateTime.year().month().day().locale(AstraLanguage.locale)))")
                                            .font(.allo(.footnote))
                                            .foregroundStyle(SimplePalette.secondary)
                                    }
                                }
                                Spacer(minLength: 8)
                                if p.id == app.pairing?.id {
                                    Image(systemName: "checkmark")
                                        .font(.system(size: 15, weight: .semibold))
                                        .foregroundStyle(SimplePalette.toggle)
                                }
                            }
                            .padding(.horizontal, 18)
                            .frame(minHeight: 60)
                            .contentShape(Rectangle())
                            .overlay(alignment: .bottom) {
                                SimplePalette.line.frame(height: 0.6).padding(.leading, 52).padding(.trailing, 18).offset(y: 0.6)
                            }
                        }
                        .buttonStyle(.pressableRow)
                        .accessibilityIdentifier("settings.device")
                        .accessibilityAddTraits(p.id == app.pairing?.id ? .isSelected : [])
                    }
                    Button { adding = true } label: {
                        SimpleGroupRow(icon: .plus, title: "Add a Device") {}
                    }
                    .buttonStyle(.pressableRow)
                }
                if app.pairings.count > 1 {
                    SimpleNote(words: "Astra shows one device at a time; switch from the title of your chats. Notifications arrive from all of them; tapping one opens its device.")
                }
            }

            if app.pairings.count > 1 {
                SimpleGroup {
                    UpdateAllDevicesRow()
                        .padding(.horizontal, 18)
                        .padding(.vertical, 10)
                }
            }

            if let p = app.pairing {
                SimpleGroup {
                    SimpleGroupRow(icon: .monitor, title: "Host", value: p.link.host) {}
                    SimpleGroupRow(icon: .shield, title: "Encryption",
                                   value: p.link.e2e ? String(localized: "End-to-end") : String(localized: "Transport only")) {}
                    SimpleGroupRow(icon: .clock, title: "Paired",
                                   value: p.pairedAt.formatted(.dateTime.year().month().day().hour().minute().locale(AstraLanguage.locale))) {}
                    DesktopUpdateRows()
                        .padding(.horizontal, 18)
                        .padding(.vertical, 8)
                }
            }
        }
    }

    private var routePage: some View {
        SimpleSheetPage(title: "Connection Route", gap: 16) {
            SimpleGroup {
                ForEach(RoutePreference.allCases, id: \.self) { pref in
                    SimpleChoice(title: LocalizedStringKey(routeKey(pref)), on: routePreference == pref) {
                        routePreference = pref
                        NotificationCenter.default.post(name: RoutePreference.changed, object: nil)
                    }
                }
            }
            SimpleGroup {
                SimpleGroupRow(icon: .wifi, title: "Local Wi-Fi notice") {
                    Toggle("Local Wi-Fi notice", isOn: $localRouteNotice)
                        .labelsHidden()
                        .tint(SimplePalette.toggle)
                }
            }
        }
    }

    private func routeKey(_ pref: RoutePreference) -> String {
        switch pref {
        case .automatic: "Automatic"
        case .noTailnet: "Skip Tailscale"
        case .relayOnly: "Relay only"
        case .tailnetOnly: "Tailscale only"
        }
    }

    private var appearancePage: some View {
        SimpleSheetPage(title: "Appearance", gap: 20) {
            VStack(alignment: .leading, spacing: 8) {
                SimpleNote(words: "Theme")
                SimpleGroup {
                    SimpleChoice(title: "System", on: appearance == "system") { appearance = "system" }
                    SimpleChoice(title: "Light", on: appearance == "light") { appearance = "light" }
                    SimpleChoice(title: "Dark", on: appearance == "dark") { appearance = "dark" }
                }
            }

            SimpleGroup {
                NavigationLink { AppIconPicker() } label: {
                    SimpleGroupRow(icon: .layoutGrid, title: "App Icon", opens: true) {
                        HStack(spacing: 8) {
                            Text(AppIconStore.shared.current.title)
                                .font(.allo(.callout))
                                .foregroundStyle(SimplePalette.secondary)
                            AppIconThumbnail(choice: AppIconStore.shared.current, size: 24)
                        }
                    }
                }
                .buttonStyle(.pressableRow)
                .accessibilityIdentifier("settings.appIcon")
            }

            VStack(alignment: .leading, spacing: 8) {
                SimpleNote(words: "Text Size")
                SimpleGroup {
                    ForEach(TextSize.allCases) { size in
                        SimpleChoice(title: size.title, on: textSize == size.rawValue) { textSize = size.rawValue }
                    }
                }
                .accessibilityIdentifier("settings.textSize")
            }

            SimpleGroup {
                SimpleGroupRow(icon: .palette, title: "Visual effects") {
                    Toggle("Visual effects", isOn: $effects.visualEffects)
                        .labelsHidden()
                        .tint(SimplePalette.toggle)
                        .accessibilityIdentifier("settings.chatWater")
                }
                SimpleGroupRow(icon: .compass, title: "Chat water") {
                    Toggle("Chat water", isOn: $effects.chatWater)
                        .labelsHidden()
                        .tint(SimplePalette.toggle)
                        .disabled(!effects.visualEffects)
                        .accessibilityIdentifier("settings.chatWaterOnly")
                }
            }

            if SimplePrefs.offered {
                VStack(alignment: .leading, spacing: 8) {
                    SimpleGroup {
                        SimpleGroupRow(icon: .flower, title: "Simple interface") {
                            Toggle("Simple interface", isOn: $prefs.on)
                                .labelsHidden()
                                .tint(SimplePalette.toggle)
                                .accessibilityIdentifier("settings.simple")
                        }
                    }
                    if !prefs.on {
                        SimpleNote(words: "The full interface is back when you close Settings.")
                    }
                }
            }
        }
    }

    private func saveFolding(_ change: ActivityFolding.Change) {
        Task { if await !app.setFolding(change) { foldingFailed = true } }
    }

    private var featuresPage: some View {
        SimpleSheetPage(title: "Features & Chats", gap: 16) {
            SimpleGroup {
                SimpleGroupRow(icon: .smartphone, title: "Use") {
                    Picker("Use", selection: $phoneUse) {
                        ForEach(PhoneUse.allCases, id: \.self) { Text($0.label).tag($0) }
                    }
                    .labelsHidden()
                    .tint(SimplePalette.secondary)
                    .accessibilityIdentifier("settings.phoneUse")
                }
                if shownNow != .herdr {
                    SimpleGroupRow(icon: .rocket, title: "Open at Launch") {
                        Picker("Open at Launch", selection: Binding(
                            get: { shownNow == .alma && launchPage == .herdr ? .home : launchPage },
                            set: { launchPage = $0 }
                        )) {
                            Text("Astra").tag(LaunchPage.home)
                            Text("Chats").tag(LaunchPage.chats)
                            if shownNow == .both { Text("herdr").tag(LaunchPage.herdr) }
                        }
                        .labelsHidden()
                        .tint(SimplePalette.secondary)
                    }
                }
                SimpleGroupRow(icon: .puzzle, title: "Games hint") {
                    Toggle("Games hint", isOn: Binding(get: { !gamesHintOff }, set: { gamesHintOff = !$0 }))
                        .labelsHidden()
                        .tint(SimplePalette.toggle)
                        .accessibilityIdentifier("settings.gamesHint")
                }
            }

            if app.pairing != nil {
                SimpleGroup {
                    SimpleGroupRow(icon: .layers, title: "Tool calls") {
                        Picker("Tool calls", selection: Binding(
                            get: { app.folding.tools },
                            set: { saveFolding(.tools($0)) }
                        )) {
                            ForEach(ActivityFolding.Tools.allCases, id: \.self) { Text($0.label).tag($0) }
                        }
                        .labelsHidden().tint(SimplePalette.secondary)
                        .accessibilityIdentifier("settings.toolCalls")
                    }
                    SimpleGroupRow(icon: .brain, title: "Fold thinking") {
                        Toggle("Fold thinking", isOn: Binding(
                            get: { app.folding.foldsThinking },
                            set: { saveFolding(.foldsThinking($0)) }
                        ))
                        .labelsHidden().tint(SimplePalette.toggle)
                        .accessibilityIdentifier("settings.foldThinking")
                    }
                    .alert("Couldn't save", isPresented: $foldingFailed) {
                        Button("OK", role: .cancel) {}
                    } message: { Text("Check the connection to your computer and try again.") }
                    NavigationLink { FeaturesSettings() } label: {
                        let hidden = Feature.hiddenCount(app.settings.hiddenFeatures)
                        SimpleGroupRow(icon: .layoutGrid, title: "Features to Show",
                                       value: hidden == 0 ? String(localized: "All") : String(localized: "\(hidden) hidden"), opens: true) {}
                    }
                    .buttonStyle(.pressableRow)
                    .accessibilityIdentifier("settings.features")
                    NavigationLink { QuickPhrasesEditor() } label: {
                        SimpleGroupRow(icon: .message, title: "Quick Phrases", opens: true) {}
                    }
                    .buttonStyle(.pressableRow)
                }

                VStack(alignment: .leading, spacing: 8) {
                    SimpleNote(words: "Chat Order")
                    SimpleGroup {
                        SimpleGroupRow(icon: .archive, title: "Projects") {
                            ChatSortPicker(layout: .projects, title: String(localized: "Projects"))
                                .labelsHidden()
                                .tint(SimplePalette.secondary)
                                .accessibilityIdentifier("settings.projectThreadSort")
                        }
                        SimpleGroupRow(icon: .circleCheck, title: "GTD") {
                            ChatSortPicker(layout: .gtd, title: String(localized: "GTD"))
                                .labelsHidden()
                                .tint(SimplePalette.secondary)
                                .accessibilityIdentifier("settings.gtdThreadSort")
                        }
                    }
                    if app.projectThreadSort == .manual {
                        SimpleNote(words: "Keep the order you dragged chats into on your computer. Synced with desktop.")
                    }
                }

                VStack(alignment: .leading, spacing: 8) {
                    SimpleGroup {
                        SimpleGroupRow(icon: .layers, title: "Fold a Lead's Chats Under It") {
                            Toggle("Fold a Lead's Chats Under It", isOn: Binding(
                                get: { app.foldLeadThreads },
                                set: { Haptics.selection(); app.setFoldLeadThreads($0) }
                            ))
                            .labelsHidden()
                            .tint(SimplePalette.toggle)
                            .accessibilityIdentifier("settings.foldLeadThreads")
                        }
                        SimpleGroupRow(icon: .bell, title: "Show Lead child chats in Unread") {
                            Toggle("Show Lead child chats in Unread", isOn: Binding(
                                get: { app.showLeadChildrenInUnread },
                                set: { Haptics.selection(); app.setShowLeadChildrenInUnread($0) }
                            ))
                            .labelsHidden()
                            .tint(SimplePalette.toggle)
                            .accessibilityIdentifier("settings.showLeadChildrenInUnread")
                        }
                    }
                    SimpleNote(words: "By default, only the main Lead chat appears in Unread; child chats stay expandable under it, and approval or question alerts always show. Synced with desktop.")
                }
            }
        }
    }

    private var notificationsPage: some View {
        SimpleSheetPage(title: "Notifications", gap: 16) {
            VStack(alignment: .leading, spacing: 8) {
                SimpleGroup {
                    switch notificationStatus {
                    case .authorized, .provisional, .ephemeral:
                        ForEach(NotifyLevel.allCases, id: \.self) { level in
                            SimpleChoice(title: "\(level.title)", on: notifyLevel == level) {
                                notifyLevel = level
                                app.notifyPrefsChanged()
                            }
                        }
                    case .denied:
                        SimpleGroupRow(icon: .bell, title: "Notifications", value: String(localized: "Off")) {}
                        Button { PushCenter.shared.openSystemSettings() } label: {
                            SimpleGroupRow(icon: .settings, title: "Turn on in iOS Settings", opens: true) {}
                        }
                        .buttonStyle(.pressableRow)
                    default:
                        Button { Task { await app.requestNotifications() } } label: {
                            SimpleGroupRow(icon: .bell, title: "Enable notifications") {}
                        }
                        .buttonStyle(.pressableRow)
                    }
                }
                SimpleNote(words: LocalizedStringKey(notificationsFooterText))
            }

            if notifies {
                SimpleGroup {
                    SimpleGroupRow(icon: .volume, title: "Sound") {
                        Toggle("Sound", isOn: $notifySound)
                            .labelsHidden()
                            .tint(SimplePalette.toggle)
                            .disabled(notifyLevel == .off)
                            .accessibilityIdentifier("settings.notifySound")
                    }
                    SimpleGroupRow(icon: .clock, title: "Notification frequency") {
                        Picker("Notification frequency", selection: $notifyBatch) {
                            ForEach(NotifyPrefs.batches, id: \.self) { Text(NotifyPrefs.batchTitle($0)).tag($0) }
                        }
                        .labelsHidden()
                        .tint(SimplePalette.secondary)
                        .disabled(notifyLevel == .off)
                        .accessibilityIdentifier("settings.notifyBatch")
                    }
                    if app.pushCapable == false {
                        SimpleGroupRow(icon: .send, title: "Delivery", value: String(localized: "Needs Remote Access")) {}
                    }
                }
                .onChange(of: notifySound) { app.notifyPrefsChanged() }
                .onChange(of: notifyBatch) { app.notifyPrefsChanged() }
            }

            if app.pairing != nil {
                SimpleGroup {
                    SimpleGroupRow(icon: .moon, title: "Mute Lead child threads") {
                        Toggle("Mute Lead child threads", isOn: Binding(
                            get: { app.muteLeadChildNotifications },
                            set: { Haptics.selection(); app.setMuteLeadChildNotifications($0) }
                        ))
                        .labelsHidden()
                        .tint(SimplePalette.toggle)
                        .accessibilityIdentifier("settings.muteLeadChildren")
                    }
                    if app.muteLeadChildNotifications {
                        SimpleGroupRow(icon: .bell, title: "Still notify when a child needs me") {
                            Toggle("Still notify when a child needs me", isOn: Binding(
                                get: { app.notifyLeadChildNeedsYou },
                                set: { Haptics.selection(); app.setNotifyLeadChildNeedsYou($0) }
                            ))
                            .labelsHidden()
                            .tint(SimplePalette.toggle)
                            .accessibilityIdentifier("settings.leadChildNeedsYou")
                        }
                    }
                }
            }
        }
    }

    private var notificationsFooterText: String {
        switch notificationStatus {
        case .denied:
            String(localized: "Alma can't tell you when a reply finishes or it has a question while you're away from your computer.")
        case .authorized, .provisional, .ephemeral:
            app.pushCapable == false
                ? String(localized: "Notifications travel through Remote Access. Turn it on in Alma on your computer (Settings → Remote Access) and pair again.")
                : String(localized: "Alma tells you when a reply finishes or it has a question, while you're away from your computer.")
        default:
            String(localized: "Alma tells you when a reply finishes or it has a question, while you're away from your computer.")
        }
    }

    private var privacyPage: some View {
        SimpleSheetPage(title: "Permissions & Privacy", gap: 16) {
            if app.pairing != nil {
                VStack(alignment: .leading, spacing: 8) {
                    SimpleGroup { SimpleMemoryRow() }
                }
                SimpleNote(words: "Permissions")
                SimplePermissionChoices()
            }
            if let p = app.pairing {
                SimpleGroup {
                    SimpleGroupRow(icon: .shield, title: "Encryption",
                                   value: p.link.e2e ? String(localized: "End-to-end") : String(localized: "Transport only")) {}
                }
            }
        }
        .task { await app.refreshSettings() }
    }

    private var extensionsPage: some View {
        SimpleSheetPage(title: "Extensions & Plugins", gap: 16) {
            SimpleGroup {
                NavigationLink { SkillsSettings() } label: {
                    SimpleGroupRow(icon: .plug, title: "Skills", opens: true) {}
                }
                .buttonStyle(.pressableRow)
                if app.bots.supported {
                    NavigationLink { BotsDirectoryView(onOpenThread: { dismiss() }) } label: {
                        let pending = app.bots.pendingProposals.count
                        let info = String(localized: "\(app.bots.bots.count) bots · \(app.bots.rooms.count) rooms")
                        SimpleGroupRow(icon: .users, title: "Bots & Rooms",
                                       value: pending > 0 ? nil : info,
                                       badge: pending > 0 ? String(localized: "\(pending) new") : nil,
                                       opens: true) {}
                    }
                    .buttonStyle(.pressableRow)
                }
            }
        }
    }

    private var terminalPage: some View {
        SimpleSheetPage(title: "Terminal & Code", gap: 16) {
            VStack(alignment: .leading, spacing: 8) {
                SimpleNote(words: "Terminal")
                SimpleGroup {
                    NavigationLink { CodingAgentsSettings() } label: {
                        navRow(.squareTerminal, "Coding Agents")
                    }
                    .buttonStyle(.pressableRow)
                    .accessibilityIdentifier("settings.codingAgents")
                    NavigationLink { TerminalFontPicker() } label: {
                        SimpleGroupRow(icon: .type, title: "Font",
                                       value: (TerminalFont(rawValue: terminalFontRaw) ?? .jetbrains).title, opens: true) {}
                    }
                    .buttonStyle(.pressableRow)
                    SimpleGroupRow(icon: .type, title: "Text Size") {
                        Stepper(value: Binding(
                            get: { Double(TerminalTextSize.clamped(CGFloat(terminalTextSize)).rounded()) },
                            set: { terminalTextSize = $0 }
                        ), in: Double(TerminalTextSize.range.lowerBound)...Double(TerminalTextSize.range.upperBound)) {
                            Text("\(Int(TerminalTextSize.clamped(CGFloat(terminalTextSize)).rounded())) pt")
                                .font(.allo(.callout))
                                .foregroundStyle(SimplePalette.secondary)
                        }
                        .accessibilityIdentifier("settings.terminalTextSize")
                    }
                    NavigationLink { TerminalSchemePicker() } label: {
                        SimpleGroupRow(icon: .palette, title: "Color scheme",
                                       value: TerminalScheme.title(of: .init(rawValue: terminalSchemeRaw)), opens: true) {}
                    }
                    .buttonStyle(.pressableRow)
                    SimpleGroupRow(icon: .squareTerminal, title: "Line input") {
                        Toggle("Line input", isOn: $terminalLineInput)
                            .labelsHidden()
                            .tint(SimplePalette.toggle)
                    }
                }
                SimpleNote(words: "Type a whole line on the phone and send it with Return, for slow connections. Off, every key goes to the computer as you press it, for programs like vim.")
            }

            VStack(alignment: .leading, spacing: 8) {
                SimpleNote(words: "Remote Desktop")
                SimpleGroup {
                    SimpleGroupRow(icon: .monitor, title: "Natural scrolling") {
                        Toggle("Natural scrolling", isOn: $screenNaturalScroll)
                            .labelsHidden()
                            .tint(SimplePalette.toggle)
                    }
                    SimpleGroupRow(icon: .smartphone, title: "Fit to phone screen") {
                        Toggle("Fit to phone screen", isOn: $screenFitPhone)
                            .labelsHidden()
                            .tint(SimplePalette.toggle)
                            .accessibilityIdentifier("settings.fitPhone")
                    }
                    if screenFitPhone {
                        SimpleGroupRow(icon: .monitor, title: "Display size") {
                            Picker("Display size", selection: $screenFitSize) {
                                Text("Larger text").tag(ScreenFitSize.larger.rawValue)
                                Text("Balanced").tag(ScreenFitSize.balanced.rawValue)
                                Text("More space").tag(ScreenFitSize.more.rawValue)
                            }
                            .labelsHidden()
                            .tint(SimplePalette.secondary)
                            .accessibilityIdentifier("settings.fitPhoneSize")
                        }
                    }
                }
                if screenFitPhone, let why = screenFitPhoneError {
                    Text(why).font(.allo(.footnote)).foregroundStyle(Theme.Status.waiting).padding(.horizontal, 18)
                }
            }

            if let agents = app.agents, agents.sleepSetting != nil {
                SimpleGroup {
                    SimpleGroupRow(icon: .moon, title: "Put idle agents to sleep") {
                        AgentSleepRow(agents: agents)
                            .labelsHidden()
                            .tint(SimplePalette.secondary)
                    }
                }
            }
        }
    }

    private var voicePage: some View {
        SimpleSheetPage(title: "Voice & Dictation", gap: 16) {
            VStack(alignment: .leading, spacing: 8) {
                SimpleGroup {
                    NavigationLink { VoiceInputSettings() } label: {
                        SimpleGroupRow(icon: .mic, title: "Engine",
                                       value: (DictationEngine(rawValue: dictationEngineRaw) ?? .alma).title, opens: true) {}
                    }
                    .buttonStyle(.pressableRow)
                    SimpleGroupRow(icon: .volume, title: "Read Alma's replies aloud") {
                        Toggle("Read Alma's replies aloud", isOn: $voiceOutAutoRead)
                            .labelsHidden()
                            .tint(SimplePalette.toggle)
                    }
                    SimpleGroupRow(icon: .volume, title: "Read with the phone's voice") {
                        Toggle("Read with the phone's voice", isOn: $voiceOutPhoneFirst)
                            .labelsHidden()
                            .tint(SimplePalette.toggle)
                    }
                }
                SimpleNote(words: "On, her reply to each message you send is read out. Her speaker reads any reply.")
            }
        }
    }

    private var advancedPage: some View {
        SimpleSheetPage(title: "Advanced", gap: 16) {
            SimpleGroup {
                if ComposerPrefs.sendCanDismiss(ProcessInfo.processInfo.operatingSystemVersion) {
                    SimpleGroupRow(icon: .send, title: "Keep keyboard after sending") {
                        Toggle("Keep keyboard after sending", isOn: $keepKeyboardAfterSend)
                            .labelsHidden()
                            .tint(SimplePalette.toggle)
                    }
                }

            }
        }
    }

    private var aboutPage: some View {
        SimpleSheetPage(title: "About", gap: 16) {
            SimpleGroup {
                SimpleGroupRow(icon: .monitor, title: "Connection", value: statusSummary) {}
                NavigationLink { ConnectionLogView() } label: {
                    SimpleGroupRow(icon: .scrollText, title: "Connection log", opens: true) {}
                }
                .buttonStyle(.pressableRow)
                SimpleGroupRow(icon: .info, title: "Version", value: Bundle.main.versionString) {}
                    .contextMenu {
                        Button { UIPasteboard.general.string = Bundle.main.versionString } label: {
                            SimpleBarLabel("Copy", .copy)
                        }
                    }
            }
        }
    }
}
