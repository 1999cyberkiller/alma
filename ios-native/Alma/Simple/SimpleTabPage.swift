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
        .simpleScrollEdges()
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
            .font(.allo(.title2, weight: .semibold))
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
            .font(.allo(.subheadline))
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
            Text(title).font(.allo(.body)).foregroundStyle(SimplePalette.ink)
            if let detail { Text(detail).font(.allo(.subheadline)).foregroundStyle(SimplePalette.secondary) }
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
            .font(.allo(.subheadline))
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
                .font(.allo(.body))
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
    var spinAngle: Double = 0
    let action: () -> Void
    @Namespace private var glassSpace

    var body: some View {
        Button {
            Haptics.selection()
            action()
        } label: {
            AstraGlyph(icon, turn: .degrees(spinAngle))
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

    /// Avoid a second, flat layer over the progressive material.
    @ViewBuilder func simpleBareEdges() -> some View {
        if #available(iOS 26, *) {
            scrollEdgeEffectHidden(true, for: .vertical)
        } else {
            self
        }
    }

    func simpleScrollEdges(page: Color = SimplePalette.page, bottom: Bool = false) -> some View {
        simpleBareEdges()
            .overlay(alignment: .top) { SimpleTopGlass(page: page) }
            .overlay(alignment: .bottom) {
                if bottom { Color.clear.frame(height: 0).simpleFootFade(page) }
            }
            .toolbarBackground(.hidden, for: .navigationBar)
    }
}

/// One radius and curve on every page. The veil reaches the page colour
/// under the tabs; the upper edge still lets the content show through.
private struct SimpleEdgeRamp: View {
    let page: Color
    let top: Bool
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency
    private static let ramp: CGFloat = 122
    // The bottom of the header is the anchor. Cover the status bar and
    // Dynamic Island even when the toolbar plus its inset exceeds the ramp.
    // Only the full-strength part grows; text below the buttons stays sharp.
    private var height: CGFloat { Self.ramp + (top ? 64 : 0) }

    private var stops: [Gradient.Stop] {
        let strength = reduceTransparency || !top ? 1.0 : 0.54
        let span = Self.ramp / height
        var result = (0...12).map { i in
            let t = CGFloat(i) / 12
            return Gradient.Stop(color: page.opacity(strength * Double(ProgressiveBlur.ease(t))), location: span * t)
        }
        if top { result.append(.init(color: page.opacity(strength), location: 1)) }
        return result
    }

    var body: some View {
        ZStack {
            if !reduceTransparency {
                ProgressiveBlur(radius: 6.5, ramp: Self.ramp, inverted: top)
            }
            LinearGradient(stops: stops, startPoint: top ? .bottom : .top, endPoint: top ? .top : .bottom)
        }
        .frame(height: height)
        .allowsHitTesting(false)
        .accessibilityHidden(true)
    }
}

struct SimpleTopGlass: View {
    var page: Color = SimplePalette.page

    var body: some View {
        Color.clear.frame(height: 0)
            .background(alignment: .bottom) {
                SimpleEdgeRamp(page: page, top: true).offset(y: 11)
            }
            .allowsHitTesting(false)
            .accessibilityHidden(true)
    }
}

struct SimpleFootFade: View {
    let page: Color

    var body: some View {
        VStack(spacing: 0) {
            SimpleEdgeRamp(page: page, top: false)
            page.frame(height: 1000)
        }
        .offset(y: -27)
        .allowsHitTesting(false)
        .accessibilityHidden(true)
    }
}
