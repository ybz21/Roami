import Cocoa
import Foundation

final class LaunchAgentManager {
    private let label = "io.roami.desktop"
    private let legacyLabel = "com.roami.console"

    private var launchAgentsDir: URL {
        FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Library/LaunchAgents", isDirectory: true)
    }

    private var plistURL: URL {
        launchAgentsDir.appendingPathComponent("\(label).plist")
    }

    var hasLegacyInstallShService: Bool {
        FileManager.default.fileExists(atPath: launchAgentsDir.appendingPathComponent("\(legacyLabel).plist").path)
    }

    var isEnabled: Bool {
        FileManager.default.fileExists(atPath: plistURL.path)
    }

    func setEnabled(_ enabled: Bool) throws {
        if enabled {
            try FileManager.default.createDirectory(at: launchAgentsDir, withIntermediateDirectories: true)
            let executable = Bundle.main.executablePath ?? "/Applications/Roami.app/Contents/MacOS/Roami"
            let plist: [String: Any] = [
                "Label": label,
                "ProgramArguments": [executable],
                "RunAtLoad": true,
                "KeepAlive": false,
            ]
            let data = try PropertyListSerialization.data(fromPropertyList: plist, format: .xml, options: 0)
            try data.write(to: plistURL, options: .atomic)
        } else if FileManager.default.fileExists(atPath: plistURL.path) {
            try FileManager.default.removeItem(at: plistURL)
        }
    }

    func installCLI(roamiBinary: URL, roamiTermBinary: URL) throws -> URL {
        let binDir = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".local/bin", isDirectory: true)
        try FileManager.default.createDirectory(at: binDir, withIntermediateDirectories: true)

        try replaceSymlink(at: binDir.appendingPathComponent("roami"), destination: roamiBinary)
        try replaceSymlink(at: binDir.appendingPathComponent("roam"), destination: roamiBinary)
        if FileManager.default.fileExists(atPath: roamiTermBinary.path) {
            try replaceSymlink(at: binDir.appendingPathComponent("roami-term"), destination: roamiTermBinary)
        }
        return binDir
    }

    private func replaceSymlink(at linkURL: URL, destination: URL) throws {
        let fm = FileManager.default
        if fm.fileExists(atPath: linkURL.path) || (try? fm.attributesOfItem(atPath: linkURL.path)) != nil {
            try fm.removeItem(at: linkURL)
        }
        try fm.createSymbolicLink(at: linkURL, withDestinationURL: destination)
    }
}
