import SwiftUI

/// Every chat, by title: the kept ones, then the rest, newest first. No
/// layouts, groups or badges; what a title can't say is one dot at its end.
struct SimpleListView: View {
    @AppEnvironment private var app
    let nav: SimpleNav
    @State private var query = ""
    @State private var rename = RenameDraft()
    /// Worked out again only when the chats or the search change, not on
    /// every render (postmortem/374).
    @State private var memo = ObservedMemo<String, Sections>()

    struct Sections {
        var kept: [ChatThread] = []
        var recent: [ChatThread] = []
        var archived = 0
    }

    var body: some View {
        let search = query.trimmingCharacters(in: .whitespaces)
        let s = memo(search) { Self.sections(app, search: search) }
        List {
            Text("Chats")
                .font(.system(.largeTitle, design: .serif).weight(.semibold))
                .foregroundStyle(Theme.Text.primary)
                .accessibilityAddTraits(.isHeader)
                .simpleRow(top: 0, bottom: 6)
            if !app.threadsLoaded && app.threads.isEmpty {
                ForEach(0..<6, id: \.self) { _ in ThreadRowSkeleton().simpleRow() }
            } else if s.kept.isEmpty && s.recent.isEmpty {
                Text(search.isEmpty ? "No chats yet" : "No results")
                    .foregroundStyle(Theme.Text.secondary)
                    .simpleRow(top: 16)
            }
            section("Favorites", s.kept)
            section("Recents", s.recent)
            if search.isEmpty, app.threadsLoaded {
                if s.archived > 0 { footer("Archived", PersonalRoute.archived) }
                footer("Recently Deleted", PersonalRoute.trash)
            }
        }
        .listStyle(.plain)
        .listSectionSpacing(0)
        .environment(\.defaultMinListRowHeight, 0)
        .scrollContentBackground(.hidden)
        .background(Theme.Surface.background.ignoresSafeArea())
        // iOS 27 cuts rows off at a bar with a hard edge by default.
        .softScrollEdges()
        .scrollDismissesKeyboard(.immediately)
        .refreshable { await app.refreshThreads() }
        .navigationTitle("Chats")
        .navigationBarTitleDisplayMode(.inline)
        .navigationBarBackButtonHidden(true)
        .barWithoutTitle()
        .barYieldsToReading()
        .modifier(SimpleListBars(nav: nav, query: $query))
        .renameThreadSheet($rename)
    }

    @ViewBuilder
    private func section(_ title: LocalizedStringKey, _ chats: [ChatThread]) -> some View {
        if !chats.isEmpty {
            Text(title)
                .font(.footnote.weight(.medium))
                .foregroundStyle(Theme.Text.secondary)
                .accessibilityAddTraits(.isHeader)
                .simpleRow(top: 14, bottom: 4)
            ForEach(chats) { t in row(t) }
        }
    }

    private func row(_ t: ChatThread) -> some View {
        Button {
            Haptics.selection()
            nav.open(t.id)
        } label: {
            SimpleThreadRow(thread: t)
                .beforeTap { app.readyThread(t.id) }
        }
        .buttonStyle(.pressableRow)
        .contextMenu {
            Button { rename.begin(t.id, title: t.title) } label: { Label("Rename", systemImage: "pencil") }
                .disabled(!app.status.isOnline)
            favorite(t)
            if !t.isArchived, !t.isGenerating, !app.hasActiveSubagent(t.id) {
                Button { Task { await app.archiveThread(t.id) } } label: { Label("Archive", systemImage: "archivebox") }
                    .disabled(!app.status.isOnline)
            }
            Button(role: .destructive) { delete(t) } label: { Label("Delete", systemImage: "trash") }
        }
        .simpleRow(top: 0, bottom: 0)
        .swipeActions(edge: .trailing, allowsFullSwipe: true) {
            Button(role: .destructive) { delete(t) } label: { Label("Delete", systemImage: "trash") }
        }
        .swipeActions(edge: .leading) { favorite(t).tint(Theme.Swipe.pin) }
    }

    private func favorite(_ t: ChatThread) -> some View {
        let on = app.isFavorited(t)
        return Button {
            Haptics.selection()
            Task { await app.toggleFavorite(t) }
        } label: {
            Label(on ? "Unfavorite" : "Favorite", systemImage: on ? "star.slash" : "star")
        }
    }

    /// Off the list at once; the computer keeps it 30 days in Recently Deleted.
    private func delete(_ t: ChatThread) {
        Haptics.impact(.medium)
        nav.left(t.id)
        Task { await app.deleteThread(t.id) }
    }

    private func footer(_ title: LocalizedStringKey, _ id: String) -> some View {
        Button {
            Haptics.selection()
            nav.path.append(id)
        } label: {
            Text(title)
                .font(.callout)
                .foregroundStyle(Theme.Text.secondary)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.vertical, 11)
                .contentShape(Rectangle())
        }
        .buttonStyle(.pressableRow)
        .simpleRow(top: 0, bottom: 0)
    }

    /// Chats put off until later in the full interface are listed too: there
    /// is no Later here to find them under.
    static func sections(_ app: AppModel, search: String) -> Sections {
        var s = Sections()
        for t in app.threads {
            let kept = app.isFavorited(t) || t.sidebarPinSlot != nil
            // Runs Alma started by herself, unless the reader kept one.
            if t.isBackgroundRun, !kept { continue }
            if search.isEmpty {
                if t.isArchived { s.archived += 1; continue }
            } else if !t.displayTitle.localizedCaseInsensitiveContains(search) {
                continue
            }
            if kept { s.kept.append(t) } else { s.recent.append(t) }
        }
        return s
    }
}

/// One chat: its title, and a dot while it works (moving), waits on the
/// reader (amber) or has a reply not read yet (blue).
private struct SimpleThreadRow: View {
    @AppEnvironment private var app
    let thread: ChatThread

    var body: some View {
        let waiting = app.waitingKind(for: thread.id)
        let unread = app.unseenReplies[thread.id] != nil && !app.shouldSuppressLeadChildUnread(thread)
        HStack(spacing: 10) {
            Text(thread.displayTitle)
                .font(.body)
                .fontWeight(waiting != nil || unread ? .medium : .regular)
                .foregroundStyle(Theme.Text.primary)
                .lineLimit(1)
            Spacer(minLength: 0)
            if let waiting {
                dot(Theme.Status.waiting).accessibilityLabel(waiting == .approval ? "Needs approval" : "Waiting for answer")
            } else if app.isThreadWorking(thread) {
                BotActivityDot().accessibilityLabel("Working…")
            } else if unread {
                dot(Theme.Personal.blue).accessibilityLabel("Unread")
            }
        }
        .padding(.vertical, 11)
        .contentShape(Rectangle())
    }

    private func dot(_ color: Color) -> some View {
        Circle().fill(color).frame(width: 8, height: 8)
    }
}

private extension View {
    /// A row straight on the page: no line, no cell of its own.
    func simpleRow(top: CGFloat = 8, bottom: CGFloat = 8) -> some View {
        listRowInsets(EdgeInsets(top: top, leading: 20, bottom: bottom, trailing: 20))
            .listRowSeparator(.hidden)
            .listRowBackground(Color.clear)
    }
}
