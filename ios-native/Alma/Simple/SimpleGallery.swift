import SwiftUI

/// A picture made or sent in a chat, as the computer's gallery lists it.
struct GalleryImage: Identifiable, Sendable, Equatable {
    let id: String
    let threadId: String
    let threadTitle: String
    let createdAt: Date?
    /// Its path on the computer's Alma.
    let url: String

    private static let folder = "/api/gallery/cache/"

    init?(_ json: JSONValue) {
        guard let id = json["id"]?.string, let url = json["url"]?.string, !url.isEmpty else { return nil }
        self.id = id
        threadId = json["threadId"]?.string ?? ""
        threadTitle = json["threadTitle"]?.string ?? ""
        createdAt = Date.fromISO(json["createdAt"]?.string)
        // Its host is whatever the request went through: only the path holds.
        self.url = url.range(of: Self.folder).map { String(url[$0.lowerBound...]) } ?? url
    }
}

extension AlmaAPI {
    /// One page of the gallery, newest first. A picture whose file is gone
    /// from the computer is left out of it, but not out of `count`.
    func galleryImages(offset: Int, limit: Int) async throws -> (images: [GalleryImage], count: Int, more: Bool) {
        let json = try check(await backend.get("/api/gallery/images?limit=\(limit)&offset=\(offset)")).json
        let rows = json?["images"]?.array ?? []
        return (rows.compactMap(GalleryImage.init), rows.count, json?["hasMore"]?.bool ?? false)
    }
}

/// The gallery as far as it has been read, shared by the page of what was
/// made and the page of all its pictures.
@MainActor @Observable
final class SimpleGallery {
    private(set) var images: [GalleryImage] = []
    private(set) var loaded = false
    private(set) var more = false
    private(set) var failure: String?
    private(set) var offset = 0
    @ObservationIgnored private var loading = false
    @ObservationIgnored private var generation: Int?
    @ObservationIgnored private var lastChatChange: Date?
    @ObservationIgnored private var request = 0
    @ObservationIgnored private var mac: String?
    private static let page = 60

    /// A return from the grid keeps the pages a reader already scrolled through.
    func prepare(_ app: AppModel) async {
        if !loaded || generation != app.connectionGeneration || mac != app.pairing?.id || lastChatChange != app.threads.first?.updatedAt {
            await refresh(app)
        }
    }

    func refresh(_ app: AppModel) async {
        if mac != app.pairing?.id {
            request += 1
            mac = app.pairing?.id
            images = []
            offset = 0
            loaded = false
            more = false
            failure = nil
            loading = false
        }
        await fetch(app, replacing: true)
    }

    func loadMore(_ app: AppModel) async {
        guard more, !loading, mac == app.pairing?.id else { return }
        await fetch(app, replacing: false)
    }

    /// Refresh supersedes an outstanding page. A late reply (including a
    /// failure) must never land in a different computer's gallery.
    private func fetch(_ app: AppModel, replacing: Bool) async {
        guard let api = app.api else { return }
        let asked = app.pairing?.id
        let connection = app.connectionGeneration
        let latestChat = app.threads.first?.updatedAt
        request += 1
        let ticket = request
        let start = replacing ? 0 : offset
        loading = true
        failure = nil
        defer { if ticket == request { loading = false } }
        do {
            let r = try await api.galleryImages(offset: start, limit: Self.page)
            guard ticket == request, connection == app.connectionGeneration, asked == app.pairing?.id, !Task.isCancelled else { return }
            var seen = replacing ? Set<String>() : Set(images.map(\.id))
            let fresh = r.images.filter { seen.insert($0.id).inserted }
            if replacing {
                if images != fresh { images = fresh }
            } else {
                images += fresh
            }
            offset = start + r.count
            more = r.more && r.count > 0
            if replacing { lastChatChange = latestChat }
            generation = connection
            loaded = true
        } catch {
            guard ticket == request, connection == app.connectionGeneration, asked == app.pairing?.id, !Task.isCancelled, !(error is CancellationError) else { return }
            failure = error.localizedDescription
        }
    }
}

/// Pagination follows the visible results. A search may have no hits on
/// the current page, so the last matching card cannot drive this.
private struct SimpleGalleryFoot: View {
    @AppEnvironment private var app
    let gallery: SimpleGallery

    var body: some View {
        if let failure = gallery.failure, app.status.isOnline {
            VStack(spacing: 8) {
                Text(failure).font(.footnote).foregroundStyle(SimplePalette.secondary)
                Button("Retry") { Task { await gallery.refresh(app) } }
            }
            .padding(.horizontal, SimpleMetrics.margin)
            .padding(.vertical, 20)
            .frame(maxWidth: .infinity)
        } else if gallery.more, app.status.isOnline {
            ProgressView()
                .frame(maxWidth: .infinity, minHeight: 64)
                .task(id: gallery.offset) { await gallery.loadMore(app) }
        }
    }
}

/// A picture of the gallery, filling the frame it is given.
struct SimplePicture: View {
    let url: String
    @AppEnvironment private var app
    @State private var image: UIImage?
    @State private var failed = false

    var body: some View {
        let shown = image ?? ImageCache.shared.cached(url, scope: app.api?.scope)
        Color.clear
            .overlay {
                if let shown {
                    Image(uiImage: shown).resizable().scaledToFill()
                } else if failed {
                    AstraGlyph(.image).foregroundStyle(SimplePalette.faint)
                }
            }
            .background(SimplePalette.pill)
            .clipped()
            .contentShape(Rectangle())
            .task(id: "\(url)|\(app.connectionGeneration)") {
                guard image == nil, let api = app.api else { return }
                switch await ImageCache.shared.load(url: url, api: api) {
                case .loaded(let i): (image, failed) = (i, false)
                case .retryable: break
                case .notFound, .permanent: failed = true
                }
            }
    }
}

/// What was made in the chats: a card that opens every picture, then the
/// latest ones, each as a card of its own.
struct SimpleArtifactsView: View {
    @AppEnvironment private var app
    let nav: SimpleNav
    @State private var query = ""
    @State private var lightbox = Lightbox()

    var body: some View {
        let gallery = nav.gallery
        let search = query.trimmingCharacters(in: .whitespacesAndNewlines)
        let shown = search.isEmpty ? gallery.images : gallery.images.filter { $0.threadTitle.localizedStandardContains(search) }
        SimpleTabPage(title: "Creations", prompt: "Search creations", nav: nav, query: $query, refresh: { await gallery.refresh(app) }) {
            if gallery.images.isEmpty {
                if gallery.failure == nil && !gallery.more { empty(gallery) }
            } else {
                if search.isEmpty {
                    SimplePicturesCard(images: gallery.images) { nav.path = [SimpleRoute.pictures] }
                        .padding(.top, 22)
                }
                if shown.isEmpty, !gallery.more, gallery.failure == nil { SimpleEmpty(title: "No results") }
                ForEach(shown) { image in
                    SimplePictureCard(image: image, open: { open(image, in: shown) }, chat: { nav.open(image.threadId) })
                        .padding(.top, 12)
                }
            }
            SimpleGalleryFoot(gallery: gallery)
        } more: {
            Menu {
                Button {
                    Haptics.selection()
                    nav.path = [SimpleRoute.pictures]
                } label: { Label { Text("All pictures") } icon: { AstraIcon.layoutGrid.image } }
                Button { Task { await gallery.refresh(app) } } label: { Label { Text("Refresh") } icon: { AstraIcon.refresh.image } }
            } label: {
                SimpleBarLabel("More", .ellipsis)
            }
        } foot: {
            SimpleComposerLook(hint: "Make a picture, a document or a design", write: { ask(.write) }, dictate: { ask(.dictate) }, speak: { ask(.speak) }) {
                SimplePlusButton(nav: nav) {
                    [
                        SimplePlusRow(title: "Camera", icon: .camera) { ask(.camera) },
                        SimplePlusRow(title: "Photos", icon: .image) { ask(.photos) },
                        SimplePlusRow(title: "Files", icon: .file) { ask(.files) },
                        SimplePlusRow(title: "Plugins", icon: .plug, startsGroup: true) { ask(.skills) },
                        SimplePlusRow(title: "More", icon: .ellipsis) { ask(.more) },
                    ]
                }
            }
        }
        .modifier(SimpleLightbox(lightbox: lightbox))
        .task(id: app.connectionGeneration) { await gallery.prepare(app) }
    }

    @ViewBuilder
    private func empty(_ gallery: SimpleGallery) -> some View {
        if gallery.loaded {
            SimpleEmpty(title: "Nothing here yet", detail: "Pictures made or sent in your chats are kept here.")
        } else if app.status.isOnline {
            ProgressView().frame(maxWidth: .infinity).padding(.top, 80)
        }
    }

    private func ask(_ what: ComposerAsk) {
        Haptics.impact(.light)
        nav.newChat(app, ask: what)
    }

    private func open(_ image: GalleryImage, in results: [GalleryImage]) {
        let generation = app.connectionGeneration
        Task {
            guard let picture = await ImageCache.shared.image(for: image.url, api: app.api), generation == app.connectionGeneration else { return }
            lightbox.gallery = { results.map(\.url) }
            lightbox.show(picture, url: image.url)
        }
    }
}

/// The viewer over a page of gallery pictures, swiping through them all.
private struct SimpleLightbox: ViewModifier {
    @Bindable var lightbox: Lightbox
    @AppEnvironment private var app

    func body(content: Content) -> some View {
        content
            .onChange(of: app.pairing?.id) { lightbox.item = nil }
            .fullScreenCover(item: $lightbox.item) { item in
                ImageLightboxView(item: item, dismiss: { lightbox.item = nil }).presentationBackground(.clear)
            }
    }
}

/// Every picture, behind a card with the last four fanned out on it.
private struct SimplePicturesCard: View {
    let images: [GalleryImage]
    let open: () -> Void

    var body: some View {
        Button {
            Haptics.selection()
            open()
        } label: {
            HStack(spacing: 0) {
                AstraGlyph(.layoutGrid, size: 23)
                Text("All pictures").font(.callout.weight(.medium)).padding(.leading, 9)
                Spacer(minLength: 8)
                HStack(spacing: -24) {
                    ForEach(Array(images.prefix(4).enumerated()), id: \.element.id) { i, image in
                        SimplePicture(url: image.url)
                            .frame(width: 56, height: 38)
                            .clipShape(RoundedRectangle(cornerRadius: 7, style: .continuous))
                            .shadow(color: .black.opacity(0.2), radius: 2.5, y: 1)
                            .rotationEffect(.degrees([-9, -3, 4, 10][i]))
                            .offset(y: [1, -1, 0, 2][i])
                    }
                }
                .accessibilityHidden(true)
                AstraGlyph(.chevronDown, size: 16, turn: .degrees(-90))
                    .foregroundStyle(SimplePalette.secondary)
                    .padding(.leading, 12)
            }
            .foregroundStyle(SimplePalette.ink)
            .padding(.leading, 16)
            .padding(.trailing, 13)
            .frame(height: 63.5)
            .background(SimplePalette.ground, in: RoundedRectangle(cornerRadius: SimpleMetrics.card, style: .continuous))
            .contentShape(RoundedRectangle(cornerRadius: SimpleMetrics.card, style: .continuous))
        }
        .buttonStyle(.pressable)
        .padding(.horizontal, SimpleMetrics.gutter)
        .accessibilityIdentifier("simpleAllPictures")
    }
}

/// One picture, lying on a grey ground like a sheet of paper, with the chat
/// it is from and when.
private struct SimplePictureCard: View {
    let image: GalleryImage
    let open: () -> Void
    let chat: () -> Void

    var body: some View {
        let edge = RoundedRectangle(cornerRadius: SimpleMetrics.card, style: .continuous)
        Button {
            Haptics.selection()
            open()
        } label: {
            VStack(alignment: .leading, spacing: 0) {
                SimplePalette.pill
                    .frame(height: 209)
                    .overlay(alignment: .top) {
                        SimplePicture(url: image.url)
                            .frame(height: 220)
                            .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                            .shadow(color: .black.opacity(0.14), radius: 10, y: 3)
                            .padding(.horizontal, 24)
                            .padding(.top, 40)
                    }
                    .clipShape(RoundedRectangle(cornerRadius: 20, style: .continuous))
                    .padding(8)
                Text(verbatim: ChatThread.displayTitle(image.threadTitle))
                    .font(.callout.weight(.medium))
                    .foregroundStyle(SimplePalette.ink)
                    .lineLimit(1)
                    .padding(.top, 8)
                    .padding(.leading, 24)
                    .padding(.trailing, image.threadId.isEmpty ? 24 : 72)
                Text(image.createdAt.map { SimpleTime.words($0) } ?? " ")
                    .font(.subheadline)
                    .foregroundStyle(SimplePalette.secondary)
                    .padding(.top, 3)
                    .padding(.leading, 24)
                    .padding(.trailing, image.threadId.isEmpty ? 24 : 72)
                    .padding(.bottom, 16.5)
            }
            .background(SimplePalette.card, in: edge)
            .overlay { edge.strokeBorder(SimplePalette.cardEdge, lineWidth: 0.7) }
            .contentShape(edge)
        }
        .buttonStyle(.pressable)
        .contentShape(.contextMenuPreview, edge)
        .contextMenu {
            if !image.threadId.isEmpty {
                Button(action: chat) { Label { Text("Open Chat") } icon: { AstraIcon.message.image } }
            }
        }
        .padding(.horizontal, SimpleMetrics.gutter)
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("simplePictureCard")
        .overlay(alignment: .bottomTrailing) {
            if !image.threadId.isEmpty {
                Button(action: chat) {
                    AstraGlyph(.message, size: 20)
                        .foregroundStyle(SimplePalette.secondary)
                        .frame(width: 44, height: 44)
                        .background(SimplePalette.pill, in: Circle())
                }
                .buttonStyle(.pressable)
                .accessibilityLabel("Open Chat")
                .accessibilityIdentifier("simplePictureChat")
                .padding(.trailing, SimpleMetrics.gutter + 16)
                .padding(.bottom, 15)
            }
        }
    }
}

/// Every picture, small, three across.
struct SimplePicturesPage: View {
    @AppEnvironment private var app
    let nav: SimpleNav
    @State private var lightbox = Lightbox()

    var body: some View {
        let gallery = nav.gallery
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 20) {
                SimplePageTitle(Text("All pictures"))
                LazyVGrid(columns: Array(repeating: GridItem(.flexible(), spacing: 6), count: 3), spacing: 6) {
                    ForEach(gallery.images) { image in
                        Button {
                            let generation = app.connectionGeneration
                            Task {
                                guard let picture = await ImageCache.shared.image(for: image.url, api: app.api), generation == app.connectionGeneration else { return }
                                lightbox.gallery = { gallery.images.map(\.url) }
                                lightbox.show(picture, url: image.url)
                            }
                        } label: {
                            SimplePicture(url: image.url)
                                .aspectRatio(1, contentMode: .fit)
                                .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
                        }
                        .buttonStyle(.pressable)
                        .contextMenu {
                            if !image.threadId.isEmpty {
                                Button { nav.open(image.threadId) } label: { Label { Text("Open Chat") } icon: { AstraIcon.message.image } }
                            }
                        }
                        .accessibilityLabel(Text(verbatim: ChatThread.displayTitle(image.threadTitle)))
                    }
                }
                .padding(.horizontal, SimpleMetrics.gutter)
                SimpleGalleryFoot(gallery: gallery)
            }
            .padding(.bottom, 24)
        }
        .softScrollEdges()
        .simpleTopFade()
        .background(SimplePalette.page.ignoresSafeArea())
        .barWithoutTitle(Text("All pictures"))
        .barYieldsToReading()
        .refreshable { await gallery.refresh(app) }
        .task(id: app.connectionGeneration) { await gallery.prepare(app) }
        .modifier(SimpleLightbox(lightbox: lightbox))
    }
}
