import SwiftUI

/// A tab's own page, chat aside: the drawer in one corner, search and a menu
/// in the other, a title that scrolls away with the rows, and the page's
/// button or composer over the tabs. Searching, the field is there instead,
/// on the keyboard.
struct SimpleTabPage<Content: View, More: View, Foot: View>: View {
    let title: LocalizedStringKey
    let prompt: LocalizedStringKey
    let nav: SimpleNav
    @Binding var query: String
    let refresh: () async -> Void
    @ViewBuilder var content: Content
    /// The corner's second button.
    @ViewBuilder var more: More
    @ViewBuilder var foot: Foot
    @State private var searching = false
    @FocusState private var focused: Bool

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 0) {
                SimplePageTitle(Text(title)).padding(.bottom, 5.5)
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
            Group {
                if searching {
                    SimpleSearchBar(prompt: prompt, query: $query, focused: $focused) {
                        withAnimation(Motion.snappy) { searching = false }
                    }
                } else {
                    foot
                }
            }
            .padding(.top, 6)
        }
        .barWithoutTitle(Text(title))
        .barYieldsToReading()
        .toolbar {
            ToolbarItem(placement: .topBarLeading) { SimpleMenuButton(nav: nav) }
            ToolbarItem(placement: .topBarTrailing) {
                Button {
                    Haptics.selection()
                    if searching {
                        focused = true
                    } else {
                        withAnimation(Motion.snappy) { searching = true }
                    }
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

/// The search on a page: it takes the keyboard as it comes, and rests on it.
struct SimpleSearchBar: View {
    let prompt: LocalizedStringKey
    @Binding var query: String
    var focused: FocusState<Bool>.Binding
    let close: () -> Void

    var body: some View {
        HStack(spacing: 12) {
            SimpleSearchField(query: $query, focused: focused, height: 52, prompt: prompt)
            SimpleGlassButton(title: "Close", icon: .x, size: 52) {
                query = ""
                focused.wrappedValue = false
                close()
            }
            .accessibilityIdentifier("simpleSearchClose")
        }
        .padding(.horizontal, SimpleMetrics.gutter)
        .padding(.bottom, 8)
        .onAppear { focused.wrappedValue = true }
    }
}

struct SimpleSearchField: View {
    @Binding var query: String
    var focused: FocusState<Bool>.Binding
    let height: CGFloat
    var prompt: LocalizedStringKey = "Search"
    var identifier = "simpleSearchField"
    @Namespace private var glassSpace

    var body: some View {
        HStack(spacing: 10) {
            if focused.wrappedValue || !query.isEmpty { AstraGlyph(.search, size: 22).foregroundStyle(SimplePalette.ink) }
            TextField(prompt, text: $query, prompt: Text(prompt).foregroundStyle(SimplePalette.faint))
                .font(.body)
                .submitLabel(.search)
                .autocorrectionDisabled()
                .textInputAutocapitalization(.never)
                .focused(focused)
                .accessibilityIdentifier(identifier)
            if !query.isEmpty {
                Button {
                    query = ""
                    focused.wrappedValue = true
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .foregroundStyle(SimplePalette.secondary)
                        .frame(width: 36, height: 44)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel("Clear search")
                .accessibilityIdentifier("simpleSearchClear")
            }
        }
        .padding(.horizontal, 17)
        .frame(height: height)
        .contentShape(Capsule())
        .onTapGesture { focused.wrappedValue = true }
        .composerGlassPiece(Capsule(), id: "search", in: glassSpace)
    }
}

/// A round of glass with an icon, away from the system's bars.
struct SimpleGlassButton: View {
    let title: LocalizedStringKey
    let icon: AstraIcon
    let size: CGFloat
    let action: () -> Void
    @Namespace private var glassSpace

    var body: some View {
        Button {
            Haptics.selection()
            action()
        } label: {
            AstraGlyph(icon)
                .foregroundStyle(SimplePalette.ink)
                .frame(width: size, height: size)
                .contentShape(Circle())
        }
        .buttonStyle(.pressable)
        .composerGlassPiece(Circle(), id: "button", in: glassSpace)
        .accessibilityLabel(title)
    }
}

// MARK: - The page's ends

extension View {
    /// What a page has at its foot, over its rows: they pass under its
    /// glass and are gone by the tabs. Not `bottomBand`: there iOS 26's own
    /// edge effect left rows readable between the composer and the tabs.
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

struct SimpleFootFade: View {
    let page: Color
    private static let lead: CGFloat = 30

    var body: some View {
        VStack(spacing: 0) {
            LinearGradient(stops: [
                .init(color: page.opacity(0), location: 0),
                .init(color: page.opacity(0.2), location: 0.34),
                .init(color: page.opacity(0.7), location: 0.6),
                .init(color: page.opacity(0.97), location: 0.85),
                .init(color: page, location: 1),
            ], startPoint: .top, endPoint: .bottom)
                .frame(height: 104)
            // To the screen's foot, however tall what is over it.
            page.frame(height: 1000)
        }
        .offset(y: -Self.lead)
        .allowsHitTesting(false)
        .accessibilityHidden(true)
    }
}
