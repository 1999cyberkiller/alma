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
    @ObservationIgnored private var offset = 0
    @ObservationIgnored private var loading = false
    /// The computer they are from.
    @ObservationIgnored private var mac: String?
    private static let page = 60

    func refresh(_ app: AppModel) async {
        guard let api = app.api, !loading else { return }
        loading = true
        defer { loading = false }
        let asked = app.pairing?.id
        if asked != mac {
            images = []
            loaded = false
            mac = asked
        }
        do {
            let r = try await api.galleryImages(offset: 0, limit: Self.page)
            guard app.pairing?.id == asked else { return }
            if images != r.images { images = r.images }
            offset = r.count
            more = r.more
            loaded = true
            failure = nil
        } catch is CancellationError {
        } catch {
            failure = error.localizedDescription
        }
    }

    func loadMore(_ app: AppModel) async {
        guard more, !loading, let api = app.api, app.pairing?.id == mac else { return }
        loading = true
        defer { loading = false }
        let asked = mac
        guard let r = try? await api.galleryImages(offset: offset, limit: Self.page), app.pairing?.id == asked else { return }
        let had = Set(images.map(\.id))
        images += r.images.filter { !had.contains($0.id) }
        offset += r.count
        more = r.more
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
        let search = query.trimmingCharacters(in: .whitespaces)
        let shown = search.isEmpty ? gallery.images : gallery.images.filter { $0.threadTitle.localizedCaseInsensitiveContains(search) }
        SimpleTabPage(title: "Creations", nav: nav, query: $query, refresh: { await gallery.refresh(app) }) {
            if gallery.images.isEmpty {
                empty(gallery)
            } else {
                if search.isEmpty {
                    SimplePicturesCard(images: gallery.images) { nav.path = [SimpleRoute.pictures] }
                        .padding(.top, 22)
                }
                if shown.isEmpty { SimpleEmpty(title: "No results") }
                ForEach(shown) { image in
                    SimplePictureCard(image: image, open: { open(image) }, chat: { nav.open(image.threadId) })
                        .padding(.top, 12)
                        .onAppear { if image.id == gallery.images.last?.id { Task { await gallery.loadMore(app) } } }
                }
            }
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
        .modifier(SimpleLightbox(lightbox: lightbox, gallery: gallery))
        .task(id: app.connectionGeneration) { await gallery.refresh(app) }
        .onAppear { Task { await gallery.refresh(app) } }
    }

    @ViewBuilder
    private func empty(_ gallery: SimpleGallery) -> some View {
        if gallery.loaded {
            SimpleEmpty(title: "Nothing here yet", detail: "Pictures made or sent in your chats are kept here.")
        } else if let failure = gallery.failure, app.status.isOnline {
            SimpleEmpty(title: "Couldn't load", detail: "\(failure)")
        } else if app.status.isOnline {
            ProgressView().frame(maxWidth: .infinity).padding(.top, 80)
        }
    }

    private func ask(_ what: ComposerAsk) {
        Haptics.impact(.light)
        nav.newChat(app, ask: what)
    }

    private func open(_ image: GalleryImage) {
        Task {
            guard let picture = await ImageCache.shared.image(for: image.url, api: app.api) else { return }
            lightbox.show(picture, url: image.url)
        }
    }
}

/// The viewer over a page of gallery pictures, swiping through them all.
private struct SimpleLightbox: ViewModifier {
    @Bindable var lightbox: Lightbox
    let gallery: SimpleGallery

    func body(content: Content) -> some View {
        content
            .onAppear { lightbox.gallery = { gallery.images.map(\.url) } }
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
                    .padding(.horizontal, 24)
                Text(image.createdAt.map { SimpleTime.words($0) } ?? " ")
                    .font(.subheadline)
                    .foregroundStyle(SimplePalette.secondary)
                    .padding(.top, 3)
                    .padding(.horizontal, 24)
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
            VStack(alignment: .leading, spacing: 20) {
                SimplePageTitle(Text("All pictures"))
                LazyVGrid(columns: Array(repeating: GridItem(.flexible(), spacing: 6), count: 3), spacing: 6) {
                    ForEach(gallery.images) { image in
                        Button {
                            Task {
                                guard let picture = await ImageCache.shared.image(for: image.url, api: app.api) else { return }
                                lightbox.show(picture, url: image.url)
                            }
                        } label: {
                            SimplePicture(url: image.url)
                                .aspectRatio(1, contentMode: .fit)
                                .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
                        }
                        .buttonStyle(.pressable)
                        .contextMenu {
                            Button { nav.open(image.threadId) } label: { Label { Text("Open Chat") } icon: { AstraIcon.message.image } }
                        }
                        .accessibilityLabel(Text(verbatim: ChatThread.displayTitle(image.threadTitle)))
                        .onAppear { if image.id == gallery.images.last?.id { Task { await gallery.loadMore(app) } } }
                    }
                }
                .padding(.horizontal, SimpleMetrics.gutter)
            }
            .padding(.bottom, 24)
        }
        .softScrollEdges()
        .simpleTopFade()
        .background(SimplePalette.page.ignoresSafeArea())
        .barWithoutTitle(Text("All pictures"))
        .barYieldsToReading()
        .refreshable { await gallery.refresh(app) }
        .task { if !gallery.loaded { await gallery.refresh(app) } }
        .modifier(SimpleLightbox(lightbox: lightbox, gallery: gallery))
    }
}
