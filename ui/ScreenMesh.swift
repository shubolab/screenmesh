import AppKit
import Foundation
import WebKit

@main
final class App: NSObject, NSApplicationDelegate, WKScriptMessageHandler, WKNavigationDelegate {
    private var window: NSWindow!
    private var view: WKWebView!
    private var engine: Process?
    private var input: Pipe?
    private var desktop: URL?
    private var temporaryFile: URL?
    private var hadError = false
    private var online = false
    private let defaults = UserDefaults.standard
    private var identity = UserDefaults.standard.string(forKey: "identity") ?? ""
    private var target = UserDefaults.standard.string(forKey: "target") ?? ""
    private var allow = UserDefaults.standard.bool(forKey: "allow")
    private let name = Host.current().localizedName ?? "我的 Mac"
    #if arch(arm64)
    private let chip = "Apple 芯片"
    private var high: Bool { if #available(macOS 14.0, *) { return true }; return false }
    #else
    private let chip = "Intel"
    private let high = false
    #endif

    static func main() {
        let app = NSApplication.shared
        let delegate = App()
        app.delegate = delegate
        app.setActivationPolicy(.regular)
        withExtendedLifetime(delegate) { app.run() }
    }

    func applicationDidFinishLaunching(_ note: Notification) {
        let menu = NSMenu()
        let root = NSMenuItem()
        menu.addItem(root)
        root.submenu = NSMenu(title: "ScreenMesh")
        root.submenu?.addItem(withTitle: "退出 ScreenMesh", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        let edit = NSMenuItem()
        menu.addItem(edit)
        edit.submenu = NSMenu(title: "编辑")
        for (title, key, selector) in [("撤销","z","undo:"), ("剪切","x","cut:"), ("拷贝","c","copy:"), ("粘贴","v","paste:"), ("全选","a","selectAll:")] {
            edit.submenu?.addItem(withTitle: title, action: Selector(selector), keyEquivalent: key)
        }
        NSApp.mainMenu = menu
        let config = WKWebViewConfiguration()
        config.websiteDataStore = .nonPersistent()
        config.userContentController.add(self, name: "mesh")
        view = WKWebView(frame: .zero, configuration: config)
        view.navigationDelegate = self
        window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 900, height: 660),
                          styleMask: [.titled,.closable,.miniaturizable,.resizable], backing: .buffered, defer: false)
        window.title = "ScreenMesh"
        window.contentMinSize = NSSize(width: 660, height: 580)
        window.isReleasedWhenClosed = false
        window.contentView = view
        window.center()
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        guard let url = Bundle.main.url(forResource: "index", withExtension: "html"),
              let html = try? String(contentsOf: url, encoding: .utf8) else {
            NSApp.terminate(nil)
            return
        }
        view.loadHTMLString(html, baseURL: nil)
    }

    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        decisionHandler(action.request.url?.absoluteString == "about:blank" && action.targetFrame?.isMainFrame == true ? .allow : .cancel)
    }
    private func notify(_ kind: String, _ value: Any) {
        view.callAsyncJavaScript("window.receive({event:kind, value:payload})",
                                 arguments: ["kind":kind, "payload":value], in: nil, in: .page, completionHandler: nil)
    }
    private var keyName: String { identity.isEmpty ? "" : URL(fileURLWithPath: identity).lastPathComponent }
    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
        guard message.frameInfo.isMainFrame, let command = message.body as? [String:Any],
              let op = command["op"] as? String else { return }
        switch op {
        case "ready":
            let info = Bundle.main.infoDictionary ?? [:]
            notify("config", ["version": info["ScreenMeshVersion"] ?? info["CFBundleShortVersionString"] ?? "",
                              "name": name, "high": high, "chip": chip, "allow": allow, "identity": keyName, "target": target])
        case "join":
            guard engine == nil, let address = command["target"] as? String, !address.isEmpty else { return }
            target = address
            start()
        case "leave": leave()
        case "settings":
            NSWorkspace.shared.open(URL(string:"x-apple.systempreferences:com.apple.Sharing-Settings.extension")!)
        case "install": NSWorkspace.shared.open(URL(string:"https://apps.apple.com/app/id1295203466")!)
        case "pick", "reset":
            guard engine == nil else { return }
            if op == "pick" {
                let panel = NSOpenPanel()
                panel.directoryURL = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".ssh")
                panel.title = "选择 SSH 私钥"
                panel.showsHiddenFiles = true
                guard panel.runModal() == .OK, let url = panel.url else { return }
                identity = url.path
            } else { identity = "" }
            notify("identity", keyName)
        case "show": openDesktop()
        case "allow":
            allow = command["allow"] as? Bool ?? false
            defaults.set(allow, forKey: "allow")
            send(command)
        case "stop", "release", "tcp", "rdp", "stream", "udp", "refresh": send(command)
        default: break
        }
    }
    private func send(_ command: [String:Any]) {
        guard var data = try? JSONSerialization.data(withJSONObject: command) else { return }
        data.append(10)
        try? input?.fileHandleForWriting.write(contentsOf: data)
    }

    private func clearDesktop() {
        desktop = nil
        if let file = temporaryFile { try? FileManager.default.removeItem(at: file) }
        temporaryFile = nil
    }
    private func prepareDesktop(_ address: String, rdp: Bool) {
        clearDesktop()
        let loopback = address.range(of: #"^127\.0\.0\.1:[0-9]{1,5}$"#, options: .regularExpression) != nil
        if rdp {
            guard loopback else { return }
            let file = FileManager.default.temporaryDirectory.appendingPathComponent("ScreenMesh-\(UUID().uuidString).rdp")
            do {
                try "full address:s:\(address)\r\nprompt for credentials:i:1\r\n".write(to: file, atomically: true, encoding: .utf8)
            } catch {
                notify("error", "无法创建 RDP 连接文件，可将本地端口填入 Windows App。")
                return
            }
            temporaryFile = file
            desktop = file
        } else if loopback || address.range(of: #"^10\.239\.85\.[0-9]{1,3}$"#, options: .regularExpression) != nil {
            desktop = URL(string: "vnc://" + address)
        }
        openDesktop()
    }
    private func openDesktop() {
        guard let url = desktop else { return }
        if url.isFileURL {
            guard let app = NSWorkspace.shared.urlForApplication(withBundleIdentifier: "com.microsoft.rdc.macos") else {
                notify("missing", "请先安装微软 Windows App，安装后点击「打开远程桌面」。")
                return
            }
            NSWorkspace.shared.open([url], withApplicationAt: app, configuration: NSWorkspace.OpenConfiguration()) { _, error in
                if error != nil {
                    DispatchQueue.main.async {
                        if self.desktop == url { self.notify("error", "请在 Windows App 中手动添加上方的本地地址。") }
                    }
                }
            }
        } else if !NSWorkspace.shared.open(url) { notify("error", "无法打开系统屏幕共享。") }
    }

    private func event(_ record: Data) {
        guard let object = try? JSONSerialization.jsonObject(with: record) as? [String:Any],
              let kind = object["event"] as? String, let value = object["value"] else { return }
        notify(kind, value)
        switch kind {
        case "online":
            if !online {
                defaults.set(target, forKey: "target")
                defaults.set(identity, forKey: "identity")
            }
            online = true
        case "open", "openRDP":
            if let address = value as? String { prepareDesktop(address, rdp: kind == "openRDP") }
        case "error": hadError = true
        case "reconnect": online = false; clearDesktop()
        case "ended": clearDesktop()
        default: break
        }
    }
    private func start() {
        let p = Process(), stdin = Pipe(), stdout = Pipe(), stderr = Pipe()
        engine = p
        input = stdin
        hadError = false
        p.standardInput = stdin
        p.standardOutput = stdout
        p.standardError = stderr
        p.executableURL = Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/ScreenMeshEngine")
        p.arguments = ["join", target, name, chip, allow ? "yes" : "no"]
        var env = ProcessInfo.processInfo.environment
        env["SCREENMESH_SSH_IDENTITY"] = identity
        p.environment = env
        do { try p.run() } catch { notify("error", "无法启动网络组件。"); leave(); return }
        DispatchQueue.global().async {
            var log = Data()
            while true {
                let chunk = stderr.fileHandleForReading.availableData
                if chunk.isEmpty { break }
                log.append(chunk)
                log = Data(log.suffix(2000))
            }
            let output = String(decoding: log, as: UTF8.self)
            DispatchQueue.main.async {
                guard self.engine === p else { return }
                if output.contains("Permission denied") { self.notify("error", "SSH 认证失败，请检查账户或选择私钥。") }
                if output.contains("Host key verification") { self.notify("error", "主机指纹未通过校验，请确认服务器身份。") }
            }
        }
        DispatchQueue.global().async {
            var buffer = Data()
            while true {
                let chunk = stdout.fileHandleForReading.availableData
                if chunk.isEmpty { break }
                buffer.append(chunk)
                while let idx = buffer.firstIndex(of: 10) {
                    let record = Data(buffer[..<idx])
                    buffer.removeSubrange(...idx)
                    DispatchQueue.main.async { if self.engine === p { self.event(record) } }
                }
            }
            DispatchQueue.main.async {
                guard self.engine === p else { return }
                if !self.hadError { self.notify("error", "连接已结束，请检查 SSH 账户和中转机。") }
                self.leave()
            }
        }
    }
    private func leave() {
        engine = nil
        try? input?.fileHandleForWriting.close()
        input = nil
        online = false
        clearDesktop()
        notify("left", true)
    }
    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { true }
    func applicationWillTerminate(_ notification: Notification) { leave() }
}
