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
    @State private var size: Int64?

    var body: some View {
        let api = app?.api(on: computer), ext = (file as NSString).pathExtension.uppercased()
        let bytes = size ?? url.flatMap { FileSize.seen($0, api) }
        Text(verbatim: [kind ? FileKind.sort(file).word : "", ext, bytes.map { ByteCountFormatter.string(fromByteCount: $0, countStyle: .file) } ?? ""]
            .filter { !$0.isEmpty }.joined(separator: " · "))
            .lineLimit(1)
            .task(id: "\(url ?? "")|\(api != nil)") { if let url { size = await FileSize.ask(url, api) } }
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

    /// A name without the ending the line under it says.
    static func name(_ file: String) -> String {
        let name = (file as NSString).deletingPathExtension
        return name.isEmpty ? file : name
    }

    var body: some View {
        HStack(spacing: 16) {
            AstraGlyph(icon ?? FileKind.sort(file).icon, size: 20)
                .foregroundStyle(SimplePalette.faint)
                .opacity(loading ? 0 : 1)
                .overlay { if loading { Spinner(size: .small) } }
                .frame(width: 36, height: 36)
                .background(SimplePalette.tile, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
            VStack(alignment: .leading, spacing: 3) {
                Text(verbatim: Self.name(title ?? file))
                    .font(.allo(.body, weight: .semibold))
                    .foregroundStyle(SimplePalette.ink)
                    .lineLimit(2)
                    .multilineTextAlignment(.leading)
                Group {
                    if let detail { Text(verbatim: detail).lineLimit(1) } else { FileFacts(file: file, url: url) }
                }
                .font(.allo(.subheadline))
                .foregroundStyle(SimplePalette.secondary)
            }
            Spacer(minLength: 0)
        }
        .padding(20)
        .background(SimplePalette.ground, in: RoundedRectangle(cornerRadius: 24, style: .continuous))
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
            Text(verbatim: FileCard.name(name))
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
                    Link(destination: page) { FileCard(file: file.name, icon: .globe, detail: file.detail ?? page.host()) }
                        .buttonStyle(.pressable)
                } else if file.kind == .file {
                    if file.target.isEmpty {
                        FileCard(file: file.file, title: file.title)
                    } else {
                        SentFileCard(name: file.file, title: file.title, route: file.target)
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
