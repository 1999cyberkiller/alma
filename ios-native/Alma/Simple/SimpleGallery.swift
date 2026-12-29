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

/// What was made in the chats: a card that opens every picture, then the
/// latest ones, each as a card of its own.
/// A real delivery, grouped by source chat. An upload is never a creation.
struct SimpleCreation: Identifiable, Sendable {
    let id: String
    let title: String
    let workspace: String?
    let resources: [EndResource]
    let date: Date

    init?(_ thread: ChatThread, messages: [ChatMessage]) {
        guard thread.raw["isIncognito"]?.bool != true else { return nil }
        let replies = messages.reversed().filter { $0.role == .assistant && !$0.isOptimistic && ($0.threadId.isEmpty || $0.threadId == thread.id) }
        var seen = Set<String>()
        resources = replies.flatMap(\.endResources).filter { seen.insert($0.id).inserted }
        let folder = thread.artifactWorkspaceId ?? (thread.enableArtifacts ? thread.workspaceId : nil)
        workspace = folder?.isEmpty == false ? folder : nil
        guard workspace != nil || !resources.isEmpty else { return nil }
        id = thread.id
        title = thread.displayTitle
        date = replies.first { !$0.endResources.isEmpty }?.createdAt ?? thread.updatedAt
    }

    func matches(_ search: String) -> Bool {
        search.isEmpty || title.localizedStandardContains(search) ||
            resources.contains { $0.name.localizedStandardContains(search) }
    }
}

/// Read the paired computer's conversation cache off the main thread.
/// Pulling more history is explicit, bounded and does not create chat models.
@MainActor @Observable
final class SimpleCreations {
    private(set) var items: [SimpleCreation] = []
    private(set) var loading = false
    private(set) var failure: String?
    private(set) var more = false
    private var fetched: [String: SimpleCreation] = [:]
    private var pending: [String] = []
    private var generation = 0
    private var mac: String?

    func refresh(_ app: AppModel) async {
        generation += 1
        let ticket = generation
        if mac != app.pairing?.id { items = []; fetched = [:]; mac = app.pairing?.id }
        loading = true
        failure = nil
        let threads = app.threads.filter { $0.raw["isIncognito"]?.bool != true }
        let cache = app.threadCache
        let live = Dictionary(threads.compactMap { t -> (String, [ChatMessage])? in
            guard let model = app.openThreadModel(t.id), !model.messages.isEmpty else { return nil }
            return (t.id, model.messages)
        }, uniquingKeysWith: { first, _ in first })
        let results = await Task.detached(priority: .utility) {
            let files = Set(cache.flatMap { try? FileManager.default.contentsOfDirectory(atPath: $0.dir.path) } ?? [])
            return threads.compactMap { t -> SimpleCreation? in
                let messages = live[t.id] ?? (files.contains(ThreadCache.threadFile(t.id)) ? cache?.conversation(t.id)?.messages : nil) ?? []
                return SimpleCreation(t, messages: messages)
            }
        }.value
        guard generation == ticket, mac == app.pairing?.id else { return }
        let known = Set(threads.map(\.id))
        fetched = fetched.filter { known.contains($0.key) && live[$0.key] == nil }
        let combined = Dictionary(results.map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
            .merging(fetched) { a, b in a.date >= b.date ? a : b }
        items = combined.values.sorted { $0.date > $1.date }
        pending = threads.sorted { $0.updatedAt > $1.updatedAt }.map(\.id)
        more = !pending.isEmpty
        loading = false
    }

    func loadMore(_ app: AppModel) async {
        guard !loading, let api = app.api, mac == app.pairing?.id else { return }
        let ticket = generation
        loading = true
        failure = nil
        defer { if generation == ticket { loading = false; more = !pending.isEmpty } }
        for id in pending.prefix(8) {
            do {
                let page = try await api.threadPage(id, tail: ThreadCache.messageLimit)
                guard ticket == generation, mac == app.pairing?.id, !Task.isCancelled else { return }
                pending.removeFirst()
                fetched[id] = nil
                items.removeAll { $0.id == id }
                if let item = SimpleCreation(page.thread, messages: page.messages) {
                    fetched[id] = item
                    items.append(item)
                    items.sort { $0.date > $1.date }
                }
            } catch {
                guard ticket == generation, mac == app.pairing?.id, !Task.isCancelled else { return }
                failure = error.localizedDescription
                return
            }
        }
    }
}

struct SimpleArtifactsView: View {
    @AppEnvironment private var app
    let nav: SimpleNav
    @State private var query = ""
    @State private var folder: SimpleCreation?
    @State private var lightbox = Lightbox()

    var body: some View {
        let gallery = nav.gallery
        let library = nav.creations
        let search = query.trimmingCharacters(in: .whitespacesAndNewlines)
        let shown = library.items.filter { $0.matches(search) }
        let images = gallery.images.filter { image in
            search.isEmpty || image.threadTitle.localizedStandardContains(search)
        }
        SimpleTabPage(title: "Creations", prompt: "Search creations", nav: nav, query: $query, refresh: {
            await gallery.refresh(app)
            await library.refresh(app)
        }) {
            if shown.isEmpty, !library.loading, images.isEmpty, gallery.loaded, !gallery.more, gallery.failure == nil {
                if search.isEmpty { SimpleEmpty(title: "Nothing here yet") }
                else { SimpleEmpty(title: "No results") }
            }
            ForEach(shown) { item in
                VStack(alignment: .leading, spacing: 12) {
                    Button { nav.openChat(item.id, app) } label: {
                        HStack {
                            Text(verbatim: item.title).font(.allo(.headline)).lineLimit(2).multilineTextAlignment(.leading)
                            Spacer()
                            AstraGlyph(.chevronDown, size: 16, turn: .degrees(-90))
                        }
                        .foregroundStyle(SimplePalette.ink)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    if item.workspace != nil {
                        Button { folder = item } label: { SimpleBarLabel("Files", .folder) }
                    }
                    EndResourceCards(resources: item.resources)
                }
                .padding(16)
                .background(SimplePalette.ground, in: RoundedRectangle(cornerRadius: SimpleMetrics.card))
                .padding(.horizontal, SimpleMetrics.gutter)
                .padding(.top, 12)
                .accessibilityIdentifier("creation.\(item.id)")
            }
            if let failure = library.failure { SimpleEmpty(title: "Couldn't load", detail: "\(failure)") }
            if library.loading { ProgressView().frame(maxWidth: .infinity).padding(.top, 24) }
            else if library.more, app.status.isOnline {
                Button("Load More") { Task { await library.loadMore(app) } }
                    .padding(.horizontal, SimpleMetrics.gutter).padding(.top, 24)
            }
            if search.isEmpty, !gallery.images.isEmpty {
                SimplePicturesCard(images: gallery.images) { nav.path = [SimpleRoute.pictures] }
                    .padding(.top, 22)
            }
            ForEach(images) { image in
                SimplePictureCard(image: image, open: { open(image, in: images) }, chat: { nav.openChat(image.threadId, app) })
                    .padding(.top, 12)
            }
            SimpleGalleryFoot(gallery: gallery)
        } more: {
            Menu {
                Button {
                    Haptics.selection()
                    nav.path = [SimpleRoute.pictures]
                } label: { Label { Text("All pictures") } icon: { AstraIcon.layoutGrid.image } }
                Button { Task { await gallery.refresh(app); await library.refresh(app) } } label: { Label { Text("Refresh") } icon: { AstraIcon.refresh.image } }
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
        .environment(lightbox)
        .modifier(SimpleLightbox(lightbox: lightbox))
        .task(id: app.connectionGeneration) { await gallery.prepare(app) }
        .task(id: app.connectionGeneration) { await library.refresh(app) }
        .onChange(of: app.threadsLoaded) { _, ready in
            if ready { Task { await library.refresh(app) } }
        }
        .sheet(item: $folder) { item in
            CreationFolder(item: item, app: app)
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

private struct CreationFolder: View {
    @State private var model: WorkspaceModel
    @State private var tab: WorkspaceSheet.Tab = .files

    init(item: SimpleCreation, app: AppModel) {
        let ws = WorkspaceModel(threadId: item.id, app: app)
        ws.bind(workspaceId: item.workspace)
        _model = State(initialValue: ws)
    }

    var body: some View { WorkspaceSheet(ws: model, tab: $tab) }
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
                Text("All pictures").font(.allo(.callout, weight: .medium)).padding(.leading, 9)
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
                    .font(.allo(.callout, weight: .medium))
                    .foregroundStyle(SimplePalette.ink)
                    .lineLimit(1)
                    .padding(.top, 8)
                    .padding(.leading, 24)
                    .padding(.trailing, image.threadId.isEmpty ? 24 : 72)
                Text(image.createdAt.map { SimpleTime.words($0) } ?? " ")
                    .font(.allo(.subheadline))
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
        .barWithoutTitle(Text("All pictures"))
        .barYieldsToReading()
        .refreshable { await gallery.refresh(app) }
        .task(id: app.connectionGeneration) { await gallery.prepare(app) }
        .modifier(SimpleLightbox(lightbox: lightbox))
    }
}
