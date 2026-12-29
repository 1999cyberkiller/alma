import SwiftUI

/// Adapt settled, read-only steps only. Approval, edit, subagent and running
/// cards retain their native controls, as do explicitly unfolded transcripts.
struct SimpleRun {
    struct Step {
        var tool: String
        var title: String
        var input: String
        var file: Bool
        var output: JSONValue
        var images: [String]
        var failed: Bool
        var fileName: String { (input as NSString).lastPathComponent }

        init?(name: String, arguments: JSONValue, summary: String?, output: JSONValue, images: [String], failed: Bool) {
            let args = arguments["args"]?.object ?? arguments.object ?? [:]
            let kind = AgentStepsSummary.kind(name)
            guard kind == .command || kind == .read else { return nil }
            let reading = kind == .read
            let fields = reading ? ["file_path", "path", "filePath", "filename"] : ["command", "cmd", "code", "script"]
            guard let value = fields.compactMap({ args[$0]?.string }).first, !value.isEmpty else { return nil }
            let description = [args["description"]?.string, summary].compactMap { $0?.trimmingCharacters(in: .whitespacesAndNewlines) }.first { !$0.isEmpty }
            tool = name
            title = description ?? (reading ? (value as NSString).lastPathComponent : String(value.prefix(140)))
            input = value
            file = reading
            self.output = output
            self.images = images
            self.failed = failed
        }

        // Only materialise long outputs after the sheet is opened.
        var text: String {
            if let string = output.string { return string }
            if output.isNull { return "" }
            if let obj = output.object {
                if obj["stdout"] != nil || obj["stderr"] != nil {
                    var lines = [obj["stdout"]?.string, obj["stderr"]?.string].compactMap { $0 }.filter { !$0.isEmpty }
                    if let code = obj["exitCode"]?.int, code != 0 { lines.append("退出码 \(code)") }
                    if obj["timedOut"]?.bool == true { lines.append("执行超时") }
                    return lines.joined(separator: "\n")
                }
                for key in ["content", "output", "text", "result"] {
                    if let text = obj[key]?.string { return text }
                }
            }
            return output.prettyText
        }
    }

    let steps: [Step]
    var single: Step? { steps.count == 1 ? steps.first : nil }
    var reads: Bool { steps.allSatisfy(\.file) }
    var failed: Bool { steps.contains(where: \.failed) }
    var label: String {
        if failed { return "\(steps.count) 项操作中有失败项" }
        if reads { return "已读取 \(steps.count) 个文件" }
        if let single { return single.title }
        if steps.allSatisfy({ !$0.file }) { return "执行了 \(steps.count) 个指令" }
        return "执行了 \(steps.count) 项操作"
    }

    init?(parts: [Part]) {
        var result = [Step]()
        for part in parts {
            guard part.kind == .tool, ["output-available", "output-error"].contains(part.state ?? ""),
                  let name = part.toolName, part.output["running"]?.bool != true else { return nil }
            let images = part.output["images"]?.array?.compactMap { $0["url"]?.string ?? $0.string } ?? []
            let failed = part.state == "output-error" || (part.output["exitCode"]?.int ?? 0) != 0 || part.output["timedOut"]?.bool == true
            guard let step = Step(name: name, arguments: part.input, summary: nil,
                                  output: part.errorText.map(JSONValue.string) ?? part.output, images: images, failed: failed) else { return nil }
            result.append(step)
        }
        guard !result.isEmpty else { return nil }
        steps = result
    }

    init?(items: [HerdrChatItem]) {
        var result = [Step]()
        for item in items {
            guard let tool = item.tool, tool.done,
                  let step = Step(name: tool.name, arguments: .object(tool.input), summary: tool.summary,
                                  output: tool.result.map(JSONValue.string) ?? .null,
                                  images: tool.resultImages.map { HerdrMedia.url(for: $0.url) }, failed: tool.isError) else { return nil }
            result.append(step)
        }
        guard !result.isEmpty else { return nil }
        steps = result
    }
}

struct SimpleRunRow: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    let run: SimpleRun
    @State private var show = false

    var body: some View {
        Button { Haptics.selection(); show = true } label: {
            HStack(spacing: 7) {
                if run.reads { AstraGlyph(.scrollText, size: 18) }
                Text(run.label).font(.allo(.subheadline)).lineLimit(1)
                AstraGlyph(.chevronDown, size: 16, turn: .degrees(-90))
            }
            .foregroundStyle(run.failed ? Color.red : SimplePalette.secondary)
            .frame(maxWidth: .infinity, minHeight: 36, alignment: .leading)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier(run.reads ? "simpleFiles" : "simpleCommands")
        .sheet(isPresented: $show) {
            SimpleRunSheet(run: run)
                .presentationDetents(typeSize.isAccessibilitySize ? [.large] : [.medium, .large])
                .presentationDragIndicator(.visible)
                .presentationBackground(SimplePalette.page)
        }
    }
}

private struct SimpleRunSheet: View {
    let run: SimpleRun
    @Environment(\.dismiss) private var dismiss
    @State private var open = Set<Int>()
    @State private var selected: Int?
    private var detail: SimpleRun.Step? { selected.map { run.steps[$0] } ?? run.single }

    var body: some View {
        VStack(spacing: 0) {
            ZStack(alignment: .leading) {
                SimpleGlassButton(title: selected == nil ? "关闭" : "返回",
                                  icon: selected == nil ? .x : .chevronDown, size: 44, spinAngle: selected == nil ? 0 : 90) {
                    if selected == nil { dismiss() } else { selected = nil }
                }
                .accessibilityIdentifier("simpleRunBack")
                if let file = detail, file.file {
                    VStack(alignment: .leading, spacing: 1) {
                        Text(file.fileName).font(.allo(.body, weight: .semibold))
                        Text(file.input).font(.allo(.footnote)).foregroundStyle(SimplePalette.secondary)
                    }
                    .lineLimit(1).padding(.leading, 56)
                } else {
                    Text(run.single?.tool ?? run.label)
                        .font(.allo(.body, weight: .semibold)).lineLimit(1)
                        .frame(maxWidth: .infinity).padding(.horizontal, 50)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 19).padding(.top, 20).padding(.bottom, 12)
            .zIndex(1)

            ScrollView {
                LazyVStack(alignment: .leading, spacing: 0) {
                    if let detail {
                        if !detail.file && detail.title != detail.input {
                            Text(detail.title).font(.allo(.body)).padding(.horizontal, 16).padding(.vertical, 6)
                        }
                        SimpleRunDetail(step: detail)
                    } else {
                        ForEach(run.steps.indices, id: \.self) { i in
                            let step = run.steps[i]
                            let expanded = open.contains(i)
                            Button {
                                if step.file { selected = i }
                                else {
                                    withAnimation(.easeInOut(duration: 0.2)) {
                                        if expanded { open.remove(i) } else { open.insert(i) }
                                    }
                                }
                            } label: {
                                HStack(alignment: .top, spacing: 16) {
                                    AstraGlyph(step.file ? .file : .squareTerminal, size: 20)
                                        .foregroundStyle(SimplePalette.secondary)
                                    VStack(alignment: .leading, spacing: 4) {
                                        Text(step.file ? (step.failed ? "读取失败" : "已读取") : step.title)
                                            .lineLimit(expanded ? nil : 1)
                                            .foregroundStyle(step.failed ? Color.red : SimplePalette.ink)
                                        if step.file { Text(step.fileName).foregroundStyle(SimplePalette.secondary).lineLimit(1) }
                                    }
                                    .font(.allo(.body)).frame(maxWidth: .infinity, alignment: .leading)
                                    AstraGlyph(.chevronDown, size: 16, turn: .degrees(expanded ? 0 : -90))
                                        .foregroundStyle(SimplePalette.secondary).padding(.top, 3)
                                }
                                .padding(.horizontal, 8).padding(.vertical, 16)
                                .contentShape(Rectangle())
                            }
                            .buttonStyle(.plain)
                            .accessibilityIdentifier("simpleRunStep.\(i)")
                            .background(alignment: .leading) {
                                if i + 1 < run.steps.count || expanded {
                                    Capsule().fill(SimplePalette.line).frame(width: 1.5).padding(.leading, 17).padding(.top, 45)
                                }
                            }
                            if expanded { SimpleRunDetail(step: step).transition(.opacity) }
                        }
                    }
                }
                .padding(.horizontal, 20).padding(.bottom, 28)
            }
            .id(selected)
            .scrollBounceBehavior(.always)
        }
        .foregroundStyle(SimplePalette.ink)
        .background(SimplePalette.page.ignoresSafeArea())
    }
}

private struct SimpleRunDetail: View {
    let step: SimpleRun.Step
    var body: some View {
        SimpleRunBox(heading: step.file ? "文件" : "指令", text: step.input, shell: !step.file)
        SimpleRunBox(heading: "输出", text: step.text, images: step.images)
    }
}

private struct SimpleRunBox: View {
    let heading: String
    let text: String
    var shell = false
    var images: [String] = []
    @State private var highlighted: AttributedString?
    @State private var copied = false
    @Environment(\.colorScheme) private var scheme

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            HStack {
                Text(heading).font(.allo(.subheadline))
                Spacer()
                if !text.isEmpty {
                    Button {
                        UIPasteboard.general.string = text
                        copied = true
                    } label: {
                        AstraGlyph(copied ? .circleCheck : .copy, size: 17).frame(width: 44, height: 44).contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel("复制\(heading)")
                    .accessibilityIdentifier("simpleCopy.\(heading)")
                    .task(id: copied) {
                        if copied {
                            try? await Task.sleep(for: .seconds(1.3))
                            copied = false
                        }
                    }
                }
            }
            .frame(minHeight: 44)
            .foregroundStyle(SimplePalette.secondary)
            .padding(.leading, 16).padding(.trailing, 4)
            VStack(alignment: .leading, spacing: 8) {
                if text.isEmpty && images.isEmpty {
                    Text("无输出").foregroundStyle(SimplePalette.secondary)
                } else if !text.isEmpty {
                    if text.utf8.count > 12000 {
                        let lines = text.components(separatedBy: "\n")
                        LazyVStack(alignment: .leading, spacing: 0) {
                            ForEach(lines.indices, id: \.self) { line in
                                Text(verbatim: lines[line].isEmpty ? " " : lines[line])
                                    .fixedSize(horizontal: false, vertical: true)
                            }
                        }.textSelection(.enabled)
                    } else {
                        Text(highlighted ?? AttributedString(text)).fixedSize(horizontal: false, vertical: true)
                            .textSelection(.enabled)
                    }
                }
                ForEach(images, id: \.self) { RemoteImage(url: $0, maxHeight: 420) }
            }
            .font(.system(size: 13, design: .monospaced))
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(15)
            .background(Theme.dyn(0xf6f6f6, 0x202020), in: RoundedRectangle(cornerRadius: 23))
            .overlay(RoundedRectangle(cornerRadius: 23).strokeBorder(SimplePalette.line, lineWidth: 0.8))
        }
        .padding(.vertical, 7)
        .task(id: scheme) {
            guard shell, text.utf8.count <= 12000 else { return }
            let result = await Highlighter.shared.highlight(text, language: "bash", dark: scheme == .dark)
            if !Task.isCancelled { highlighted = result }
        }
    }
}
