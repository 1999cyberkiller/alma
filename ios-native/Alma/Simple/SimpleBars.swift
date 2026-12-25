// The simple interface's bars: the system's own, so that they are iOS 27's
// glass there, follow the Liquid Glass slider in the system's settings, and
// are plain bars before iOS 26.

import SwiftUI

extension View {
    /// iOS 27: the navigation bar shrinks away as the page is read down and
    /// comes back as it is read up.
    @ViewBuilder
    func barYieldsToReading() -> some View {
        #if compiler(>=6.4)
        if #available(iOS 27.0, *) {
            toolbarMinimizationBehavior(.onScrollDown, for: .navigationBar)
        } else {
            self
        }
        #else
        self
        #endif
    }

    /// The bar keeps no title of its own; Back's menu and VoiceOver still
    /// have it.
    @ViewBuilder
    func barWithoutTitle() -> some View {
        if #available(iOS 18.0, *) {
            toolbar(removing: .title)
        } else {
            toolbar { ToolbarItem(placement: .principal) { Color.clear.frame(width: 1, height: 1).accessibilityHidden(true) } }
        }
    }
}

/// A chat's bar in the simple interface: the list on the left; a new chat and
/// the chat's few actions on the right, once there is something in it.
struct SimpleChatBar: ViewModifier {
    struct Actions {
        let rename: () -> Void
        let pickModel: () -> Void
        let files: () -> Void
        let subagents: () -> Void
    }

    @AppEnvironment private var app
    let simple: SimpleChat?
    let model: ThreadModel
    /// Other chats finished a reply, or wait on an answer.
    let othersWaiting: Bool
    let actions: Actions

    func body(content: Content) -> some View {
        if let simple {
            content
                .barWithoutTitle()
                .barYieldsToReading()
                .toolbar {
                    if simple.isHome {
                        ToolbarItem(placement: .topBarLeading) { listButton(simple.nav) }
                    }
                    if model.tail.count > 0 { trailing(simple.nav) }
                }
        } else {
            content
        }
    }

    @ToolbarContentBuilder
    private func trailing(_ nav: SimpleNav) -> some ToolbarContent {
        #if compiler(>=6.4)
        if #available(iOS 27.0, *) {
            ToolbarItem(placement: .topBarPinnedTrailing) { newChatButton(nav) }
            ToolbarOverflowMenu { menuItems }
        } else {
            trailingBefore27(nav)
        }
        #else
        trailingBefore27(nav)
        #endif
    }

    @ToolbarContentBuilder
    private func trailingBefore27(_ nav: SimpleNav) -> some ToolbarContent {
        ToolbarItem(placement: .topBarTrailing) { newChatButton(nav) }
        ToolbarItem(placement: .topBarTrailing) {
            Menu { menuItems } label: { Label("More", systemImage: "ellipsis") }
                .accessibilityIdentifier("simpleMore")
        }
    }

    private func listButton(_ nav: SimpleNav) -> some View {
        Button {
            Haptics.selection()
            hideKeyboard()
            nav.openList()
        } label: {
            Label {
                Text("Chats")
            } icon: {
                Image(systemName: "line.3.horizontal")
                    .overlay(alignment: .topTrailing) {
                        if othersWaiting {
                            Circle().fill(Theme.Personal.blue).frame(width: 7, height: 7).offset(x: 4, y: -3)
                        }
                    }
            }
        }
        .accessibilityValue(othersWaiting ? Text("New replies") : Text(verbatim: ""))
        .accessibilityIdentifier("simpleList")
    }

    private func newChatButton(_ nav: SimpleNav) -> some View {
        Button {
            Haptics.impact(.light)
            nav.newChat(app)
        } label: {
            Label("New Chat", systemImage: "square.and.pencil")
        }
        .accessibilityIdentifier("simpleNewChat")
    }

    @ViewBuilder private var menuItems: some View {
        Button(action: actions.rename) { Label("Rename", systemImage: "pencil") }
            .disabled(!app.status.isOnline || model.thread == nil)
        Button(action: actions.pickModel) { Label("Change Model", systemImage: "cpu") }
        Button(action: actions.files) { Label("Files", systemImage: "folder") }
        if model.hasSubagentCalls {
            Button(action: actions.subagents) { Label("Subagents", systemImage: "person.2") }
        }
    }
}

/// The list's bars: Back towards the chat it came in over, and along the
/// foot, in reach of a thumb, Settings, the search field and a new chat.
struct SimpleListBars: ViewModifier {
    @AppEnvironment private var app
    let nav: SimpleNav
    @Binding var query: String

    func body(content: Content) -> some View {
        if #available(iOS 26.0, *) {
            content
                .searchable(text: $query, prompt: Text("Search"))
                .toolbar {
                    ToolbarItem(placement: .topBarTrailing) { back }
                    ToolbarItem(placement: .bottomBar) { settings }
                    ToolbarSpacer(.fixed, placement: .bottomBar)
                    DefaultToolbarItem(kind: .search, placement: .bottomBar)
                    ToolbarSpacer(.fixed, placement: .bottomBar)
                    ToolbarItem(placement: .bottomBar) {
                        compose.buttonStyle(.glassProminent).tint(Theme.Personal.primary)
                    }
                }
        } else {
            content
                .searchable(text: $query, prompt: Text("Search"))
                .toolbar {
                    ToolbarItem(placement: .topBarTrailing) { back }
                    ToolbarItemGroup(placement: .bottomBar) {
                        settings
                        Spacer()
                        compose
                    }
                }
        }
    }

    private var back: some View {
        Button {
            Haptics.selection()
            nav.goHome()
        } label: {
            Label("Back", systemImage: "chevron.right")
        }
        .accessibilityIdentifier("simpleListBack")
    }

    private var settings: some View {
        Button {
            Haptics.selection()
            app.settingsOpen = true
        } label: {
            Label("Settings", systemImage: "gearshape")
        }
        .accessibilityIdentifier("simpleSettings")
    }

    private var compose: some View {
        Button {
            Haptics.impact(.light)
            nav.newChat(app)
        } label: {
            Label("New Chat", systemImage: "square.and.pencil")
        }
        .accessibilityIdentifier("simpleCompose")
    }
}
