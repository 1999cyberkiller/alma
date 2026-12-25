# Chrome Web Store: what the forms are filled with

`node scripts/build-chrome-store.mjs` makes the package
(`dist/chrome-store/alma-browser-<version>.zip`). Raise `version` in
`electron/chrome-extension/manifest.json` for each upload. The pictures are
made by `scripts/shots-chrome-store.mjs`.

## Listing

- **Name**, **summary**: from the package (`_locales`)
- **Category**: Workflow & Planning
- **Language**: English; Chinese (Simplified) has its own description
- **Website**: https://alma.now
- **Support**: https://github.com/yetone/alma/issues
- **Mature content**: no

### Description (English)

Alma is an AI assistant that runs as an app on your computer. This extension lets it work in the browser you already use, where you are already signed in.

Ask in the Alma app, in your own words:
• "Check my GitHub notifications and tell me which need an answer"
• "Find the November invoice in my mail"
• "Fill in this form, but don't send it"

YOUR TABS STAY YOURS
Every chat works in a tab group of its own, called Alma, opened behind the tab you are on. Alma doesn't switch your tab or type into a page you have open. Several chats can work at once, each in its own group. You can watch any of them, and close the group whenever you like.

ONLY ON YOUR COMPUTER
The extension connects to the Alma app on the same computer and to nothing else. It has no server and no analytics. The parts of a page that a task needs go from Alma to the AI model you chose in the app.

GOOD TO KNOW
• You need the Alma app, free for macOS, Windows and Linux: https://alma.now
• While Alma works in a tab, the browser shows a bar saying so. Press Cancel there to stop it.
• Alma asks before it sends, buys, posts or deletes anything for you.

Privacy policy: https://alma.now/docs/privacy

### Description (Chinese, Simplified)

Alma 是装在你电脑上的 AI 助手。这个扩展让它能使用你平时的浏览器，网站都已经登录好。

在 Alma 应用里直接说就行：
• “看看我的 GitHub 通知，告诉我哪些需要回复”
• “在我的邮箱里找到十一月的发票”
• “填好这个表单，先别提交”

不碰你的标签页
每个对话都有自己的标签页组，名字叫 Alma，开在你当前标签页的后面。Alma 不会切换你的标签页，也不会往你打开的页面里输入。几个对话可以同时工作，各用各的组。你可以随时查看，也可以随时关掉。

只连接你自己的电脑
扩展只连接同一台电脑上的 Alma 应用，没有自己的服务器，不做统计分析。任务需要的那部分页面内容，由 Alma 发给你在应用里选择的 AI 模型。

使用前了解
• 需要先安装 Alma 应用，免费，支持 macOS、Windows 和 Linux：https://alma.now/zh/
• Alma 在某个标签页里工作时，浏览器会显示提示条，点“取消”就能停下。
• 发送、购买、发布或删除之前，Alma 会先问你。

隐私政策：https://alma.now/docs/zh/privacy

## Privacy

**Single purpose**

Lets the Alma desktop app, running on the same computer, carry out the browser tasks its user asks for, in a separate tab group.

**debugger**

Alma reads a page, clicks, types and takes screenshots in the tabs it works in, on whichever site the user asked about. The Chrome DevTools Protocol is the only API that does this in a background tab without taking focus from the tab the user is on, and it works with the page's accessibility tree, native dialogs and file inputs. The extension attaches only to tabs it opened in its own tab group, or to a tab the user picked to view from their phone, and detaches about 20 seconds after the last action. Chrome shows its debugging bar meanwhile, and Cancel there stops the task.

**tabs**

To open, list and close the tabs Alma works in, and to read a tab's address and title so that the user can say which page they mean. The user's own tabs are not closed, activated or navigated by a task.

**tabGroups**

Each chat's tabs are kept together in one named, collapsible group, so the user can tell Alma's tabs from their own.

**storage**

Keeps the port and access token of the Alma app on this computer, a random identifier for this copy of the extension, and, for the browser session, which tabs belong to which chat.

**alarms**

Reconnects to the Alma app after it, the browser or the service worker was restarted.

**Host permissions (127.0.0.1, localhost)**

The Alma app listens on the loopback address. The extension asks it for its connection token and opens a WebSocket to it. No other host is contacted by the extension.

**Remote code**: Yes

All of the extension's own code is in the package. When a task calls for it, the Alma app on the same computer passes a JavaScript expression that is evaluated inside the web page through the Debugger API (chrome.debugger, Runtime.evaluate), as the program policy on remotely hosted code allows for that API. Nothing is evaluated in the extension's own context, and no code is fetched from a server.

**Data collected**: personally identifiable information, personal communications, web history, website content

(What a page shows can include the first two. Addresses and titles of tabs are the third.)

**Certifications**: all three (not sold, no unrelated use, no use for creditworthiness)

**Privacy policy**: https://alma.now/docs/privacy

## Distribution

Free, public, all regions.

## Test instructions

The extension works with the Alma desktop app. No account, payment or AI model is needed to test it.

1. Install Alma from https://alma.now (macOS, Windows or Linux) and open it once.
2. Add the extension. Within 15 seconds its popup says "Connected to Alma".
3. In a terminal, run:
   alma browser open https://example.com
   A tab group named "Alma" opens behind the current tab, and the page is printed.
   (Alma adds the alma command when it starts. If the terminal doesn't find it, open a new window, or use its full path: ~/.local/bin/astra-app on macOS and Linux, %LOCALAPPDATA%\Alma\bin\alma.cmd on Windows.)
4. alma browser snapshot --interactive
   Lists the page's controls with refs such as e1.
5. alma browser click e1
   Follows the link, in the same background tab.
6. alma browser close
   Closes that tab.

The current tab stays in front and unchanged throughout.
