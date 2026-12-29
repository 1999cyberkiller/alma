import SwiftUI

/// One settled step of a reply: a row of the list its quiet line unfolds to,
/// and of the sheet behind that. Approvals, questions and calls still running
/// keep their own cards.
struct SimpleStep {
    /// Nil for a thought: a dot, as every step has in the conversation.
    var icon: AstraIcon?
    let title: String
    var note = ""
    var failed = false
    /// What it was given and what came back, made only as its row opens.
    var detail: @MainActor () -> AnyView
}

extension SimpleStep {
    init(thought words: String, title: String) {
        self.init(title: title) {
            AnyView(Text(words).font(.allo(.callout)).foregroundStyle(SimplePalette.secondary).textSelection(.enabled)
                .frame(maxWidth: .infinity, alignment: .leading).padding(.horizontal, 16))
        }
    }

    /// `summary`: what the computer called it, when it did.
    init(_ part: Part, summary: String? = nil) {
        let name = part.toolName ?? "", kind = AgentStepsSummary.kind(name), label = ToolRowLabel.from(part)
        var title = label.verb, note = label.object
        if let summary, !summary.isEmpty {
            (title, note) = (summary, "")
        } else if kind == .command, name != "BashOutput", name != "KillShell", !note.isEmpty {
            (title, note) = (note, "")
        } else if title.filter(\.isLetter) == name.filter(\.isLetter) {
            title = String(localized: "Used") + " " + AgentStepsSummary.prettyName(name)
        }
        let icon: AstraIcon = switch kind {
        case .command: .squareTerminal
        case .edit: .pencil
        case .read: .file
        case .search: .search
        case .web: .globe
        case .agent: .users
        case .other: .plug
        }
        self.init(icon: icon, title: title, note: note, failed: Self.failed(part)) { AnyView(SimpleStepDetail(part: part)) }
    }

    init(_ tool: HerdrToolCall) {
        var output: [String: JSONValue] = ["output": .string(tool.result ?? "")]
        if !tool.resultImages.isEmpty { output["images"] = .array(tool.resultImages.map { .string(HerdrMedia.url(for: $0.url)) }) }
        self.init(Part(.object(["type": .string("tool-" + tool.name), "state": .string(tool.isError ? "output-error" : "output-available"),
                                "input": .object(tool.input), "output": .object(output)])), summary: tool.summary)
    }

    static func failed(_ part: Part) -> Bool {
        part.state == "output-error" || part.state == "output-denied" || part.output["timedOut"]?.bool == true
            || (part.output["exitCode"]?.int ?? 0) != 0 || part.output["signal"]?.string != nil
    }

    /// An answer's words where it has them, else its fields.
    static func output(_ part: Part) -> JSONValue {
        if let why = part.errorText { return .string(why) }
        guard var o = part.output.object else { return part.output.isNull ? .string("") : part.output }
        if o["stdout"] != nil || o["stderr"] != nil {
            var lines = [o["stdout"]?.string, o["stderr"]?.string].compactMap { $0 }.filter { !$0.isEmpty }
            if let code = o["exitCode"]?.int, code != 0 { lines.append(String(localized: "Exit \(code)")) }
            if o["timedOut"]?.bool == true { lines.append(String(localized: "Timed out")) }
            if let signal = o["signal"]?.string { lines.append(String(localized: "Killed by \(signal)")) }
            return .string(lines.joined(separator: "\n"))
        }
        for key in ["markdown", "content", "output", "text", "result"] {
            if let words = o[key]?.string { return .string(words) }
        }
        o["images"] = nil // drawn under it
        return .object(o)
    }
}

/// A run of steps, folded to one quiet line. In a chat it unfolds in place,
/// and a step opens the sheet; `open` left out, the line opens it itself.
struct SimpleStepsLine: View {
    private struct Shown: Identifiable {
        let id = UUID()
        let steps: [SimpleStep]
        let at: Int?
    }

    let title: String
    let failed: Bool
    var open: Binding<Bool>? = nil
    let steps: () -> [SimpleStep]
    @State private var shown: Shown?
    @Environment(\.dynamicTypeSize) private var typeSize
    @ScaledMetric(relativeTo: .subheadline) private var line: CGFloat = 20
    /// The latest steps of a long run; all of them are in the sheet.
    private static let latest = 8

    var body: some View {
        let unfolded = open?.wrappedValue == true
        VStack(alignment: .leading, spacing: 0) {
            Button {
                Haptics.selection()
                let steps = steps()
                if let open, unfolded || steps.count > 1 {
                    withAnimation(.easeOut(duration: 0.15)) { open.wrappedValue = !unfolded }
                } else {
                    shown = Shown(steps: steps, at: nil)
                }
            } label: {
                HStack(spacing: 6) {
                    if failed {
                        AstraGlyph(.info, size: 16).foregroundStyle(Theme.Text.destructive)
                    }
                    Text(title).lineLimit(1)
                    AstraGlyph(.chevronDown, size: 16, turn: .degrees(unfolded ? 0 : -90)).fixedSize()
                }
                .font(.allo(.subheadline))
                .foregroundStyle(SimplePalette.secondary)
                .frame(maxWidth: .infinity, minHeight: 36, alignment: .leading)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityValue(unfolded ? "Expanded" : "Collapsed")
            .accessibilityHint(failed ? "Failed" : "")
            .accessibilityIdentifier("simpleSteps")
            .zIndex(1)
            // The words that move up must not cross the ones still fading.
            if unfolded { list(steps()).transition(.asymmetric(insertion: .opacity, removal: .opacity.animation(.easeOut(duration: 0.05)))) }
        }
        .sheet(item: $shown) {
            SimpleStepsSheet(title: title, steps: $0.steps, at: $0.at)
                .presentationDetents(typeSize.isAccessibilitySize ? [.large] : [.medium, .large])
                .presentationDragIndicator(.visible)
                .presentationBackground(SimplePalette.page)
        }
    }

    private func list(_ all: [SimpleStep]) -> some View {
        let from = max(0, all.count - Self.latest)
        return VStack(alignment: .leading, spacing: 0) {
            if from > 0 { row(Text("Show all"), last: false) { shown = Shown(steps: all, at: nil) } }
            ForEach(from..<all.count, id: \.self) { i in
                let step = all[i]
                row(step.failed ? Text("\(step.title) · \(Text("Failed").foregroundStyle(Theme.Text.destructive))") : Text(verbatim: step.title),
                    note: step.note, last: i == all.count - 1) { shown = Shown(steps: all, at: i) }
                    .accessibilityIdentifier("simpleStep.\(i)")
            }
        }
    }

    private func row(_ title: Text, note: String = "", last: Bool, action: @escaping () -> Void) -> some View {
        Button {
            Haptics.selection()
            action()
        } label: {
            HStack(alignment: .top, spacing: 12) {
                Circle().frame(width: 6.5, height: 6.5).frame(width: 24, height: line)
                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        title.font(.allo(.subheadline)).lineLimit(1)
                        AstraGlyph(.chevronDown, size: 14, turn: .degrees(-90)).fixedSize()
                    }
                    if !note.isEmpty { Text(verbatim: note).font(.allo(.footnote)).lineLimit(1) }
                }
                Spacer(minLength: 0)
            }
            .foregroundStyle(SimplePalette.secondary)
            .padding(.vertical, 12)
            .contentShape(Rectangle())
            .simpleRail(from: line / 2 + 27, hidden: last, x: 12)
        }
        .buttonStyle(.plain)
    }
}

private extension View {
    /// The thin line from a step's mark towards the next one's.
    func simpleRail(from top: CGFloat, hidden: Bool, x: CGFloat) -> some View {
        background(alignment: .leading) {
            if !hidden {
                Rectangle().fill(SimplePalette.cardEdge).frame(width: 1.2)
                    .padding(.top, top).padding(.bottom, -7).padding(.leading, x - 0.6)
            }
        }
    }
}

/// Every step of a run, each opening in its place to what went in and out.
private struct SimpleStepsSheet: View {
    let title: String
    let steps: [SimpleStep]
    let at: Int?
    @State private var open: Set<Int>
    @Environment(\.dismiss) private var dismiss
    @ScaledMetric(relativeTo: .body) private var line: CGFloat = 22

    init(title: String, steps: [SimpleStep], at: Int?) {
        (self.title, self.steps, self.at) = (title, steps, at)
        _open = State(initialValue: at.map { [$0] } ?? (steps.count == 1 ? [0] : []))
    }

    var body: some View {
        NavigationStack {
            ScrollViewReader { proxy in
                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 0) {
                        ForEach(steps.indices, id: \.self) { i in
                            VStack(alignment: .leading, spacing: 0) {
                                row(i)
                                if open.contains(i) { steps[i].detail().padding(.horizontal, 25).padding(.top, 12).padding(.bottom, 16).transition(.opacity) }
                            }
                        }
                    }
                    .padding(.bottom, 28)
                }
                .onAppear { if let at { proxy.scrollTo(at, anchor: .top) } }
            }
            .background(SimplePalette.page.ignoresSafeArea())
            .navigationTitle(Text(verbatim: title))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button { dismiss() } label: { SimpleBarLabel("Close", .x) }.accessibilityIdentifier("simpleStepsClose")
                }
                ToolbarItem(placement: .principal) {
                    Text(verbatim: title).font(.allo(.body, weight: .semibold)).foregroundStyle(SimplePalette.ink)
                        .lineLimit(2).minimumScaleFactor(0.85).multilineTextAlignment(.center)
                }
            }
        }
    }

    private func row(_ i: Int) -> some View {
        let step = steps[i], expanded = open.contains(i)
        return Button {
            Haptics.selection()
            withAnimation(.smooth(duration: 0.25)) { open.formSymmetricDifference([i]) }
        } label: {
            HStack(alignment: .top, spacing: 17) {
                Group {
                    if let icon = step.icon { AstraGlyph(icon, size: 21) } else { Circle().frame(width: 7, height: 7) }
                }
                .foregroundStyle(SimplePalette.secondary)
                .frame(width: 24, height: line)
                VStack(alignment: .leading, spacing: 3) {
                    Text(verbatim: step.title).foregroundStyle(step.failed ? Theme.Text.destructive : SimplePalette.ink).lineLimit(expanded ? nil : 1)
                    if !step.note.isEmpty { Text(verbatim: step.note).foregroundStyle(SimplePalette.secondary).lineLimit(expanded ? nil : 1) }
                }
                .font(.allo(.body))
                .multilineTextAlignment(.leading)
                .frame(maxWidth: .infinity, alignment: .leading)
                AstraGlyph(.chevronDown, size: 16, turn: .degrees(expanded ? 0 : -90))
                    .foregroundStyle(SimplePalette.secondary)
                    .frame(height: line)
            }
            .padding(.leading, 25)
            .padding(.trailing, 29)
            .padding(.vertical, 19)
            .contentShape(Rectangle())
            .simpleRail(from: line / 2 + 42, hidden: i == steps.count - 1 && !expanded, x: 37)
        }
        .buttonStyle(.plain)
        .accessibilityValue(expanded ? "Expanded" : "Collapsed")
        .accessibilityIdentifier("simpleSheetStep.\(i)")
    }
}

private struct SimpleStepDetail: View {
    let part: Part

    var body: some View {
        // ACP providers nest the real arguments under `args`.
        let input = part.input["args"]?.object == nil ? part.input : part.input["args"]!
        let command = ["command", "cmd", "script", "code"].lazy.compactMap { input[$0]?.string }.first { !$0.isEmpty }
        VStack(alignment: .leading, spacing: 14) {
            if let changes = ToolDetailSheet.editChanges(tool: part.toolName, input: input, output: part.output) {
                ForEach(changes) { DiffView(change: .sides(old: $0.old, new: $0.new, first: $0.start), path: input["file_path"]?.string ?? input["path"]?.string ?? "") }
                if SimpleStep.failed(part) { SimpleStepBox(title: "Output", value: SimpleStep.output(part)) }
            } else {
                if let command {
                    SimpleStepBox(title: "Command", value: .string(command), language: input["language"]?.string ?? "bash")
                } else if input.object?.isEmpty == false || input.string?.isEmpty == false {
                    SimpleStepBox(title: "Input", value: input)
                }
                SimpleStepBox(title: "Output", value: SimpleStep.output(part),
                              images: part.output["images"]?.array?.compactMap { $0["url"]?.string ?? $0.string } ?? [])
            }
        }
    }
}

/// Words in the code font, or an object's fields one under the other. A long
/// one is drawn in pieces; Copy always takes all of it.
private struct SimpleStepBox: View {
    let title: LocalizedStringKey
    let value: JSONValue
    var language: String? = nil
    var images: [String] = []
    @State private var copied = false
    private static let font = Font.system(.footnote, design: .monospaced)

    var body: some View {
        let text = value.string
        VStack(alignment: .leading, spacing: 0) {
            HStack {
                Text(title).font(.allo(.subheadline))
                Spacer()
                Button {
                    UIPasteboard.general.string = text ?? value.prettyText
                    Haptics.selection()
                    copied = true
                } label: {
                    AstraGlyph(copied ? .circleCheck : .copy, size: 18).frame(width: 44, height: 40).contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(text?.isEmpty == true)
                .accessibilityLabel(copied ? "Copied" : "Copy")
                .accessibilityHint(Text(title))
                .accessibilityIdentifier("simpleStepCopy")
                .task(id: copied) {
                    guard copied else { return }
                    try? await Task.sleep(for: .seconds(1.4))
                    if !Task.isCancelled { copied = false }
                }
            }
            .foregroundStyle(SimplePalette.secondary)
            .padding(.leading, 16)
            .padding(.trailing, 4)
            LazyVStack(alignment: .leading, spacing: 0) {
                if let text, text.isEmpty {
                    if images.isEmpty { Text("No output").font(.allo(.callout)).foregroundStyle(SimplePalette.secondary) }
                } else if let text, let language, text.utf8.count <= 20_000 {
                    HighlightedCode(code: text, language: language, streaming: false, font: Self.font).fixedSize(horizontal: false, vertical: true)
                } else if let text {
                    ForEach(ToolDetailSheet.codeRows(text)) { row in
                        Text(CodeURL.linked(row.text, color: SimplePalette.ink)).font(Self.font).fixedSize(horizontal: false, vertical: true)
                    }
                } else {
                    fields
                }
                ForEach(images, id: \.self) { RemoteImage(url: $0, maxHeight: 420).padding(.top, 8) }
            }
            .textSelection(.enabled)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(16)
            .overlay(RoundedRectangle(cornerRadius: 23, style: .continuous).strokeBorder(SimplePalette.line, lineWidth: 0.8).allowsHitTesting(false))
        }
    }

    private var fields: some View {
        let all = (value.object ?? ["": value]).filter { !$0.value.isNull }.sorted { $0.key < $1.key }
        return ForEach(all.indices, id: \.self) { i in
            if i > 0 { SimplePalette.line.frame(height: 0.7).padding(.vertical, 12) }
            VStack(alignment: .leading, spacing: 3) {
                Text(verbatim: AgentStepsSummary.prettyName(all[i].key)).font(.allo(.footnote)).foregroundStyle(SimplePalette.secondary)
                Text(verbatim: String((all[i].value.string ?? all[i].value.prettyText).prefix(4000))).font(.allo(.callout)).foregroundStyle(SimplePalette.ink)
            }
        }
    }
}
