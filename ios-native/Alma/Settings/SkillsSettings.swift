// Settings → Advanced → Skills: the computer's skills and whether Alma
// draws new ones from finished chats, as on the desktop (settings_skills.go).
// The phone had no way to see either (Discord: Taichi94).

import SwiftUI

struct ManagedSkill: Identifiable, Sendable, Equatable {
    let id: String
    let name: String
    let description: String
    let source: String
    var enabled: Bool

    init?(_ j: JSONValue) {
        guard let id = j["id"]?.string, !id.isEmpty else { return nil }
        self.id = id
        name = j["name"]?.string ?? id
        description = j["description"]?.string ?? ""
        source = j["source"]?.string ?? ""
        enabled = j["enabled"]?.bool ?? true
    }
}

struct SkillExtractionPrefs: Sendable, Equatable {
    var enabled = true
    var autoSave = false

    init(_ settings: JSONValue?) {
        let s = settings?["skillExtraction"]
        enabled = s?["enabled"]?.bool ?? true
        autoSave = s?["autoSave"]?.bool == true
    }
}

extension AlmaAPI {
    func managedSkills() async throws -> [ManagedSkill] {
        (try check(await backend.get("/api/skills")).json?["skills"]?.array ?? []).compactMap(ManagedSkill.init)
    }

    func setSkill(_ id: String, enabled: Bool) async throws {
        let path = "/api/skills/" + (id.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed.subtracting(["/"])) ?? id)
        _ = try check(await backend.put(path, json: .object(["enabled": .bool(enabled)])))
    }

    func skillExtractionPrefs() async throws -> SkillExtractionPrefs {
        SkillExtractionPrefs(try check(await backend.get("/api/settings")).json)
    }

    func setSkillExtraction(_ key: String, _ on: Bool) async throws {
        _ = try check(await backend.put("/api/settings", json: .object(["skillExtraction": .object([key: .bool(on)])])))
    }
}

struct SkillsSettings: View {
    @AppEnvironment private var app
    @State private var skills: [ManagedSkill]?
    @State private var prefs: SkillExtractionPrefs?
    @State private var failure: String?

    var body: some View {
        SimpleSheetPage(title: "Skills", gap: 14) {
            if let prefs {
                SimpleGroup {
                    SimpleGroupRow(icon: .brain, title: "Learn skills from chats") {
                        Toggle("Learn skills from chats", isOn: binding(prefs.enabled) { p, v in
                            p.enabled = v
                            return ("enabled", v)
                        }).labelsHidden().tint(SimplePalette.toggle)
                    }
                    if prefs.enabled {
                        SimpleGroupRow(icon: .circleCheck, title: "Save without asking") {
                            Toggle("Save without asking", isOn: binding(prefs.autoSave) { p, v in
                                p.autoSave = v
                                return ("autoSave", v)
                            }).labelsHidden().tint(SimplePalette.toggle)
                        }
                    }
                }
                SimpleNote(words: prefs.autoSave
                    ? "After a chat with many tool calls, Alma saves what it learned as a skill."
                    : "After a chat with many tool calls, Alma suggests a skill under the reply for you to create or dismiss.")
            }
            if let skills {
                SimpleNote(words: "Skills")
                SimpleGroup {
                    if skills.isEmpty {
                        Text("No skills yet").foregroundStyle(.secondary).frame(maxWidth: .infinity, minHeight: 52)
                    }
                    ForEach(skills) { s in
                        Toggle(isOn: Binding(get: { s.enabled }, set: { setEnabled(s.id, $0) })) {
                            HStack(spacing: 14) {
                                AstraGlyph(.puzzle, size: 22)
                                VStack(alignment: .leading, spacing: 3) {
                                    Text(s.name).font(.allo(.body))
                                    if !s.description.isEmpty {
                                        Text(s.description).font(.allo(.footnote)).foregroundStyle(SimplePalette.secondary).lineLimit(2)
                                    }
                                }
                            }
                        }
                        .tint(SimplePalette.toggle).padding(.horizontal, 18).padding(.vertical, 10)
                    }
                }
            } else if failure == nil {
                ProgressView().frame(maxWidth: .infinity)
            }
            if let failure { Text(failure).foregroundStyle(Theme.Text.destructive) }
        }
        .task { await load() }
        .refreshable { await load() }
    }

    private func load() async {
        guard let api = app.api else { failure = RelayError.notConnected.localizedDescription; return }
        do {
            async let p = api.skillExtractionPrefs()
            async let s = api.managedSkills()
            (prefs, skills) = try await (p, s)
            failure = nil
        } catch {
            failure = error.localizedDescription
        }
    }

    private func binding(_ value: Bool, _ apply: @escaping (inout SkillExtractionPrefs, Bool) -> (String, Bool)) -> Binding<Bool> {
        Binding(get: { value }, set: { v in
            guard var p = prefs, let api = app.api else { return }
            let before = p
            let (key, on) = apply(&p, v)
            prefs = p
            Task {
                do { try await api.setSkillExtraction(key, on) } catch {
                    prefs = before
                    failure = error.localizedDescription
                }
            }
        })
    }

    private func setEnabled(_ id: String, _ on: Bool) {
        guard let api = app.api, let i = skills?.firstIndex(where: { $0.id == id }) else { return }
        skills?[i].enabled = on
        Task {
            do { try await api.setSkill(id, enabled: on) } catch {
                if let j = skills?.firstIndex(where: { $0.id == id }) { skills?[j].enabled = !on }
                failure = error.localizedDescription
            }
        }
    }
}
