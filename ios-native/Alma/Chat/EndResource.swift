// The files and pages a reply hands over (metadata.endResources): what an
// agent sends with `alma send file` into a chat (POST
// /api/threads/:id/send-document), and a turn's deliverables. The desktop
// shows them as cards at the bottom of the message
// (src/components/ChatMessageEndResources.tsx), the phone as it shows every
// file (FileCard.swift).

import Foundation

struct EndResource: Identifiable, Equatable, Sendable {
    enum Kind: Equatable, Sendable { case file, website }
    let kind: Kind
    /// The file's absolute path on the Mac, or the page's URL.
    let target: String
    let title: String?
    let detail: String?
    /// A file's own name, which says what it is.
    let file: String
    /// A picture whose name doesn't say so.
    private var picture = false

    var id: String { target }

    init?(_ json: JSONValue) {
        func text(_ key: String) -> String? {
            guard let s = json[key]?.string?.trimmingCharacters(in: .whitespacesAndNewlines), !s.isEmpty else { return nil }
            return s
        }
        switch json["type"]?.string {
        case "file":
            guard let path = text("path"), HerdrSent.isAbsolute(path) else { return nil }
            kind = .file
            target = path
        case "website":
            guard let t = text("target") else { return nil }
            kind = .website
            target = t
        default:
            return nil
        }
        title = text("title")
        detail = text("description")
        file = kind == .file ? HerdrSent.name(target) : target
    }

    /// A file in a message or one an agent sent, at `url`.
    init(url: String, name: String, picture: Bool = false, title: String? = nil) {
        kind = .file
        target = url
        self.title = title
        detail = nil
        file = name
        self.picture = picture
    }

    init(_ part: Part) { self.init(part, title: nil) }

    init(_ part: Part, title: String?) {
        let picture = part.mediaType?.lowercased().hasPrefix("image/") == true
        self.init(url: part.url ?? "", name: ChatFilePart.name(part), picture: picture, title: title)
    }

    /// What the card is called: the given title, or the file's name.
    var name: String { title ?? file }

    /// Only remove a suffix that actually identifies this file. A title
    /// like “Milestone 1.2” or a website hostname must survive intact.
    var cardTitle: String {
        kind == .website ? name : Self.displayName(file: file, title: title)
    }

    static func displayName(file: String, title: String? = nil) -> String {
        let label = title ?? file
        let ext = (file as NSString).pathExtension
        guard !ext.isEmpty, label.lowercased().hasSuffix("." + ext.lowercased()) else { return label }
        let stem = (label as NSString).deletingPathExtension
        return stem.isEmpty ? label : stem
    }

    var isImage: Bool { kind == .file && (picture || FileKind.isImage(file)) }
    var isVideo: Bool { kind == .file && ChatFilePart.isVideoName(file) }

    /// The Mac route that serves the file (`/api/files-abs-binary`, as the
    /// desktop's own previews read files on disk).
    var route: String? { kind == .file ? AlmaAPI.backendImagePath(for: target) : nil }

    /// A page the phone can open itself; a dev server on the Mac it can't.
    var webURL: URL? {
        guard kind == .website, let u = URL(string: target), let scheme = u.scheme?.lowercased(),
              scheme == "http" || scheme == "https", let host = u.host?.lowercased(),
              host != "localhost", host != "127.0.0.1", host != "0.0.0.0" else { return nil }
        return u
    }
}
