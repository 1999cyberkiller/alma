import SwiftUI

/// A tab's own page, chat aside: the drawer in one corner, search and a menu
/// in the other, a title that scrolls away with the rows, and the page's
/// button or composer over the tabs.
struct SimpleTabPage<Content: View, More: View, Foot: View>: View {
    let title: LocalizedStringKey
    let nav: SimpleNav
    @Binding var query: String
    let refresh: () async -> Void
    @ViewBuilder var content: Content
    /// The corner's second button.
    @ViewBuilder var more: More
    @ViewBuilder var foot: Foot
    @State private var searching = false
    @State private var keyboard = false

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 0) {
                if searching {
                    SimpleSearchField(query: $query) {
                        withAnimation(Motion.snappy) { searching = false }
                    }
                    .padding(.horizontal, SimpleMetrics.gutter)
                    .padding(.top, 8)
                } else {
                    SimplePageTitle(Text(title))
                }
                SimpleLinkNote()
                content
            }
            .padding(.bottom, 24)
        }
        .scrollDismissesKeyboard(.immediately)
        .softScrollEdges()
        .background(SimplePalette.page.ignoresSafeArea())
        .refreshable { await refresh() }
        .bottomBand(page: SimplePalette.page) {
            if !keyboard { SimpleFoot(nav: nav) { foot } }
        }
        .modifier(KeyboardDocked(docked: $keyboard))
        .barWithoutTitle(Text(title))
        .barYieldsToReading()
        .toolbar {
            ToolbarItem(placement: .topBarLeading) { SimpleMenuButton(nav: nav) }
            ToolbarItem(placement: .topBarTrailing) {
                Button {
                    Haptics.selection()
                    withAnimation(Motion.snappy) { searching = true }
                } label: {
                    SimpleBarLabel("Search", .search)
                }
                .accessibilityIdentifier("simpleSearch")
            }
            ToolbarItem(placement: .topBarTrailing) { more }
        }
    }
}

struct SimplePageTitle: View {
    let title: Text

    init(_ title: Text) { self.title = title }

    var body: some View {
        title
            .font(.title2.weight(.semibold))
            .foregroundStyle(SimplePalette.title)
            .lineLimit(1)
            .padding(.horizontal, SimpleMetrics.margin)
            .padding(.top, 14)
            .accessibilityAddTraits(.isHeader)
    }
}

/// The name over a run of rows.
struct SimpleSectionLabel: View {
    let title: Text

    init(_ title: LocalizedStringKey) { self.title = Text(title) }

    var body: some View {
        title
            .font(.subheadline)
            .foregroundStyle(SimplePalette.secondary)
            .padding(.horizontal, SimpleMetrics.margin)
            .padding(.top, 30)
            .padding(.bottom, 10)
            .accessibilityAddTraits(.isHeader)
    }
}

/// A line where a list has nothing to show.
struct SimpleEmpty: View {
    let title: LocalizedStringKey
    var detail: LocalizedStringKey? = nil

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(title).font(.body).foregroundStyle(SimplePalette.ink)
            if let detail { Text(detail).font(.subheadline).foregroundStyle(SimplePalette.secondary) }
        }
        .padding(.horizontal, SimpleMetrics.margin)
        .padding(.top, 30)
        .accessibilityElement(children: .combine)
    }
}

/// The computer isn't answering: what is listed is last time's.
struct SimpleLinkNote: View {
    @AppEnvironment private var app

    var body: some View {
        switch app.status {
        case .online, .unpaired:
            EmptyView()
        case .connecting:
            line(Text("Connecting to your computer…"))
        case .offline(let why):
            line(Text(why))
        }
    }

    private func line(_ words: Text) -> some View {
        words
            .font(.subheadline)
            .foregroundStyle(SimplePalette.secondary)
            .padding(.horizontal, SimpleMetrics.margin)
            .padding(.top, 8)
    }
}

/// A search field that takes the keyboard as it comes, and goes when closed.
struct SimpleSearchField: View {
    @Binding var query: String
    let close: () -> Void
    @FocusState private var focused: Bool

    var body: some View {
        HStack(spacing: 8) {
            AstraGlyph(.search, size: 20).foregroundStyle(SimplePalette.faint)
            TextField("Search", text: $query)
                .font(.body)
                .submitLabel(.search)
                .autocorrectionDisabled()
                .focused($focused)
                .accessibilityIdentifier("simpleSearchField")
            Button {
                Haptics.selection()
                query = ""
                focused = false
                close()
            } label: {
                AstraGlyph(.x, size: 18)
                    .foregroundStyle(SimplePalette.faint)
                    .frame(width: 32, height: 44)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.pressable)
            .accessibilityLabel("Close")
        }
        .padding(.leading, 14)
        .padding(.trailing, 6)
        .frame(height: 44)
        .background(SimplePalette.pill, in: Capsule())
        .onAppear { focused = true }
    }
}
