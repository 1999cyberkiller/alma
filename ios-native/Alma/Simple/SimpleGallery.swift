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

/// The gallery as far as it has been read.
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
                Text(failure).font(.allo(.footnote)).foregroundStyle(SimplePalette.secondary)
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

/// The viewer over a page of gallery pictures, swiping through them all.
private struct SimpleLightbox: ViewModifier {
    @Bindable var lightbox: Lightbox
    let images: [GalleryImage]
    let space: Namespace.ID
    @AppEnvironment private var app

    func body(content: Content) -> some View {
        content
            .onChange(of: app.pairing?.id) { lightbox.item = nil }
            .fullScreenCover(item: $lightbox.item) { item in
                let names = Dictionary(images.map { ($0.url, ChatThread.displayTitle($0.threadTitle)) }) { first, _ in first }
                ImageLightboxView(item: item, dismiss: { lightbox.item = nil }, names: names, zoom: space).presentationBackground(.clear)
            }
    }
}

/// Every picture, small, three across.
struct SimplePicturesPage: View {
    @AppEnvironment private var app
    let nav: SimpleNav
    @State private var lightbox = Lightbox()
    @Namespace private var space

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
                                .zoomSource(image.url, in: space)
                        }
                        .buttonStyle(.pressable)
                        .contextMenu {
                            if !image.threadId.isEmpty {
                                Button { nav.openChat(image.threadId, app) } label: { Label { Text("Open Chat") } icon: { AstraIcon.message.image } }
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
        .simpleScrollEdges()
        .background(SimplePalette.page.ignoresSafeArea())
        .modifier(SimpleTitleBar(title: Text("All pictures")))
        .refreshable { await gallery.refresh(app) }
        .task(id: app.connectionGeneration) { await gallery.prepare(app) }
        .modifier(SimpleLightbox(lightbox: lightbox, images: gallery.images, space: space))
    }
}
