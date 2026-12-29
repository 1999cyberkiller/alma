import SwiftUI

/// The short list and the full picker refer to the same server IDs. A favorite
/// can be disabled on the Mac, and several providers can offer the same name.
enum SimpleModelList {
    static func firstPage(_ models: [ModelInfo], favorites: [String], selected: String?) -> [ModelInfo] {
        let byID = Dictionary(models.map { ($0.id, $0) }, uniquingKeysWith: { first, _ in first })
        var seen = Set<String>()
        var result: [ModelInfo] = []
        for m in favorites.compactMap({ byID[$0] }) + models where seen.insert(m.id).inserted {
            result.append(m)
            if result.count == 4 { break }
        }
        if let selected, let current = byID[selected], !seen.contains(selected) {
            result[result.count - 1] = current
        }
        return result
    }

    static func shortName(_ name: String) -> String {
        let prefix = "Claude "
        return name.hasPrefix(prefix) && name.count > prefix.count ? String(name.dropFirst(prefix.count)) : name
    }

    @MainActor static func level(_ choice: String, for model: ModelInfo) -> String {
        let levels = ModelPickerView.levels(model)
        if levels.contains(choice) { return choice }
        return levels.contains("medium") ? "medium" : levels[levels.count / 2]
    }
}

/// Tap for models, hold for the current model's effort. This view remains
/// small enough for the other buttons even with a long, user-defined name.
struct SimpleModelChip: View {
    let model: ModelInfo?
    let effort: String
    let open: (Bool) -> Void

    private func present(_ quick: Bool) {
        Haptics.impact(quick ? .medium : .light)
        open(quick && model?.reasoning == true)
    }

    var body: some View {
        let title = model.map { SimpleModelList.shortName(ModelPickerView.rowText($0, shared: []).title) }
            ?? String(localized: "Model")
        let value = model.flatMap { m in
            m.reasoning ? ModelPickerView.label(SimpleModelList.level(effort, for: m)) : nil
        }
        Button { present(false) } label: {
            HStack(spacing: 5) {
                Text(verbatim: title).foregroundStyle(SimplePalette.ink).truncationMode(.middle)
                if let value { Text(verbatim: value).foregroundStyle(SimplePalette.secondary).layoutPriority(1) }
            }
            .font(.allo(.subheadline))
            .lineLimit(1)
            .minimumScaleFactor(0.8)
            .padding(.horizontal, 15)
            .frame(minHeight: SimpleMetrics.round)
            .background(SimplePalette.round, in: Capsule())
            .contentShape(Capsule())
        }
        .buttonStyle(PressableStyle(scale: 0.97, dim: 0.7))
        .simultaneousGesture(LongPressGesture(minimumDuration: 0.36).onEnded { _ in
            if value != nil { present(true) }
        })
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(Text("Model"))
        .accessibilityValue(Text(verbatim: [model?.name ?? title, value].compactMap { $0 }.joined(separator: ", ")))
        .accessibilityAddTraits(.isButton)
        .accessibilityActions {
            if value != nil { Button("Reasoning effort") { present(true) } }
        }
        .accessibilityIdentifier("composerModel")
    }
}

/// The larger hit areas and the two-line labels are only for the short list.
/// Search, provider sections and duplicate model details live in the full list.
struct SimpleModelChoices: View {
    let models: [ModelInfo]
    let selected: ModelInfo?
    let effort: String
    let speed: Binding<ComposerSpeed>?
    let select: (ModelInfo) -> Void
    let setEffort: () -> Void
    let more: () -> Void
    @Environment(\.dynamicTypeSize) private var typeSize

    var body: some View {
        SimpleSheetPage(title: "Model", gap: 16) {
            if models.isEmpty {
                SimpleNote(words: "Models are configured on your computer.")
            } else {
                let shared = ModelPickerView.sharedNames(models)
                VStack(alignment: .leading, spacing: 8) {
                    SimpleGroup {
                        ForEach(models) { model in
                            if model.id != models.first?.id {
                                SimplePalette.line.frame(height: 0.5).padding(.horizontal, 20)
                            }
                            choice(model, shared: shared)
                        }
                    }
                    if selected?.reasoning == true {
                        SimpleNote(words: "Favorites appear first. Touch and hold the model name in the message field to adjust effort.")
                            .padding(.horizontal, 2)
                            .padding(.bottom, 7.5)
                    }
                }
                .padding(.top, 2)
            }
            if let selected, selected.reasoning {
                SimpleGroup {
                    Button(action: setEffort) {
                        SimpleGroupRow(title: "Reasoning effort",
                                       value: ModelPickerView.label(SimpleModelList.level(effort, for: selected)), opens: true) {}
                    }
                    .buttonStyle(.pressableRow)
                    .accessibilityIdentifier("modelEffort")
                }
            }
            if let speed {
                SimpleGroup {
                    SpeedRow(speed: speed, ultrafast: selected?.ultrafast == true)
                        .padding(.horizontal, 18)
                        .accessibilityIdentifier("modelFast")
                }
            }
            SimpleGroup {
                Button(action: more) { SimpleGroupRow(title: "More models", opens: true) {} }
                    .buttonStyle(.pressableRow)
                    .accessibilityIdentifier("simpleAllModels")
            }
        }
    }

    private func choice(_ m: ModelInfo, shared: Set<String>) -> some View {
        let text = ModelPickerView.rowText(m, shared: shared)
        let detail = [m.providerName, text.detail].compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: " · ")
        let on = m.id == selected?.id
        return Button { select(m) } label: {
            HStack(spacing: 10) {
                VStack(alignment: .leading, spacing: 3) {
                    Text(verbatim: SimpleModelList.shortName(text.title))
                        .font(.allo(.body)).foregroundStyle(SimplePalette.ink)
                    Text(verbatim: detail)
                        .font(.allo(.footnote)).foregroundStyle(SimplePalette.secondary)
                }
                .lineLimit(typeSize.isAccessibilitySize ? nil : 2)
                .truncationMode(.middle)
                .padding(.vertical, 12)
                Spacer(minLength: 0)
                if on {
                    Image(systemName: "checkmark").font(.body.weight(.semibold))
                        .foregroundStyle(SimplePalette.toggle)
                }
            }
            .padding(.horizontal, 20)
            .frame(minHeight: 71.5)
            .contentShape(Rectangle())
        }
        .buttonStyle(.pressableRow)
        .accessibilityAddTraits(on ? [.isSelected] : [])
        .accessibilityIdentifier("simpleChoice.\(m.id)")
    }
}
