import SwiftUI
import UIKit

// How a file shows, wherever a conversation has one: a picture or a video is
// a square tile, two across; anything else, whatever its kind, is the same
// grey card with its icon, its name, and its kind, ending and size.

extension FileKind {
    /// A file's kind as its card says it.
    enum Sort: String, CaseIterable, Sendable {
        case document, sheet, slides, page, audio, video, image, code, data, other

        var icon: AstraIcon {
            switch self {
            case .document: .scrollText
            case .sheet: .layoutGrid
            case .slides: .monitor
            case .page: .globe
            case .audio: .volume
            case .video: .play
            case .image: .image
            case .code: .codeXml
            case .data: .chartBar
            case .other: .file
            }
        }

        var tint: Color? {
            switch self {
            case .document: Theme.dyn(0x245da9, 0x89b9ff)
            case .sheet: Theme.dyn(0x23774c, 0x77c99e)
            case .slides: Theme.dyn(0xb34c26, 0xffab85)
            default: nil
            }
        }

        var word: String {
            switch self {
            case .document: String(localized: "Document")
            case .sheet: String(localized: "Spreadsheet")
            case .slides: String(localized: "Slides")
            case .page: String(localized: "Web page")
            case .audio: String(localized: "Audio")
            case .video: String(localized: "Video")
            case .image: String(localized: "Image")
            case .code: String(localized: "Code")
            case .data: String(localized: "Data")
            case .other: String(localized: "File")
            }
        }
    }

    static func sort(_ name: String) -> Sort {
        let ext = (name as NSString).pathExtension.lowercased()
        switch ext {
        case "pdf", "doc", "docx", "rtf", "pages", "epub", "md", "markdown", "mdx", "txt": return .document
        case "xls", "xlsx", "numbers", "csv", "tsv": return .sheet
        case "ppt", "pptx", "key": return .slides
        case "html", "htm": return .page
        case "mp3", "m4a", "wav", "aac", "aif", "aiff", "caf", "flac", "ogg", "opus": return .audio
        case "mp4", "m4v", "mov", "webm", "mkv", "avi": return .video
        case "svg": return .image
        case "css", "scss", "less": return .code
        default:
            if imageExtensions.contains(ext) { return .image }
            if codeExtensions.contains(ext) { return .code }
            return dataExtensions.contains(ext) ? .data : .other
        }
    }
}

/// How large a file on the computer is. Asked once, and only for its
/// headers: the file itself comes over when it is opened.
@MainActor
enum FileSize {
    private static var known: [String: Int64] = [:]

    static func seen(_ url: String, _ api: AlmaAPI?) -> Int64? { known[key(url, api)] }

    static func ask(_ url: String, _ api: AlmaAPI?) async -> Int64? {
        if let size = seen(url, api) { return size }
        guard let api, let path = AlmaAPI.backendImagePath(for: url),
              let r = try? await api.backend.request("HEAD", path, headers: [:], body: nil), r.isOK,
              let size = r.headers.first(where: { $0.key.lowercased() == "content-length" }).flatMap({ Int64($0.value) }), size > 0
        else { return nil }
        known[key(url, api)] = size
        return size
    }

    private static func key(_ url: String, _ api: AlmaAPI?) -> String { "\(api?.scope ?? "")\n\(url)" }
}

/// "PDF · 2.4 MB", after the kind where there is room for it.
private struct FileFacts: View {
    let file: String
    let url: String?
    var kind = true
    @Environment(AppModel.self) private var app: AppModel?
    @Environment(\.herdrComputer) private var computer
    @State private var size: (key: String, bytes: Int64)?

    var body: some View {
        let api = app?.api(on: computer), ext = (file as NSString).pathExtension.uppercased()
        let key = "\(api?.scope ?? "")\n\(url ?? "")"
        let bytes = size?.key == key ? size?.bytes : url.flatMap { FileSize.seen($0, api) }
        Text(verbatim: [kind ? FileKind.sort(file).word : "", ext, bytes.map { ByteCountFormatter.string(fromByteCount: $0, countStyle: .file) } ?? ""]
            .filter { !$0.isEmpty }.joined(separator: " · "))
            .lineLimit(1)
            .task(id: "\(key)|\(api != nil)") {
                if let url, let bytes = await FileSize.ask(url, api), !Task.isCancelled { size = (key, bytes) }
            }
    }
}

/// Read the thread only while the sheet is visible. The main toolbar
/// observes the cached presence flag, never the streaming message array.
struct ChatFilesSheet: View {
    let model: ThreadModel
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            ScrollView {
                LazyVStack(spacing: 0) {
                    ForEach(ChatMessage.chatFiles(model.messages)) { file in
                        SentFileButton(name: file.file, route: file.target) { loading in
                            HStack(spacing: 14) {
                                let sort = FileKind.sort(file.file)
                                AstraGlyph(sort.icon, size: 20)
                                    .foregroundStyle(SimplePalette.secondary)
                                    .opacity(loading ? 0 : 1)
                                    .overlay { if loading { Spinner(size: .small) } }
                                VStack(alignment: .leading, spacing: 3) {
                                    Text(verbatim: file.file)
                                        .font(.allo(.callout))
                                        .foregroundStyle(SimplePalette.ink)
                                        .lineLimit(1).truncationMode(.middle)
                                    FileFacts(file: file.file, url: file.target)
                                        .font(.allo(.footnote))
                                        .foregroundStyle(SimplePalette.secondary)
                                }
                                .frame(maxWidth: .infinity, alignment: .leading)
                            }
                            .padding(.horizontal, 28)
                            .frame(minHeight: 68)
                            .contentShape(Rectangle())
                        }
                    }
                }
            }
            .navigationTitle("Files")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button { dismiss() } label: { SimpleBarLabel("Close", .x) }
                }
            }
        }
    }
}

/// Any file but a picture or a video.
struct FileCard: View {
    /// Its own name, which says what it is.
    let file: String
    /// What it is called, where that is something else.
    var title: String?
    /// Where it is, to say how large it is.
    var url: String?
    var icon: AstraIcon?
    /// In place of its kind and size.
    var detail: String?
    var loading = false

    var body: some View {
        let sort = FileKind.sort(file)
        let tint = icon == .globe ? nil : sort.tint
        AttachmentCardLayout(
            tint: tint,
            icon: AstraGlyph(icon ?? sort.icon, size: 18)
                .foregroundStyle(tint ?? SimplePalette.faint)
                .opacity(loading ? 0 : 1)
                .overlay { if loading { Spinner(size: .small) } },
            title: Text(verbatim: title ?? EndResource.displayName(file: file))
                .font(.allo(.body, weight: .semibold)),
            facts: Group {
                if let detail { Text(verbatim: detail) } else { FileFacts(file: file, url: url) }
            }
            .font(.allo(.subheadline))
        )
    }
}

/// What a video's tile says while nothing of it is on the phone: a sheet with
/// a play mark, its name, its ending and size.
struct VideoTile: View {
    let name: String
    let url: String
    var loading = false
    var failure: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 1) {
            SimplePalette.pill
                .overlay {
                    UnevenRoundedRectangle(topLeadingRadius: 4, topTrailingRadius: 4, style: .continuous)
                        .fill(SimplePalette.sheetOfPaper)
                        .shadow(color: .black.opacity(0.08), radius: 4)
                        .padding([.horizontal, .top], 13)
                }
                .overlay {
                    if loading {
                        Spinner(size: .small)
                    } else {
                        AstraGlyph(failure == nil ? .play : .refresh, size: 22).foregroundStyle(SimplePalette.secondary)
                    }
                }
                .clipped()
                .padding(.bottom, 4)
            Text(verbatim: EndResource.displayName(file: name))
                .font(.allo(.subheadline, weight: .semibold))
                .foregroundStyle(SimplePalette.ink)
                .padding(.horizontal, 10)
            Group {
                if let failure { Text(verbatim: failure) } else { FileFacts(file: name, url: url, kind: false) }
            }
            .font(.allo(.caption))
            .foregroundStyle(SimplePalette.secondary)
            .padding(.horizontal, 10)
            .padding(.bottom, 9)
        }
        .lineLimit(1)
        .truncationMode(.middle)
        .background(SimplePalette.card)
        .modifier(FileTileShape())
    }
}

/// Square, round at the corners, a hairline round it.
struct FileTileShape: ViewModifier {
    static let edge = RoundedRectangle(cornerRadius: 24, style: .continuous)

    func body(content: Content) -> some View {
        Color.clear
            .aspectRatio(1, contentMode: .fit)
            .overlay { content }
            .clipShape(Self.edge)
            .overlay { Self.edge.strokeBorder(SimplePalette.line, lineWidth: 0.7) }
            .contentShape(Self.edge)
    }
}

/// The files of a message: pictures and videos first, as tiles two across,
/// then a card for each of the rest.
struct FileStack: View {
    let files: [EndResource]
    /// What the reader sent stands at the right, a step smaller.
    var mine = false
    /// Pictures shown before the last one says how many more there are; they
    /// are a swipe away once one is open.
    private static let most = 4

    var body: some View {
        let pictures = files.filter(\.isImage), media = Array(pictures.prefix(Self.most)) + files.filter(\.isVideo)
        let folded = pictures.count - Self.most
        VStack(alignment: mine ? .trailing : .leading, spacing: 8) {
            if media.count == 1, let only = media.first, only.isImage {
                RemoteImage(url: only.target, maxHeight: mine ? 220 : 380)
            } else {
                ForEach(Array(stride(from: 0, to: media.count, by: 2)), id: \.self) { i in
                    HStack(spacing: 8) {
                        ForEach(i..<min(i + 2, media.count), id: \.self) { k in
                            tile(media[k], more: k == Self.most - 1 ? folded : 0)
                        }
                        if !mine, i + 1 == media.count { Color.clear.frame(height: 0).frame(maxWidth: .infinity) }
                    }
                    .frame(maxWidth: mine ? nil : 388)
                }
            }
            ForEach(files.filter { !$0.isImage && !$0.isVideo }) { file in
                if let page = file.webURL {
                    Link(destination: page) { FileCard(file: file.name, title: file.name, icon: .globe, detail: file.detail ?? page.host()) }
                        .buttonStyle(.pressable)
                } else if file.kind == .file {
                    if file.target.isEmpty {
                        FileCard(file: file.file, title: file.cardTitle)
                    } else {
                        SentFileCard(name: file.file, title: file.cardTitle, route: file.target)
                            .accessibilityIdentifier("chat.file")
                    }
                }
            }
        }
        .frame(maxWidth: .infinity, alignment: mine ? .trailing : .leading)
    }

    @ViewBuilder private func tile(_ file: EndResource, more: Int) -> some View {
        Group {
            if file.isVideo {
                ChatVideoCard(url: file.target, name: file.file)
            } else {
                RemoteImage(url: file.target, tile: true).overlay {
                    if more > 0 {
                        Color.black.opacity(0.45)
                            .overlay { Text(verbatim: "+\(more)").font(.allo(.title3, weight: .medium)).foregroundStyle(.white) }
                            .clipShape(FileTileShape.edge)
                            .allowsHitTesting(false)
                    }
                }
            }
        }
        .frame(maxWidth: mine ? 140 : .infinity)
    }
}
