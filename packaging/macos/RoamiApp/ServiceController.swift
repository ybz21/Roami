import Cocoa
import CryptoKit
import Darwin
import Foundation

enum ServiceState: Equatable {
    case stopped
    case preparing
    case starting
    case running(localURL: String, lanURL: String?)
    case failed(message: String)
}

final class ServiceController {
    var onStateChange: ((ServiceState) -> Void)?

    private let queue = DispatchQueue(label: "io.roami.desktop.service")
    private var process: Process?
    private var shouldRun = false
    private var state: ServiceState = .stopped {
        didSet {
            let current = state
            DispatchQueue.main.async { [weak self] in
                self?.onStateChange?(current)
            }
        }
    }

    let bundleRoot: URL
    let roamiBinary: URL
    let roamiTermBinary: URL
    let runtimeDir: URL
    let venvDir: URL
    let dataRoot: URL
    let logFile: URL
    let versionLabel: String

    init() {
        let resources = Bundle.main.resourceURL ?? Bundle.main.bundleURL.appendingPathComponent("Contents/Resources")
        self.bundleRoot = resources.appendingPathComponent("bundle", isDirectory: true)
        self.roamiBinary = bundleRoot.appendingPathComponent("bin/roami")
        self.roamiTermBinary = bundleRoot.appendingPathComponent("bin/roami-term")
        self.runtimeDir = bundleRoot.appendingPathComponent("runtime", isDirectory: true)

        let home = FileManager.default.homeDirectoryForCurrentUser
        self.dataRoot = home.appendingPathComponent(".roami", isDirectory: true)
        self.logFile = dataRoot.appendingPathComponent("roami.log")

        let shortVersion = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "dev"
        self.versionLabel = shortVersion

        let appSupport = home.appendingPathComponent("Library/Application Support/Roami/venv", isDirectory: true)
        let slot = ServiceController.computeVenvSlot(bundleRoot: bundleRoot, version: shortVersion)
        self.venvDir = appSupport.appendingPathComponent(slot, isDirectory: true)
    }

    var isTranslocated: Bool {
        Bundle.main.bundlePath.contains("/AppTranslocation/")
    }

    func start() {
        queue.async { [weak self] in
            guard let self else { return }
            if self.process?.isRunning == true { return }
            self.shouldRun = true
            self.bootstrapAndLaunch()
        }
    }

    func stop(completion: (() -> Void)? = nil) {
        queue.async { [weak self] in
            guard let self else {
                DispatchQueue.main.async { completion?() }
                return
            }
            self.shouldRun = false
            self.terminateRunningProcess()
            self.state = .stopped
            DispatchQueue.main.async { completion?() }
        }
    }

    func restart() {
        queue.async { [weak self] in
            guard let self else { return }
            self.shouldRun = false
            self.terminateRunningProcess()
            self.shouldRun = true
            self.bootstrapAndLaunch()
        }
    }

    func currentURLs() -> (local: String, lan: String?) {
        let (port, tls) = readWebConfig()
        let scheme = tls ? "https" : "http"
        let local = "\(scheme)://127.0.0.1:\(port)"
        let lan = detectLANIP().map { "\(scheme)://\($0):\(port)" }
        return (local, lan)
    }

    private func bootstrapAndLaunch() {
        do {
            try FileManager.default.createDirectory(at: dataRoot, withIntermediateDirectories: true)
            try FileManager.default.createDirectory(at: venvDir.deletingLastPathComponent(), withIntermediateDirectories: true)
        } catch {
            state = .failed(message: "无法创建数据目录：\(error.localizedDescription)")
            return
        }

        state = .preparing
        let setup = Process()
        setup.executableURL = roamiBinary
        setup.arguments = ["agent", "setup", "--runtime-dir", runtimeDir.path, "--venv-dir", venvDir.path]
        setup.environment = childEnvironment()
        let errPipe = Pipe()
        setup.standardError = errPipe
        setup.standardOutput = FileHandle.nullDevice
        do {
            try setup.run()
            setup.waitUntilExit()
        } catch {
            state = .failed(message: "初始化 Python 运行时失败：\(error.localizedDescription)")
            return
        }
        guard setup.terminationStatus == 0 else {
            let errText = String(data: errPipe.fileHandleForReading.readDataToEndOfFile(), encoding: .utf8) ?? ""
            appendLog("agent setup failed (\(setup.terminationStatus)): \(errText)\n")
            state = .failed(message: "离线 Python 环境准备失败，请查看日志")
            return
        }

        guard shouldRun else {
            state = .stopped
            return
        }

        state = .starting
        let proc = Process()
        proc.executableURL = roamiBinary
        proc.environment = childEnvironment()
        if !FileManager.default.fileExists(atPath: logFile.path) {
            FileManager.default.createFile(atPath: logFile.path, contents: nil)
        }
        if let handle = try? FileHandle(forWritingTo: logFile) {
            handle.seekToEndOfFile()
            proc.standardOutput = handle
            proc.standardError = handle
        }
        proc.terminationHandler = { [weak self] exited in
            guard let self else { return }
            self.queue.async {
                if self.process === exited {
                    self.process = nil
                }
                if self.shouldRun {
                    self.state = .failed(message: "服务意外退出（code \(exited.terminationStatus)）")
                } else {
                    self.state = .stopped
                }
            }
        }
        do {
            try proc.run()
            self.process = proc
        } catch {
            state = .failed(message: "启动 roami 失败：\(error.localizedDescription)")
            return
        }

        waitUntilReady(proc: proc)
    }

    private func waitUntilReady(proc: Process) {
        let deadline = Date().addingTimeInterval(45)
        while Date() < deadline && proc.isRunning && shouldRun {
            if probeInstalledStatus() {
                let urls = currentURLs()
                state = .running(localURL: urls.local, lanURL: urls.lan)
                openConsoleOnFirstLaunch(urlString: urls.local)
                return
            }
            Thread.sleep(forTimeInterval: 1.0)
        }
        if proc.isRunning && shouldRun {
            let urls = currentURLs()
            state = .running(localURL: urls.local, lanURL: urls.lan)
        }
    }

    private func probeInstalledStatus() -> Bool {
        let probe = Process()
        probe.executableURL = roamiBinary
        probe.arguments = ["agent", "installed-status"]
        probe.environment = childEnvironment()
        probe.standardOutput = FileHandle.nullDevice
        probe.standardError = FileHandle.nullDevice
        do {
            try probe.run()
            probe.waitUntilExit()
            return probe.terminationStatus == 0
        } catch {
            return false
        }
    }

    private func terminateRunningProcess() {
        guard let proc = process else { return }
        process = nil
        if proc.isRunning {
            kill(proc.processIdentifier, SIGTERM)
            let deadline = Date().addingTimeInterval(20)
            while proc.isRunning && Date() < deadline {
                Thread.sleep(forTimeInterval: 0.2)
            }
            if proc.isRunning {
                kill(proc.processIdentifier, SIGKILL)
            }
        }
    }

    private func openConsoleOnFirstLaunch(urlString: String) {
        let marker = dataRoot.appendingPathComponent(".macos-welcomed")
        guard !FileManager.default.fileExists(atPath: marker.path) else { return }
        FileManager.default.createFile(atPath: marker.path, contents: Data())
        if let url = URL(string: urlString) {
            DispatchQueue.main.async {
                NSWorkspace.shared.open(url)
            }
        }
    }

    private func childEnvironment() -> [String: String] {
        var env = ProcessInfo.processInfo.environment
        let binDir = bundleRoot.appendingPathComponent("bin").path
        let existingPath = env["PATH"] ?? "/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
        env["PATH"] = "\(binDir):/opt/homebrew/bin:/usr/local/bin:\(existingPath)"
        env["ROAMI_AGENT_RUNTIME"] = runtimeDir.path
        env["ROAMI_AGENT_VENV"] = venvDir.path
        return env
    }

    private func appendLog(_ message: String) {
        if let data = message.data(using: .utf8) {
            if !FileManager.default.fileExists(atPath: logFile.path) {
                FileManager.default.createFile(atPath: logFile.path, contents: data)
            } else if let handle = try? FileHandle(forWritingTo: logFile) {
                handle.seekToEndOfFile()
                handle.write(data)
                try? handle.close()
            }
        }
    }

    private func readWebConfig() -> (port: String, tls: Bool) {
        var port = "13579"
        var tls = true
        let configPath = dataRoot.appendingPathComponent("config.yaml")
        guard let content = try? String(contentsOf: configPath, encoding: .utf8) else {
            return (port, tls)
        }
        var inWeb = false
        for rawLine in content.split(whereSeparator: \.isNewline) {
            let line = String(rawLine)
            let trimmed = line.trimmingCharacters(in: .whitespaces)
            if trimmed.isEmpty || trimmed.hasPrefix("#") { continue }
            if !line.hasPrefix(" ") && !line.hasPrefix("\t") {
                inWeb = trimmed.hasPrefix("web:")
                continue
            }
            guard inWeb else { continue }
            if trimmed.hasPrefix("bind:") {
                let value = trimmed.dropFirst("bind:".count).trimmingCharacters(in: CharacterSet(charactersIn: " \"'"))
                if let lastColon = value.lastIndex(of: ":") {
                    let candidate = String(value[value.index(after: lastColon)...])
                    if !candidate.isEmpty { port = candidate }
                }
            } else if trimmed.hasPrefix("tls:") {
                let value = trimmed.dropFirst("tls:".count).trimmingCharacters(in: CharacterSet(charactersIn: " \"'")).lowercased()
                if ["false", "0", "no", "off"].contains(value) { tls = false }
                if ["true", "1", "yes", "on"].contains(value) { tls = true }
            }
        }
        return (port, tls)
    }

    private func detectLANIP() -> String? {
        var ifaddr: UnsafeMutablePointer<ifaddrs>?
        guard getifaddrs(&ifaddr) == 0, let first = ifaddr else { return nil }
        defer { freeifaddrs(ifaddr) }
        var fallback: String?
        for ptr in sequence(first: first, next: { $0.pointee.ifa_next }) {
            let flags = Int32(ptr.pointee.ifa_flags)
            guard (flags & IFF_UP) != 0, (flags & IFF_LOOPBACK) == 0,
                  let addr = ptr.pointee.ifa_addr, addr.pointee.sa_family == UInt8(AF_INET) else {
                continue
            }
            var host = [CChar](repeating: 0, count: Int(NI_MAXHOST))
            if getnameinfo(addr, socklen_t(addr.pointee.sa_len), &host, socklen_t(host.count), nil, 0, NI_NUMERICHOST) == 0 {
                let ip = String(cString: host)
                let name = String(cString: ptr.pointee.ifa_name)
                if name == "en0" || name == "en1" { return ip }
                if fallback == nil { fallback = ip }
            }
        }
        return fallback
    }

    private static func computeVenvSlot(bundleRoot: URL, version: String) -> String {
        let safeVersion = version.filter { $0.isLetter || $0.isNumber || $0 == "." || $0 == "-" || $0 == "_" }
        let manifestURL = bundleRoot.appendingPathComponent("manifest.json")
        if let data = try? Data(contentsOf: manifestURL), !data.isEmpty {
            let digest = SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined()
            return "\(safeVersion.isEmpty ? "bundle" : safeVersion)-\(digest.prefix(12))"
        }
        return safeVersion.isEmpty ? "bundle" : safeVersion
    }
}
