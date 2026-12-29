import PDFKit
import SwiftUI
import WebKit

/// Something a chat made that can be used by itself: a document, slides, a
/// sheet, a page, an app. Never a picture, nor what the reader sent.
struct SimpleWork: Identifiable, Sendable, Equatable {
    let file: EndResource
    let chat: String
    let chatTitle: String
    let date: Date

    var id: String { "\(chat)\n\(file.id)" }
    var sort: FileKind.Sort { file.kind == .website ? .page : FileKind.sort(file.file) }

    /// Newest first; one handed over again counts as the later one.
    static func of(_ thread: ChatThread, messages: [ChatMessage]) -> [SimpleWork] {
        guard thread.raw["isIncognito"]?.bool != true else { return [] }
        var seen = Set<String>()
        return messages.reversed().flatMap { m -> [SimpleWork] in
            guard m.role == .assistant, !m.isOptimistic, m.threadId.isEmpty || m.threadId == thread.id else { return [] }
            return (m.endResources + m.parts.filter { $0.kind == .file }.map(EndResource.init)).compactMap { file in
                guard file.kind == .file ? AlmaAPI.backendImagePath(for: file.target) != nil : file.webURL != nil, !file.isImage else { return nil }
                let work = SimpleWork(file: file, chat: thread.id, chatTitle: thread.displayTitle, date: m.createdAt)
                // Source and settings files are steps on the way to a work.
                guard ![.image, .code, .data].contains(work.sort), seen.insert(file.id).inserted else { return nil }
                return work
            }
        }
    }

    func matches(_ search: String) -> Bool {
        search.isEmpty || chatTitle.localizedStandardContains(search) || file.name.localizedStandardContains(search)
    }
}

/// The works of the chats, read off the main thread from the copies the phone
/// keeps; the chats it has none of, or an old one, are asked for as the
/// reader comes to the end of the list.
@MainActor @Observable
final class SimpleWorks {
    private(set) var items: [SimpleWork] = []
    private(set) var loading = false
    private(set) var failure: String?
    /// Chats still to ask for, and how many have been.
    private(set) var pending: [String] = []
    private(set) var asked = 0
    /// Counts what is done loading, for the end of the list to go on from.
    private(set) var round = 0
    /// What a chat answered, as of its last change.
    @ObservationIgnored private var fetched: [String: (at: Date, works: [SimpleWork])] = [:]
    @ObservationIgnored private var generation = 0
    @ObservationIgnored private var mac: String?

    func refresh(_ app: AppModel) async {
        generation += 1
        let ticket = generation
        if mac != app.pairing?.id { items = []; fetched = [:]; mac = app.pairing?.id }
        loading = true
        failure = nil
        let threads = app.threads.filter { $0.raw["isIncognito"]?.bool != true }.sorted { $0.updatedAt > $1.updatedAt }
        let cache = app.threadCache
        let live = Dictionary(threads.compactMap { t -> (String, [ChatMessage])? in
            guard let model = app.openThreadModel(t.id), !model.messages.isEmpty else { return nil }
            return (t.id, model.messages)
        }, uniquingKeysWith: { first, _ in first })
        let known = fetched
        let (kept, old) = await Task.detached(priority: .utility) {
            let files = Set(cache.flatMap { try? FileManager.default.contentsOfDirectory(atPath: $0.dir.path) } ?? [])
            var kept: [String: [SimpleWork]] = [:], old: [String] = []
            for t in threads {
                if live[t.id] == nil, let got = known[t.id], got.at == t.updatedAt {
                    kept[t.id] = got.works
                    continue
                }
                let copy = live[t.id] == nil && files.contains(ThreadCache.threadFile(t.id)) ? cache?.conversation(t.id) : nil
                kept[t.id] = SimpleWork.of(t, messages: live[t.id] ?? copy?.messages ?? [])
                if live[t.id] == nil, copy.map({ $0.thread.updatedAt < t.updatedAt }) ?? true { old.append(t.id) }
            }
            return (kept, old)
        }.value
        guard generation == ticket, mac == app.pairing?.id else { return }
        items = kept.values.flatMap { $0 }.sorted { $0.date > $1.date }
        pending = old
        asked = 0
        loading = false
        round += 1
    }

    func loadMore(_ app: AppModel) async {
        guard !loading, let api = app.api, mac == app.pairing?.id else { return }
        let ticket = generation
        loading = true
        failure = nil
        defer { if generation == ticket { loading = false; round += 1 } }
        for id in pending.prefix(8) {
            do {
                let page = try await api.threadPage(id, tail: ThreadCache.messageLimit)
                guard ticket == generation, mac == app.pairing?.id, !Task.isCancelled else { return }
                pending.removeAll { $0 == id }
                asked += 1
                let works = SimpleWork.of(page.thread, messages: page.messages)
                fetched[id] = (page.thread.updatedAt, works)
                if works != items.filter({ $0.chat == id }) {
                    items = (items.filter { $0.chat != id } + works).sorted { $0.date > $1.date }
                }
            } catch {
                guard ticket == generation, mac == app.pairing?.id, !Task.isCancelled else { return }
                failure = error.localizedDescription
                return
            }
        }
    }
}

struct SimpleWorksView: View {
    private enum Order: String { case latest, name }

    @AppEnvironment private var app
    let nav: SimpleNav
    @State private var query = ""
    @AppStorage("simpleWorksList") private var list = false
    @AppStorage("simpleWorksOrder") private var order = Order.latest
    @State private var only: FileKind.Sort?
    /// Chats asked for without a tap.
    private static let reach = 40

    var body: some View {
        let library = nav.works
        let search = query.trimmingCharacters(in: .whitespacesAndNewlines)
        let found = library.items.filter { $0.matches(search) && (only == nil || $0.sort == only) }
        let shown = order == .latest ? found : found.sorted { $0.file.name.localizedStandardCompare($1.file.name) == .orderedAscending }
        let more = !library.pending.isEmpty && app.status.isOnline
        SimpleTabPage(title: "Creations", prompt: "Search creations", nav: nav, query: $query, refresh: { await library.refresh(app) }) {
            ForEach(shown) { work in
                SimpleWorkCard(work: work, row: list) { nav.openChat(work.chat, app) }
                    .padding(.top, list ? 8 : 12)
            }
            if let failure = library.failure {
                SimpleEmpty(title: "Couldn't load", detail: "\(failure)")
            } else if library.loading || more && library.asked < Self.reach {
                ProgressView()
                    .frame(maxWidth: .infinity, minHeight: 64)
                    .task(id: library.round) { if more { await library.loadMore(app) } }
            } else if shown.isEmpty {
                if search.isEmpty, only == nil {
                    SimpleEmpty(title: "Nothing here yet", detail: "Documents, slides, sheets and pages made in your chats show here.")
                } else {
                    SimpleEmpty(title: "No results")
                }
            }
            if more, !library.loading, library.asked >= Self.reach {
                Button("Load More") { Task { await library.loadMore(app) } }
                    .foregroundStyle(SimplePalette.secondary)
                    .frame(maxWidth: .infinity, minHeight: 64)
            }
        } more: {
            Menu {
                Picker("View", selection: $list) {
                    Label { Text("Grid") } icon: { AstraIcon.layoutGrid.image }.tag(false)
                    Label { Text("List") } icon: { AstraIcon.menu.image }.tag(true)
                }
                .pickerStyle(.inline)
                .labelsHidden()
                Picker(selection: $only) {
                    Text("All").tag(FileKind.Sort?.none)
                    ForEach([FileKind.Sort.document, .slides, .sheet, .page, .video, .audio, .other], id: \.self) { sort in
                        Label { Text(verbatim: sort.word) } icon: { sort.icon.image }.tag(FileKind.Sort?.some(sort))
                    }
                } label: { Label { Text("Filter") } icon: { AstraIcon.filter.image } }
                    .pickerStyle(.menu)
                Picker(selection: $order) {
                    Text("Latest").tag(Order.latest)
                    Text("Name").tag(Order.name)
                } label: { Label { Text("Sort by") } icon: { AstraIcon.sliders.image } }
                    .pickerStyle(.menu)
                Divider()
                Button {
                    Haptics.selection()
                    nav.path = [SimpleRoute.pictures]
                } label: { Label { Text("All pictures") } icon: { AstraIcon.image.image } }
            } label: {
                SimpleBarLabel("More", .ellipsis)
            }
            .accessibilityIdentifier("simpleWorksMenu")
        } foot: {
            SimpleComposerLook(hint: "Make a document, slides or a design", write: { ask(.write) }, dictate: { ask(.dictate) }, speak: { ask(.speak) }) {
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
        // Read again at each visit: a chat may have made something since.
        .task(id: "\(app.connectionGeneration)|\(app.threadsLoaded)|\(nav.tab == .artifacts)") {
            if nav.tab == .artifacts || library.items.isEmpty { await library.refresh(app) }
        }
    }

    private func ask(_ what: ComposerAsk) {
        Haptics.impact(.light)
        nav.newChat(app, ask: what)
    }
}

/// A work, its first page lying on a grey ground like a sheet of paper; in
/// the list, the card every file has. A tap opens it, a long press its chat.
private struct SimpleWorkCard: View {
    let work: SimpleWork
    let row: Bool
    let chat: () -> Void

    var body: some View {
        let edge = RoundedRectangle(cornerRadius: SimpleMetrics.card, style: .continuous)
        Group {
            if let page = work.file.webURL {
                Link(destination: page) { look(false) }.buttonStyle(.pressable)
            } else {
                SentFileButton(name: work.file.file, route: work.file.target) { look($0) }
            }
        }
        .contentShape(.contextMenuPreview, edge)
        .contextMenu {
            Button(action: chat) { Label { Text("Open Chat") } icon: { AstraIcon.message.image } }
        }
        .padding(.horizontal, SimpleMetrics.gutter)
        .accessibilityAction(named: "Open Chat", chat)
        .accessibilityIdentifier("simpleWork")
    }

    @ViewBuilder private func look(_ loading: Bool) -> some View {
        let edge = RoundedRectangle(cornerRadius: SimpleMetrics.card, style: .continuous)
        let facts = "\(work.sort.word) · \(SimpleTime.words(work.date))"
        if row {
            FileCard(file: work.file.file, title: work.file.title, icon: work.sort.icon, detail: facts, loading: loading)
        } else {
            VStack(alignment: .leading, spacing: 0) {
                SimplePalette.pill
                    .frame(height: 209)
                    .overlay(alignment: .top) {
                        SimpleWorkSheet(work: work, loading: loading)
                            .frame(height: 220)
                            .padding(.horizontal, 24)
                            .padding(.top, 40)
                    }
                    .clipShape(RoundedRectangle(cornerRadius: 20, style: .continuous))
                    .padding(8)
                Text(verbatim: FileCard.name(work.file.name))
                    .font(.allo(.callout, weight: .medium))
                    .foregroundStyle(SimplePalette.ink)
                    .lineLimit(1)
                    .padding(.top, 8)
                    .padding(.horizontal, 24)
                Text(verbatim: facts)
                    .font(.allo(.subheadline))
                    .foregroundStyle(SimplePalette.secondary)
                    .padding(.top, 3)
                    .padding(.horizontal, 24)
                    .padding(.bottom, 16.5)
            }
            .background(SimplePalette.card, in: edge)
            .overlay { edge.strokeBorder(SimplePalette.cardEdge, lineWidth: 0.7) }
            .contentShape(edge)
        }
    }
}

/// The top of a work's first page, or its icon on an empty one.
private struct SimpleWorkSheet: View {
    let work: SimpleWork
    let loading: Bool
    @AppEnvironment private var app
    @State private var page: UIImage?
    @State private var asked = false

    var body: some View {
        let edge = UnevenRoundedRectangle(topLeadingRadius: 10, topTrailingRadius: 10, style: .continuous)
        SimplePalette.sheetOfPaper
            .overlay(alignment: .top) {
                if let page {
                    Image(uiImage: page).resizable().scaledToFill().transition(.opacity)
                }
            }
            .overlay {
                if loading {
                    Spinner(size: .small)
                } else if page == nil, asked || !FirstPage.draws(work.sort) {
                    AstraGlyph(work.sort.icon, size: 34).foregroundStyle(SimplePalette.faint).padding(.bottom, 51)
                }
            }
            .clipShape(edge)
            .shadow(color: .black.opacity(0.12), radius: 10, y: 3)
            .task(id: "\(work.id)|\(app.connectionGeneration)") {
                guard page == nil, work.file.kind == .file, FirstPage.draws(work.sort), let api = app.api else { asked = true; return }
                let made = await FirstPage.of(work.file, api)
                withAnimation(.easeOut(duration: 0.2)) { page = made; asked = true }
            }
    }
}

/// The top of a file's first page, drawn on the phone from the file itself,
/// if it is small enough to bring over for that, and kept for the next visit.
@MainActor
enum FirstPage {
    private static let size = CGSize(width: 390, height: 260)
    private static let limit: Int64 = 6_000_000
    private static let made: NSCache<NSString, UIImage> = { let c = NSCache<NSString, UIImage>(); c.countLimit = 60; return c }()
    private static var last: Task<UIImage?, Never>?

    static func draws(_ sort: FileKind.Sort) -> Bool { [.document, .sheet, .slides, .page].contains(sort) }

    static func of(_ file: EndResource, _ api: AlmaAPI) async -> UIImage? {
        guard let bytes = await FileSize.ask(file.target, api), bytes <= limit else { return nil }
        // A file written again has another size.
        let key = DiskCache.key(api.scope ?? "", file.target, "\(bytes)", "first page")
        if let hit = made.object(forKey: key as NSString) { return hit }
        let disk = api.disk
        var page = await Task.detached { disk?.data(for: key).flatMap(UIImage.init(data:))?.preparingForDisplay() }.value
        if page == nil, let data = try? await api.imageData(url: file.target), let new = await draw(data, name: file.file) {
            page = new
            Task.detached(priority: .utility) {
                if let jpeg = new.jpegData(compressionQuality: 0.85) { disk?.store(jpeg, for: key) }
            }
        }
        if let page { made.setObject(page, forKey: key as NSString) }
        return page
    }

    private static func draw(_ data: Data, name: String) async -> UIImage? {
        let ext = (name as NSString).pathExtension.lowercased()
        switch FileKind.sort(name) {
        case .document where ext == "pdf":
            guard let page = PDFDocument(data: data)?.page(at: 0) else { return nil }
            let box = page.bounds(for: .cropBox)
            return page.thumbnail(of: CGSize(width: size.width * 2, height: size.width * 2 * box.height / max(1, box.width)), for: .cropBox)
        case .page, .slides, .document, .sheet:
            // One page at a time: each is a WebKit of its own.
            let before = last
            let task = Task { () -> UIImage? in
                _ = await before?.value
                if let page = html(data, name: name) { return await web(Data(page.utf8), name: "page.html") }
                return await web(data, name: name)
            }
            last = task
            return await task.value
        default:
            return nil
        }
    }

    /// A page made of what is only words: Markdown, plain text, the rows of a table.
    private static func html(_ data: Data, name: String) -> String? {
        let ext = (name as NSString).pathExtension.lowercased()
        let text = String(decoding: data.prefix(4000), as: UTF8.self)
        func plain(_ s: String) -> String { s.replacingOccurrences(of: "&", with: "&amp;").replacingOccurrences(of: "<", with: "&lt;") }
        let body: String
        switch ext {
        case "csv", "tsv":
            let comma: Character = ext == "csv" ? "," : "\t", quotes = CharacterSet(charactersIn: "\" ")
            var rows = ""
            for row in text.split(whereSeparator: \.isNewline).prefix(12) {
                rows += "<tr>"
                for cell in row.split(separator: comma, omittingEmptySubsequences: false) { rows += "<td>" + plain(cell.trimmingCharacters(in: quotes)) }
            }
            body = "<table>" + rows + "</table>"
        case "txt":
            body = "<pre>" + plain(text)
        case _ where FileKind.isMarkdown(name):
            body = MarkdownCache.html(text)
        default:
            return nil
        }
        return """
        <!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width"><style>
        body { font: 15px/1.5 -apple-system; color: #333; margin: 28px } h1 { font-size: 22px } h2, h3 { font-size: 17px }
        pre { font: inherit; white-space: pre-wrap; margin: 0 } table { width: 100%; border-collapse: collapse }
        td { padding: 7px 12px 7px 0; border-bottom: 1px solid #ddd } tr:first-child td { font-weight: 600 }
        </style>\(body)
        """
    }

    /// WebKit draws pages, and Office's and iWork's documents too.
    private static func web(_ data: Data, name: String) async -> UIImage? {
        let source = SentFileSource(name: name, data: data)
        guard let file = try? source.copy() else { return nil }
        defer { try? FileManager.default.removeItem(at: file.deletingLastPathComponent()) }
        let setup = WKWebViewConfiguration()
        setup.websiteDataStore = .nonPersistent()
        let view = WKWebView(frame: CGRect(origin: .zero, size: size), configuration: setup)
        view.overrideUserInterfaceStyle = .light
        view.loadFileURL(file, allowingReadAccessTo: file.deletingLastPathComponent())
        for _ in 0..<40 where view.isLoading { try? await Task.sleep(for: .milliseconds(100)) }
        let shot = WKSnapshotConfiguration()
        switch FileKind.sort(name) {
        // As wide as its columns, not as a desk's screen.
        case .sheet:
            view.evaluateJavaScript("""
            const w = Math.max(0, ...[...document.querySelectorAll('table')].map(t => t.offsetWidth)), m = document.createElement('meta')
            if (w) { m.name = 'viewport'; m.content = 'width=' + Math.min(980, Math.max(240, w + 8)); document.head.append(m) }
            """, completionHandler: nil)
        // Without the desk round the first slide.
        case .slides: shot.rect = CGRect(origin: .zero, size: size).insetBy(dx: 2, dy: 5)
        default: break
        }
        // What the page draws once it is there.
        try? await Task.sleep(for: .milliseconds(300))
        return try? await view.takeSnapshot(configuration: shot)
    }
}
