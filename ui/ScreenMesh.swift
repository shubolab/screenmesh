import AppKit
import Foundation
import ServiceManagement
import WebKit

@main
final class App: NSObject, NSApplicationDelegate, NSWindowDelegate, WKScriptMessageHandler, WKNavigationDelegate {
    private var window: NSWindow!
    private var view: WKWebView!
    private var statusItem: NSStatusItem!
    private let connectionItem = NSMenuItem()
    private let updateItem = NSMenuItem()
    private var updateCheck: Process?
    private var updateTimer: Timer?
    private var updateState: [String:String] = [:]
    private var releaseURL: URL?
    private let version = Bundle.main.object(forInfoDictionaryKey: "ScreenMeshVersion") as? String
        ?? Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "dev"
    private let engineURL = Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/ScreenMeshEngine")
    private var engine: Process?
    private var input: Pipe?
    private var desktop: URL?
    private var temporaryFile: URL?
    private var hadError = false
    private var online = false
    private var configured = false
    private let defaults = UserDefaults.standard
    private var identity = UserDefaults.standard.string(forKey: "identity") ?? ""
    private var target = ""
    private var allow = UserDefaults.standard.bool(forKey: "allow")
    private var autoConnect = UserDefaults.standard.bool(forKey: "autoConnect")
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
        app.setActivationPolicy(.accessory)
        withExtendedLifetime(delegate) { app.run() }
    }

    func applicationDidFinishLaunching(_ note: Notification) {
        let launch = NSAppleEventManager.shared().currentAppleEvent
        let login = launch?.eventID == kAEOpenApplication &&
            launch?.paramDescriptor(forKeyword: keyAEPropData)?.enumCodeValue == keyAELaunchedAsLogInItem
        installStatusItem()
        let menu = NSMenu()
        let root = NSMenuItem()
        menu.addItem(root)
        root.submenu = NSMenu(title: "ScreenMesh")
        root.submenu?.addItem(withTitle: "关闭窗口", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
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
        window.delegate = self
        window.contentMinSize = NSSize(width: 660, height: 580)
        window.isReleasedWhenClosed = false
        window.contentView = view
        window.center()
        if !login { showWindow() }
        guard let url = Bundle.main.url(forResource: "index", withExtension: "html"),
              let html = try? String(contentsOf: url, encoding: .utf8) else {
            NSApp.terminate(nil)
            return
        }
        view.loadHTMLString(html, baseURL: nil)
    }

    private func installStatusItem() {
        statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        if let button = statusItem.button {
            if let image = NSImage(systemSymbolName: "rectangle.on.rectangle", accessibilityDescription: "ScreenMesh") {
                image.isTemplate = true
                button.image = image
            } else {
                button.title = "ScreenMesh"
            }
            button.setAccessibilityLabel("ScreenMesh")
        }
        let menu = NSMenu()
        menu.addItem(connectionItem)
        menu.addItem(.separator())
        menu.addItem(withTitle: "显示主窗口", action: #selector(showWindow), keyEquivalent: "").target = self
        updateItem.title = "检查更新…"
        updateItem.action = #selector(updateFromMenu)
        updateItem.target = self
        menu.addItem(updateItem)
        menu.addItem(.separator())
        menu.addItem(withTitle: "退出 ScreenMesh", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q").target = NSApp
        statusItem.menu = menu
        setStatus("未连接")
    }
    private func setStatus(_ status: String) {
        connectionItem.title = "ScreenMesh · " + status
        statusItem.button?.toolTip = connectionItem.title
    }
    @objc private func showWindow() {
        if window.isMiniaturized { window.deminiaturize(nil) }
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        if window != nil { showWindow() }
        return false
    }
    func windowShouldClose(_ sender: NSWindow) -> Bool {
        // Keep the WebView, SSH engine and active desktop forward alive.
        sender.orderOut(nil)
        return false
    }
    @objc private func updateFromMenu() {
        if let url = releaseURL {
            NSWorkspace.shared.open(url)
        } else {
            showWindow()
            notify("showSettings", true)
            checkUpdate()
        }
    }
    private func checkUpdate() {
        guard updateCheck == nil else { return }
        let p = Process(), output = Pipe()
        p.executableURL = engineURL
        p.arguments = ["check-update", version]
        p.standardInput = FileHandle.nullDevice
        p.standardOutput = output
        p.standardError = FileHandle.nullDevice
        updateCheck = p
        updateState = ["state": "checking"]
        notify("update", updateState)
        do { try p.run() } catch { finishUpdate(nil); return }
        DispatchQueue.global().async {
            let data = output.fileHandleForReading.readDataToEndOfFile()
            p.waitUntilExit()
            DispatchQueue.main.async {
                if self.updateCheck === p { self.finishUpdate(p.terminationStatus == 0 ? data : nil) }
            }
        }
    }
    private func finishUpdate(_ data: Data?) {
        updateCheck = nil
        releaseURL = nil
        updateItem.title = "检查更新…"
        updateState = ["state":"error", "message":"暂时无法检查更新，请稍后重试。"]
        if let data = data, let result = try? JSONSerialization.jsonObject(with: data) as? [String:Any],
           let error = result["error"] as? String, let available = result["available"] as? Bool {
            if !error.isEmpty {
                updateState["message"] = error
            } else if !available {
                updateState = ["state":"current"]
            } else if let tag = result["tag"] as? String, let newer = result["version"] as? String,
                      tag.utf8.count <= 96, (tag == newer || tag == "v" + newer),
                      tag.range(of: #"\Av?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?\z"#, options: .regularExpression) != nil {
                releaseURL = URL(string: "https://github.com/vibecodingworks/screenmesh/releases/tag/" + tag)
                updateState = ["state":"available", "version":newer]
                updateItem.title = "查看新版本 " + newer
            }
        }
        notify("update", updateState)
        updateTimer?.invalidate()
        updateTimer = Timer.scheduledTimer(withTimeInterval: 24 * 60 * 60, repeats: false) { [weak self] _ in
            self?.checkUpdate()
        }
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
    private func startup(_ enabled: Bool? = nil) -> [String:Any] {
        let service = SMAppService.mainApp
        let previous = service.status
        var message = ""
        do {
            if enabled == true && (previous == .notRegistered || previous == .notFound) {
                try service.register()
            } else if enabled == false && (previous == .enabled || previous == .requiresApproval) {
                try service.unregister()
            }
        } catch {
            message = "无法更改登录项，请在系统设置中检查 ScreenMesh。"
        }
        let status = enabled == nil ? previous : service.status
        if status == .requiresApproval {
            message = "请在系统设置的「登录项」中允许 ScreenMesh 登录时打开。"
        } else if status == .notFound {
            message = "找不到登录项，请将 ScreenMesh 安装到「应用程序」后重试。"
        }
        return ["enabled": status == .enabled, "message": message, "needsApproval": status == .requiresApproval]
    }
    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
        guard message.frameInfo.isMainFrame, let command = message.body as? [String:Any],
              let op = command["op"] as? String else { return }
        switch op {
        case "ready":
            let saved = defaults.string(forKey: "target") ?? ""
            notify("config", ["version": version, "update": updateState,
                              "startup": startup(), "autoConnect": autoConnect,
                              "initial": !configured, "running": engine != nil,
                              "name": name, "high": high, "chip": chip, "allow": allow, "identity": keyName,
                              "target": saved, "activeTarget": engine == nil ? "" : target])
            if !configured { configured = true; checkUpdate() }
        case "checkUpdate": checkUpdate()
        case "openRelease":
            if let url = releaseURL { NSWorkspace.shared.open(url) }
        case "startup":
            notify("startup", startup(command["enabled"] as? Bool))
        case "startupSettings":
            SMAppService.openSystemSettingsLoginItems()
        case "autoConnect":
            if let enabled = command["enabled"] as? Bool {
                autoConnect = enabled && !(defaults.string(forKey: "target") ?? "").isEmpty
                defaults.set(autoConnect, forKey: "autoConnect")
            }
            notify("autoConnect", autoConnect)
        case "join":
            guard engine == nil, let address = command["target"] as? String, !address.isEmpty else { return }
            target = address
            start(automatic: autoConnect && command["automatic"] as? Bool == true)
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
                setStatus("中转机在线")
                defaults.set(target, forKey: "target")
                defaults.set(identity, forKey: "identity")
            }
            online = true
        case "open", "openRDP":
            if let address = value as? String { prepareDesktop(address, rdp: kind == "openRDP") }
        case "error": hadError = true
        case "reconnect": online = false; setStatus("正在重连"); clearDesktop()
        case "ended": clearDesktop()
        default: break
        }
    }
    private func start(automatic: Bool) {
        let p = Process(), stdin = Pipe(), stdout = Pipe()
        engine = p
        setStatus("正在连接")
        input = stdin
        hadError = false
        p.standardInput = stdin
        p.standardOutput = stdout
        // The engine classifies SSH failures and reports them via JSON on both platforms.
        p.standardError = FileHandle.nullDevice
        p.executableURL = engineURL
        p.arguments = ["join", target, name, chip, allow ? "yes" : "no"]
        var env = ProcessInfo.processInfo.environment
        env["SCREENMESH_SSH_IDENTITY"] = identity
        env["SCREENMESH_AUTO_CONNECT"] = automatic ? "1" : "0"
        p.environment = env
        do { try p.run() } catch { notify("error", "无法启动网络组件。"); leave(); return }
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
        setStatus("未连接")
        clearDesktop()
        notify("left", true)
    }
    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { false }
    func applicationWillTerminate(_ notification: Notification) {
        updateTimer?.invalidate()
        if let p = updateCheck, p.isRunning { p.terminate() }
        updateCheck = nil
        leave()
        NSStatusBar.system.removeStatusItem(statusItem)
    }
}
