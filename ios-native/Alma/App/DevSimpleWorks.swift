#if DEBUG
import Foundation

/// What the stand-in computer's chats handed over, and a long reply with one
/// of everything a reply can hold (ALMA_DEV_SIMPLE_AT=article). The files are
/// read from ALMA_DEV_SIMPLE_FILES, a folder on the Mac that runs the
/// simulator; without it each holds its own name.
enum DevSimpleWorks {
    private static let env = ProcessInfo.processInfo.environment
    private static let folder = "/Users/me/Astra/"

    private static let made: [String: [String]] = [
        "c3": ["首页文案.docx"],
        "c7": ["第四季度数据.xlsx", "数据说明.md"],
        "c9": ["一周菜谱.pdf"],
        "extra-0": ["渐变虚化演示.html"],
        "extra-2": ["阅读清单.pdf", "封面.png"],
        "extra-5": ["本周工作复盘.pptx"],
        "extra-6": ["行李清单.csv"],
        "extra-9": ["Astra-1.69.ipa"],
    ]

    static func handedOver(_ thread: ChatThread) -> [ChatMessage] {
        guard let files = made[thread.id] else { return [] }
        return [message(thread.id, "made", "assistant", [["type": "text", "text": "做好了，点开就能看。"]], files: files, at: thread.updatedAt)].compactMap { $0 }
    }

    static func article(_ thread: String) -> [ChatMessage]? {
        guard env["ALMA_DEV_SIMPLE_AT"] == "article", thread == "c2" else { return nil }
        let pictures = (1...5).map { i -> JSONValue in
            ["type": "file", "filename": .string("照片\(i).png"), "mediaType": "image/png", "url": .string("\(folder)照片\(i).png")]
        }
        return [
            message(thread, "0", "user", pictures + [["type": "text", "text": "帮我看看这几张截图，把版面整理成一份说明。"]], at: Date().addingTimeInterval(-3600)),
            message(thread, "1", "assistant", [["type": "text", "text": .string(words)]], at: Date().addingTimeInterval(-3500)),
            message(thread, "2", "user", [["type": "text", "text": "很好，各种格式都给我一份。"]], at: Date().addingTimeInterval(-120)),
            message(thread, "3", "assistant", [["type": "text", "text": "都在下面了。安装包没有签名，需要先用你自己的证书签一次。"]],
                    files: ["首页.png", "作品页.png", "滑动演示.mp4", "Astra-1.69-202612282248.ipa", "版面说明.pdf", "首页文案.docx", "第四季度数据.xlsx",
                            "本周工作复盘.pptx", "行李清单.csv", "接口返回.json", "渐变虚化演示.html", "朗读样本.m4a"], at: Date().addingTimeInterval(-60)),
        ].compactMap { $0 }
    }

    /// The bytes of a file on the stand-in computer.
    static func file(_ path: String) -> Data? {
        guard let path = URLComponents(string: path)?.queryItems?.first(where: { $0.name == "path" })?.value, path.hasPrefix(folder) else { return nil }
        let name = String(path.dropFirst(folder.count))
        return env["ALMA_DEV_SIMPLE_FILES"].flatMap { FileManager.default.contents(atPath: "\($0)/\(name)") } ?? Data(name.utf8)
    }

    private static func message(_ thread: String, _ id: String, _ role: String, _ parts: [JSONValue], files: [String] = [], at date: Date) -> ChatMessage? {
        ChatMessage([
            "id": .string("\(thread)-work-\(id)"), "threadId": .string(thread), "createdAt": .string(ISO8601DateFormatter().string(from: date)),
            "message": ["role": .string(role), "parts": .array(parts)],
            "metadata": ["endResources": .array(files.map { ["type": "file", "path": .string(folder + $0)] })],
        ])
    }

    private static let words = """
    这次改的是手机上的对话页面，正文、标题和文件都按同一套规则来排。先看结论：**行距比以前松了一点**，长文章读起来不累。

    ## 正文和标题

    正文是 17 号字，标题和正文一样大，只靠加粗和上下的空隙来区分。需要改颜色的话，找到 `ReplyLook.swift` 里的 `codeFill`，改完重新编译就能看到。

    更完整的说明在 [设计文档](https://example.com/design) 里，*斜体*和~~删除线~~也都保留着。

    ## 列表

    - 圆点和正文之间留一点空
    - 一项写得很长的时候，第二行会对齐第一行的文字，而不是回到最左边
    - 同一组的几项靠得更近
      - 第二层再往里缩一格

    1. **先看间距**：段落之间大约空一行
    2. **再看颜色**：链接是深蓝色，带下划线
    3. 最后检查 `inline code` 的底色

    ### 表格

    | 内容 | 以前 | 现在 |
    | --- | --- | --- |
    | 正文字号 | 16 | 17 |
    | 段落间距 | 10 | 19 |
    | 文件卡片 | 每种一个样 | 统一成灰色卡片，左边是图标，右边是名字和大小 |

    ## 代码和引用

    ```swift
    struct ReplyLook {
        static let gap: CGFloat = 19
        static func room(_ a: Part, _ b: Part) -> CGFloat {
            a == .item && b == .item ? 11 : gap // 同一组靠近一些
        }
    }
    ```

    > 好的排版让人忘记排版。

    > [!NOTE]
    > 深色模式下的底色也跟着换了。

    公式也能显示：$E = mc^2$。

    ---

    最后在小屏幕上再看一遍，就可以定下来了。
    """
}
#endif
