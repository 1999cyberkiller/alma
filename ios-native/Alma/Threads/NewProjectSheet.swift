// New project from the phone: walk the computer's folders (GET
// /api/fs/browse, folders only) starting at its home folder, and make the
// one on screen a project (POST /api/workspaces). A folder that already is
// a project just opens it.

import SwiftUI

struct NewProjectSheet: View {
    @AppEnvironment private var app
    @Environment(\.dismiss) private var dismiss
    @State private var selectedFolder: String?
    @State private var projectName = ""
    @State private var goal = ""
    private enum Field: Hashable { case name, goal }
    @FocusState private var focused: Field?
    private let simple: Bool
    private let onCreated: (Workspace, String) -> Void

    init(onCreated: @escaping (Workspace) -> Void) {
        simple = false
        self.onCreated = { project, _ in onCreated(project) }
    }

    init(simple: Bool, onCreated: @escaping (Workspace, String) -> Void) {
        self.simple = simple
        self.onCreated = onCreated
    }

    /// The folder the stack starts from: home at first, its parent after
    /// "Enclosing Folder" (above the start there is no back button).
    @State private var root: String? = {
        #if DEBUG
        // Headless screenshots: start somewhere other than home.
        if let p = ProcessInfo.processInfo.environment["ALMA_DEV_NEWPROJECT_PATH"], !p.isEmpty { return p }
        #endif
        return nil
    }()
    @State private var stack: [String] = []
    @AppStorage("newProject.showHidden") private var showHidden = false
    @State private var creating = false
    @State private var error: String?

    var body: some View {
        NavigationStack(path: $stack) {
            page(root, isRoot: true)
                .id(root ?? "~")
                .navigationDestination(for: String.self) { p in page(p, isRoot: false) }
                .navigationDestination(item: $selectedFolder) { path in details(path) }
                .toolbar {
                    ToolbarItem(placement: .cancellationAction) { Button("Cancel") { dismiss() } }
                }
        }
        .tint(Theme.accent)
        .interactiveDismissDisabled(creating)
        .alert("Couldn't create the project", isPresented: Binding(get: { error != nil }, set: { if !$0 { error = nil } })) {
            Button("OK", role: .cancel) {}
        } message: {
            Text(error ?? "")
        }
    }

    /// The computer stores a project's folder and display name. The optional
    /// goal stays a draft on this phone until the reader sends it.
    private func details(_ path: String) -> some View {
        SimpleSheetPage(title: "New Project", gap: 22) {
            VStack(alignment: .leading, spacing: 8) {
                SimpleNote(words: "Project name")
                SimpleGroup {
                    HStack(spacing: 12) {
                        AstraGlyph(.archive, size: 22).foregroundStyle(SimplePalette.secondary)
                        TextField("Project name", text: $projectName)
                            .focused($focused, equals: .name)
                            .submitLabel(.next)
                            .onSubmit { focused = .goal }
                            .accessibilityIdentifier("simpleProjectName")
                    }
                    .padding(.horizontal, 18)
                    .frame(minHeight: 56)
                }
            }
            VStack(alignment: .leading, spacing: 8) {
                SimpleNote(words: "What are you working on? (optional)")
                SimpleGroup {
                    TextField("Describe your goal", text: $goal, axis: .vertical)
                        .focused($focused, equals: .goal)
                        .lineLimit(3...8)
                        .padding(18)
                        .accessibilityIdentifier("simpleProjectGoal")
                }
                SimpleNote(words: "Your goal will open as a draft in the first chat.")
            }
            SimpleGroup {
                Label { Text(verbatim: path).lineLimit(3).truncationMode(.middle) } icon: { AstraIcon.folder.image }
                    .font(.callout)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(18)
            }
        }
        .disabled(creating)
        .navigationBarBackButtonHidden(creating)
        .toolbar {
            ToolbarItem(placement: .confirmationAction) {
                Button { create(path, name: projectName) } label: {
                    if creating { ProgressView() } else { Label("Create", systemImage: "checkmark") }
                }
                .disabled(creating || projectName.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
        }
        .onAppear { focused = .name }
    }

    /// One folder; an existing project is tagged, and picking it just opens it
    /// (the server hands it back).
    private func page(_ path: String?, isRoot: Bool) -> some View {
        ComputerFolderPage(
            path: path, isRoot: isRoot, showHidden: $showHidden, busy: creating,
            pickTitle: { p in isProject(p) ? "Open Project" : "Use This Folder" },
            mark: { p in isProject(p) ? "Project" : nil },
            onUp: goUp, onHome: goHome, onPick: { path in
                if simple, !isProject(path) {
                    projectName = path.split(whereSeparator: { $0 == "/" || $0 == "\\" }).last.map(String.init) ?? path
                    selectedFolder = path
                } else {
                    create(path)
                }
            },
            onOpen: { stack.append($0) }
        )
    }

    private func isProject(_ path: String) -> Bool {
        app.projectWorkspaces.contains { $0.path == path }
    }

    private func goUp(from listing: FolderListing) {
        guard let parent = listing.parent else { return }
        Haptics.selection()
        if stack.isEmpty {
            root = parent
        } else {
            stack.removeLast()
        }
    }

    private func goHome() {
        Haptics.selection()
        stack = []
        root = nil
    }

    private func create(_ path: String, name: String? = nil) {
        guard !creating else { return }
        creating = true
        Task {
            defer { creating = false }
            do {
                let ws = try await app.createProject(path: path, name: name)
                Haptics.notify(.success)
                dismiss()
                onCreated(ws, name == nil ? "" : goal.trimmingCharacters(in: .whitespacesAndNewlines))
            } catch {
                self.error = error.localizedDescription
            }
        }
    }
}
