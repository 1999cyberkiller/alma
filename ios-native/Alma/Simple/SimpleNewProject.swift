import SwiftUI

/// A project is a computer folder. Keep the name editable for new folders,
/// and show the saved name when the folder already belongs to a project.
struct SimpleNewProject: View {
    @AppEnvironment private var app
    @Environment(\.dismiss) private var dismiss
    let onCreated: (Workspace, String) -> Void
    @State private var goal = ""
    @State private var folder: String?
    @State private var name = ""
    @State private var pinned = false
    @State private var browsing = false
    @State private var busy = false
    @State private var error: String?
    @FocusState private var naming: Bool

    private var canConfirm: Bool { folder != nil && !name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && app.status.isOnline && !busy }
    private var existing: Workspace? { app.projectWorkspaces.first { $0.path == folder } }

    var body: some View {
        NavigationStack {
            SimpleSheetPage(title: "New Project", gap: 26) {
                section("Name") {
                    SimpleGroup {
                        HStack(spacing: 9) {
                            AstraGlyph(.archive, size: 23)
                                .foregroundStyle(SimplePalette.secondary)
                                .frame(width: 32, height: 32)
                                .background(SimplePalette.pill, in: RoundedRectangle(cornerRadius: 10))
                            TextField("Project name", text: $name, prompt: Text("Project name").foregroundColor(SimplePalette.faint))
                                .focused($naming)
                                .submitLabel(.done)
                                .disabled(existing != nil)
                                .accessibilityIdentifier("projectName")
                        }
                        .padding(.horizontal, 20)
                        .frame(minHeight: 62)
                    }
                }
                .padding(.top, 13.5)
                if existing == nil {
                    section("What are you working on? (optional)") {
                        SimpleGroup {
                            TextField("Describe your goal", text: $goal, axis: .vertical)
                                .font(.allo(.body)).lineLimit(3...8).padding(18)
                                .accessibilityIdentifier("simpleProjectGoal")
                        }
                        SimpleNote(words: "Your goal will open as a draft in the first chat.")
                    }
                }
                section("Working folder") {
                    SimpleGroup {
                        Button {
                            naming = false
                            browsing = true
                        } label: {
                            HStack(alignment: .top, spacing: 12) {
                                AstraGlyph(.folder, size: 22)
                                VStack(alignment: .leading, spacing: 6) {
                                    Text(folder == nil ? "Choose on Computer" : "Folder")
                                    if let folder {
                                        Text(verbatim: MoreFolders.short(folder))
                                            .font(.allo(.subheadline))
                                            .foregroundStyle(SimplePalette.secondary)
                                            .lineLimit(3)
                                            .truncationMode(.middle)
                                    }
                                }
                                Spacer(minLength: 0)
                                AstraGlyph(.chevronDown, size: 18, turn: .degrees(-90))
                                    .foregroundStyle(SimplePalette.secondary)
                            }
                            .padding(20)
                            .frame(maxWidth: .infinity, minHeight: 92, alignment: .topLeading)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.pressableRow)
                        .accessibilityIdentifier("projectFolder")
                    }
                }
                SimpleGroup {
                    SimpleGroupRow(icon: .monitor, title: "Device", value: app.pairing?.title ?? app.api?.backend.displayName) {}
                    SimpleGroupRow(icon: .pin, title: "Pinned") {
                        Toggle("Pinned", isOn: $pinned).labelsHidden().tint(SimplePalette.toggle)
                            .accessibilityIdentifier("projectPin")
                    }
                }
            }
            .scrollDismissesKeyboard(.interactively)
            .disabled(busy)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button { dismiss() } label: { SimpleBarLabel("Close", .x) }
                        .disabled(busy)
                }
                if #available(iOS 26.0, *) {
                    ToolbarItem(placement: .confirmationAction) { confirmButton }
                        .sharedBackgroundVisibility(.hidden)
                } else {
                    ToolbarItem(placement: .confirmationAction) { confirmButton }
                }
            }
        }
        .tint(SimplePalette.ink)
        .foregroundStyle(SimplePalette.ink)
        .interactiveDismissDisabled(busy)
        .presentationDragIndicator(.hidden)
        .presentationBackground(SimplePalette.sheet)
        .sheet(isPresented: $browsing) {
            NewProjectSheet(onSelectFolder: choose, onCreated: { onCreated($0, "") })
        }
        .alert("Couldn't create the project", isPresented: Binding { error != nil } set: { if !$0 { error = nil } }) {
            Button("OK", role: .cancel) {}
        } message: { Text(error ?? "") }
    }

    private var confirmButton: some View {
        Button(action: confirm) {
            ZStack {
                Circle().fill(canConfirm ? SimplePalette.button : SimplePalette.ink.opacity(0.43))
                if busy {
                    ProgressView().tint(SimplePalette.ink)
                } else {
                    Image(systemName: "checkmark")
                        .font(.system(size: 20, weight: .medium))
                        .foregroundStyle(canConfirm ? SimplePalette.onButton : SimplePalette.ink.opacity(0.62))
                }
            }
            .frame(width: 44, height: 44)
            .contentShape(Circle())
        }
        .buttonStyle(.pressable)
        .accessibilityLabel(existing == nil ? "New Project" : "Open Project")
        .accessibilityIdentifier("projectConfirm")
        .disabled(!canConfirm)
    }

    private func section(_ title: LocalizedStringKey, @ViewBuilder content: () -> some View) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            Text(title).font(.allo(.subheadline)).foregroundStyle(SimplePalette.secondary).padding(.horizontal, 20)
            content()
        }
    }

    private func choose(_ path: String) {
        let wasExisting = existing != nil
        let autoName = wasExisting || name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || name == folder.map(Workspace.folderName)
        folder = path
        if let existing {
            name = existing.displayName
            pinned = SimplePins.shared.ids(app.pairing?.id).contains(existing.id)
        } else {
            if wasExisting { pinned = false }
            if autoName { name = Workspace.folderName(path) }
        }
    }

    private func confirm() {
        guard !busy, app.status.isOnline, let folder else { return }
        busy = true
        let mac = app.pairing?.id
        // Creation immediately updates projectWorkspaces. Preserve the selection
        // and draft before that update makes a new folder look like an existing one.
        let selectedProject = existing
        let initialGoal = selectedProject == nil ? goal.trimmingCharacters(in: .whitespacesAndNewlines) : ""
        Task {
            defer { busy = false }
            do {
                let project: Workspace
                if let selectedProject {
                    project = selectedProject
                } else {
                    project = try await app.createProject(path: folder, name: name)
                }
                guard mac == app.pairing?.id else { dismiss(); return }
                if SimplePins.shared.ids(mac).contains(project.id) != pinned {
                    SimplePins.shared.toggle(project.id, mac)
                }
                Haptics.notify(.success)
                dismiss()
                onCreated(project, initialGoal)
            } catch {
                self.error = error.localizedDescription
            }
        }
    }
}
