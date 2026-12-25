// What the share sheet hands Alma. The AlmaShare extension stores what was
// shared (text, a link, images, files), then opens the app; the app asks
// which chat it goes to and puts it in that composer.
//
// The two meet in a shared keychain group, which every profile of the team
// already allows (`TEAMID.*`), rather than an app group, which would need
// registering. A share is one payload item (service `alma.share`, account =
// its id) and its files' bytes in chunks (service `alma.share.<id>`); the
// payload is written last, so a share missing it is still being made.

import Foundation
import Security

enum ShareInbox {
    /// With the prefix of the team that signed the app. A build made to be
    /// signed later doesn't know it, so it is read off an item of our own;
    /// the Info.plist has what the build knew, for a simulator.
    static let accessGroup = group(beside: ownGroup())
        ?? Bundle.main.object(forInfoDictionaryKey: "AstraShareGroup") as? String ?? groupName
    private static let groupName = "me.cyberkiller1999.astra.share"
    static let service = "alma.share"
    /// Older than this, a share nobody picked up is dropped.
    static let lifetime: TimeInterval = 24 * 60 * 60
    /// Bigger files are named but not carried (the composer's own limit).
    static let maxFileBytes = 20 * 1024 * 1024
    private static let chunkBytes = 512 * 1024

    struct File: Codable, Sendable, Equatable {
        var name: String
        var bytes: Int
        /// 0 when the file was too big to carry.
        var chunks: Int
    }

    struct Payload: Codable, Sendable, Equatable, Identifiable {
        var id: String
        var text: String
        var files: [File]
        var at: Date
    }

    /// The share group of the team whose keychain group `own` is; nil when
    /// `own` carries no team.
    static func group(beside own: String?) -> String? {
        guard let own, let team = own.split(separator: ".").first, team.count == 10,
              team.allSatisfy({ $0.isASCII && ($0.isUppercase || $0.isNumber) }) else { return nil }
        // Signed with a profile's own list, `TEAMID.*` is a group by that very
        // name, the only one there is, and the extension has it too.
        return own.hasSuffix(".*") ? own : "\(team).\(groupName)"
    }

    /// The group an item of ours lands in when none is named.
    private static func ownGroup() -> String? {
        let item: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: "alma.share-group",
            kSecAttrAccount as String: "probe",
            kSecUseDataProtectionKeychain as String: true,
        ]
        var add = item
        add[kSecValueData as String] = Data()
        add[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        add[kSecReturnAttributes as String] = true
        SecItemDelete(item as CFDictionary)
        var out: AnyObject?
        guard SecItemAdd(add as CFDictionary, &out) == errSecSuccess else { return nil }
        SecItemDelete(item as CFDictionary)
        return (out as? [String: Any])?[kSecAttrAccessGroup as String] as? String
    }

    private static func base(_ service: String) -> [String: Any] {
        [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccessGroup as String: accessGroup,
            kSecUseDataProtectionKeychain as String: true,
        ]
    }

    private static func put(_ data: Data, service: String, account: String) -> Bool {
        var q = base(service)
        q[kSecAttrAccount as String] = account
        SecItemDelete(q as CFDictionary)
        q[kSecValueData as String] = data
        q[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        return SecItemAdd(q as CFDictionary, nil) == errSecSuccess
    }

    private static func get(service: String, account: String) -> Data? {
        var q = base(service)
        q[kSecAttrAccount as String] = account
        q[kSecReturnData as String] = true
        q[kSecMatchLimit as String] = kSecMatchLimitOne
        var out: AnyObject?
        guard SecItemCopyMatching(q as CFDictionary, &out) == errSecSuccess else { return nil }
        return out as? Data
    }

    /// The extension: one file's bytes, under the share `id`, as its
    /// `index`th file.
    static func storeFile(_ data: Data, name: String, id: String, index: Int) -> File? {
        guard data.count <= maxFileBytes else { return File(name: name, bytes: data.count, chunks: 0) }
        var n = 0
        var offset = 0
        repeat {
            let end = min(offset + chunkBytes, data.count)
            guard put(data.subdata(in: offset..<end), service: "\(service).\(id)", account: "\(index).\(n)") else {
                return nil
            }
            n += 1
            offset = end
        } while offset < data.count
        return File(name: name, bytes: data.count, chunks: n)
    }

    /// The extension, last: the share is complete.
    static func finish(_ payload: Payload) -> Bool {
        guard let data = try? JSONEncoder().encode(payload) else { return false }
        return put(data, service: service, account: payload.id)
    }

    /// The app: shares waiting, oldest first. Stale ones are removed.
    static func pending() -> [Payload] {
        var q = base(service)
        q[kSecReturnData as String] = true
        q[kSecReturnAttributes as String] = true
        q[kSecMatchLimit as String] = kSecMatchLimitAll
        var out: AnyObject?
        guard SecItemCopyMatching(q as CFDictionary, &out) == errSecSuccess, let items = out as? [[String: Any]] else { return [] }
        var payloads: [Payload] = []
        for item in items {
            guard let data = item[kSecValueData as String] as? Data,
                  let p = try? JSONDecoder().decode(Payload.self, from: data) else {
                if let account = item[kSecAttrAccount as String] as? String { remove(account) }
                continue
            }
            if Date().timeIntervalSince(p.at) > lifetime {
                remove(p.id)
                continue
            }
            payloads.append(p)
        }
        return payloads.sorted { $0.at < $1.at }
    }

    /// The app: a file's bytes; nil when they are gone or were too big.
    static func data(of index: Int, in payload: Payload) -> Data? {
        guard payload.files.indices.contains(index) else { return nil }
        let file = payload.files[index]
        guard file.chunks > 0 else { return nil }
        var data = Data(capacity: file.bytes)
        for n in 0..<file.chunks {
            guard let part = get(service: "\(service).\(payload.id)", account: "\(index).\(n)") else { return nil }
            data.append(part)
        }
        return data
    }

    static func remove(_ id: String) {
        var q = base(service)
        q[kSecAttrAccount as String] = id
        SecItemDelete(q as CFDictionary)
        SecItemDelete(base("\(service).\(id)") as CFDictionary)
    }
}
