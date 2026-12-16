import Cocoa
import Foundation

final class AppDelegate: NSObject, NSApplicationDelegate {
    private let service = ServiceController()
    private let launchManager = LaunchAgentManager()
    private var menuBar: MenuBarController?

    func applicationDidFinishLaunching(_ notification: Notification) {
        // Prevent duplicate menu bar instances.
        if let bundleID = Bundle.main.bundleIdentifier {
            let running = NSRunningApplication.runningApplications(withBundleIdentifier: bundleID)
            if running.count > 1 {
                NSApp.terminate(nil)
                return
            }
        }

        let controller = MenuBarController(service: service, launchManager: launchManager)
        self.menuBar = controller
        service.onStateChange = { state in
            controller.update(state: state)
        }

        if service.isTranslocated {
            NSApp.activate(ignoringOtherApps: true)
            let alert = NSAlert()
            alert.messageText = "请先将 Roami 移至「应用程序」文件夹"
            alert.informativeText = "当前 Roami 正从临时隔离路径运行，请将其拖入 /Applications 后重新打开。"
            alert.addButton(withTitle: "退出")
            alert.runModal()
            NSApp.terminate(nil)
            return
        }

        if launchManager.hasLegacyInstallShService {
            NSApp.activate(ignoringOtherApps: true)
            let alert = NSAlert()
            alert.messageText = "检测到旧版 launchd 常驻服务"
            alert.informativeText = "本机存在 ~/Library/LaunchAgents/com.roami.console.plist，可能与 Roami.app 占用相同端口。建议先执行 launchctl unload 停用旧服务。"
            alert.addButton(withTitle: "继续启动")
            alert.runModal()
        }

        service.start()
    }

    func applicationWillTerminate(_ notification: Notification) {
        let group = DispatchGroup()
        group.enter()
        service.stop { group.leave() }
        _ = group.wait(timeout: .now() + 5)
    }
}

let app = NSApplication.shared
app.setActivationPolicy(.accessory)
let delegate = AppDelegate()
app.delegate = delegate
app.run()
