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
                    SimplePageTitle(Text(title)).padding(.bottom, 5.5)
                }
                SimpleLinkNote()
                content
            }
            .padding(.bottom, 24)
        }
        .scrollDismissesKeyboard(.immediately)
        .softScrollEdges()
        .simpleTopFade()
        .background(SimplePalette.page.ignoresSafeArea())
        .refreshable { await refresh() }
        .simpleFootBand {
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
            .padding(.top, 33)
            .padding(.bottom, 11)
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

// MARK: - The page's ends

extension View {
    /// What a page has at its foot, over its rows: they fade into `page`
    /// from a little above it, and are gone by the tabs. Not `bottomBand`:
    /// there iOS 26's own edge effect left rows readable between the
    /// composer and the tabs.
    func simpleFootBand<Band: View>(page: Color = SimplePalette.page, @ViewBuilder _ band: () -> Band) -> some View {
        safeAreaInset(edge: .bottom, spacing: 0) {
            band().simpleFootFade(page)
        }
    }

    /// The fade alone, behind what lies over the rows' foot.
    func simpleFootFade(_ page: Color) -> some View {
        frame(maxWidth: .infinity).background(alignment: .top) { SimpleFootFade(page: page) }
    }

    /// Rows leave under the clock the same way. The bar shrinks away as a
    /// page is read (iOS 27), and with it the system's own effect.
    func simpleTopFade() -> some View {
        overlay(alignment: .top) {
            Color.clear.frame(height: 0).background(alignment: .bottom) {
                LinearGradient(stops: [.init(color: SimplePalette.page, location: 0.6), .init(color: SimplePalette.page.opacity(0), location: 1)],
                               startPoint: .top, endPoint: .bottom)
                    .ignoresSafeArea(edges: .top)
            }
            .allowsHitTesting(false)
            .accessibilityHidden(true)
        }
    }
}

private struct SimpleFootFade: View {
    let page: Color
    private static let lead: CGFloat = 48

    var body: some View {
        VStack(spacing: 0) {
            LinearGradient(stops: [
                .init(color: page.opacity(0), location: 0),
                .init(color: page.opacity(0.35), location: 0.2),
                .init(color: page.opacity(0.92), location: 0.46),
                .init(color: page, location: 0.62),
            ], startPoint: .top, endPoint: .bottom)
                .frame(height: 104)
            page
        }
        .padding(.top, -Self.lead)
        .ignoresSafeArea(edges: [.bottom, .horizontal])
        .allowsHitTesting(false)
        .accessibilityHidden(true)
    }
}
