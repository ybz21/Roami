import Cocoa
import Foundation

final class MenuBarController: NSObject {
    private let service: ServiceController
    private let launchManager: LaunchAgentManager
    private let statusItem: NSStatusItem
    private let menu = NSMenu()

    private let statusHeader = NSMenuItem(title: "Roami · 初始化中", action: nil, keyEquivalent: "")
    private let urlHeader = NSMenuItem(title: "", action: nil, keyEquivalent: "")
    private let openItem = NSMenuItem(title: "打开控制台", action: #selector(openConsole), keyEquivalent: "o")
    private let copyLanItem = NSMenuItem(title: "复制局域网地址（手机访问）", action: #selector(copyLANURL), keyEquivalent: "c")
    private let startStopItem = NSMenuItem(title: "停止服务", action: #selector(toggleService), keyEquivalent: "")
    private let restartItem = NSMenuItem(title: "重启服务", action: #selector(restartService), keyEquivalent: "")
    private let logsItem = NSMenuItem(title: "查看运行日志…", action: #selector(openLogs), keyEquivalent: "")
    private let loginItem = NSMenuItem(title: "登录时自动启动", action: #selector(toggleLaunchAtLogin), keyEquivalent: "")
    private let installCLIItem = NSMenuItem(title: "安装命令行工具（roami）…", action: #selector(installCLI), keyEquivalent: "")
    private let dataDirItem = NSMenuItem(title: "打开数据目录（~/.roami）", action: #selector(openDataDir), keyEquivalent: "")
    private let versionItem = NSMenuItem(title: "", action: nil, keyEquivalent: "")
    private let quitItem = NSMenuItem(title: "退出 Roami", action: #selector(quitApp), keyEquivalent: "q")

    private var lastState: ServiceState = .stopped

    init(service: ServiceController, launchManager: LaunchAgentManager) {
        self.service = service
        self.launchManager = launchManager
        self.statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        super.init()

        if let button = statusItem.button {
            button.image = Self.makeTemplateIcon()
            button.toolTip = "Roami"
        }

        configureMenu()
        statusItem.menu = menu
        update(state: .stopped)
    }

    func update(state: ServiceState) {
        lastState = state
        switch state {
        case .stopped:
            statusHeader.title = "Roami · 已停止"
            urlHeader.isHidden = true
            openItem.isEnabled = false
            copyLanItem.isEnabled = false
            startStopItem.title = "启动服务"
            startStopItem.isEnabled = true
            restartItem.isEnabled = false
        case .preparing:
            statusHeader.title = "Roami · 准备离线 Python 环境中…"
            urlHeader.isHidden = true
            openItem.isEnabled = false
            copyLanItem.isEnabled = false
            startStopItem.title = "停止服务"
            startStopItem.isEnabled = true
            restartItem.isEnabled = false
        case .starting:
            statusHeader.title = "Roami · 启动中…"
            urlHeader.isHidden = true
            openItem.isEnabled = false
            copyLanItem.isEnabled = false
            startStopItem.title = "停止服务"
            startStopItem.isEnabled = true
            restartItem.isEnabled = false
        case let .running(localURL, lanURL):
            statusHeader.title = "Roami · 运行中"
            urlHeader.title = lanURL ?? localURL
            urlHeader.isHidden = false
            openItem.isEnabled = true
            copyLanItem.isEnabled = (lanURL != nil)
            startStopItem.title = "停止服务"
            startStopItem.isEnabled = true
            restartItem.isEnabled = true
        case let .failed(message):
            statusHeader.title = "Roami · 异常"
            urlHeader.title = message
            urlHeader.isHidden = false
            openItem.isEnabled = false
            copyLanItem.isEnabled = false
            startStopItem.title = "重新启动"
            startStopItem.isEnabled = true
            restartItem.isEnabled = true
        }
        loginItem.state = launchManager.isEnabled ? .on : .off
    }

    private func configureMenu() {
        for item in [openItem, copyLanItem, startStopItem, restartItem, logsItem, loginItem, installCLIItem, dataDirItem, quitItem] {
            item.target = self
        }
        statusHeader.isEnabled = false
        urlHeader.isEnabled = false
        versionItem.isEnabled = false
        versionItem.title = "版本 \(service.versionLabel)"

        menu.addItem(statusHeader)
        menu.addItem(urlHeader)
        menu.addItem(NSMenuItem.separator())
        menu.addItem(openItem)
        menu.addItem(copyLanItem)
        menu.addItem(NSMenuItem.separator())
        menu.addItem(startStopItem)
        menu.addItem(restartItem)
        menu.addItem(logsItem)
        menu.addItem(NSMenuItem.separator())
        menu.addItem(loginItem)
        menu.addItem(installCLIItem)
        menu.addItem(dataDirItem)
        menu.addItem(NSMenuItem.separator())
        menu.addItem(versionItem)
        menu.addItem(quitItem)
    }

    @objc private func openConsole() {
        let urls = service.currentURLs()
        if let url = URL(string: urls.local) {
            NSWorkspace.shared.open(url)
        }
    }

    @objc private func copyLANURL() {
        guard let lan = service.currentURLs().lan else { return }
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(lan, forType: .string)
    }

    @objc private func toggleService() {
        switch lastState {
        case .stopped, .failed:
            service.start()
        case .preparing, .starting, .running:
            service.stop()
        }
    }

    @objc private func restartService() {
        service.restart()
    }

    @objc private func openLogs() {
        if !FileManager.default.fileExists(atPath: service.logFile.path) {
            try? FileManager.default.createDirectory(at: service.dataRoot, withIntermediateDirectories: true)
            FileManager.default.createFile(atPath: service.logFile.path, contents: nil)
        }
        NSWorkspace.shared.open(service.logFile)
    }

    @objc private func toggleLaunchAtLogin() {
        let next = !launchManager.isEnabled
        do {
            try launchManager.setEnabled(next)
            loginItem.state = next ? .on : .off
        } catch {
            showAlert(title: "无法修改开机自启设置", message: error.localizedDescription)
        }
    }

    @objc private func installCLI() {
        do {
            let binDir = try launchManager.installCLI(roamiBinary: service.roamiBinary, roamiTermBinary: service.roamiTermBinary)
            showAlert(
                title: "已安装命令行工具",
                message: "已将 roami 与 roami-term 软链至 \(binDir.path)。\n若终端找不到命令，请在 ~/.zshrc 中添加：\nexport PATH=\"\(binDir.path):$PATH\""
            )
        } catch {
            showAlert(title: "安装命令行工具失败", message: error.localizedDescription)
        }
    }

    @objc private func openDataDir() {
        try? FileManager.default.createDirectory(at: service.dataRoot, withIntermediateDirectories: true)
        NSWorkspace.shared.open(service.dataRoot)
    }

    @objc private func quitApp() {
        service.stop {
            NSApp.terminate(nil)
        }
    }

    private func showAlert(title: String, message: String) {
        NSApp.activate(ignoringOtherApps: true)
        let alert = NSAlert()
        alert.messageText = title
        alert.informativeText = message
        alert.addButton(withTitle: "好")
        alert.runModal()
    }

    private static func makeTemplateIcon() -> NSImage {
        let size = NSSize(width: 18, height: 18)
        let image = NSImage(size: size, flipped: false) { _ in
            NSColor.black.setStroke()
            let rect = NSBezierPath(roundedRect: NSRect(x: 1.5, y: 2.5, width: 15, height: 13), xRadius: 2.5, yRadius: 2.5)
            rect.lineWidth = 1.5
            rect.stroke()

            let prompt = NSBezierPath()
            prompt.move(to: NSPoint(x: 5.0, y: 11.2))
            prompt.line(to: NSPoint(x: 7.8, y: 9.0))
            prompt.line(to: NSPoint(x: 5.0, y: 6.8))
            prompt.move(to: NSPoint(x: 9.5, y: 6.8))
            prompt.line(to: NSPoint(x: 13.0, y: 6.8))
            prompt.lineWidth = 1.5
            prompt.lineCapStyle = .round
            prompt.lineJoinStyle = .round
            prompt.stroke()
            return true
        }
        image.isTemplate = true
        return image
    }
}
