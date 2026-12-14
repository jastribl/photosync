// Photosync menu bar launcher.
//
// Resident menu bar app, server off by default: launching this
// app only puts the icon in the menu bar (outline = stopped);
// the Photosync server does NOT start until Start is chosen
// from the menu, which starts it and opens the browser. Stop
// kills the server and the icon stays resident; Quit stops an
// owned server and exits the menu bar app. The web UI's Quit
// button works too — the icon flips to stopped when the child
// exits or the health check stops answering. Enable Launch at
// Login (default off) to have the icon always present.
//
// Built on the Mac with macos/build-app.sh (swiftc, ad-hoc
// signed). This file is AppKit (NSStatusItem), not SwiftUI, so it
// builds with any recent Xcode command-line tools.

import AppKit
import Foundation
import ServiceManagement

final class AppDelegate: NSObject, NSApplicationDelegate {
    private var statusItem: NSStatusItem!
    private var child: Process?
    private var healthTimer: Timer?
    private var serverRunning = false
    private var externalRunning = false

    private let port = ProcessInfo.processInfo.environment["PHOTOSYNC_PORT"] ?? "8768"
    private var baseURL: URL { URL(string: "http://127.0.0.1:\(port)")! }
    private var logURL: URL {
        FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/Logs/Photosync.log")
    }

    // MARK: - Repo location

    private func repoURL() -> URL? {
        let fm = FileManager.default
        if let env = ProcessInfo.processInfo.environment["PHOTOSYNC_HOME"], fm.fileExists(atPath: env) {
            return URL(fileURLWithPath: env)
        }
        // Path stamped into the bundle by build-app.sh.
        if let stamped = Bundle.main.url(forResource: "repo-path", withExtension: "txt"),
           let text = try? String(contentsOf: stamped, encoding: .utf8) {
            let path = text.trimmingCharacters(in: .whitespacesAndNewlines)
            if fm.fileExists(atPath: path) { return URL(fileURLWithPath: path) }
        }
        let home = fm.homeDirectoryForCurrentUser.path
        for candidate in ["\(home)/workspace/repos/photosync", "\(home)/photosync",
                          "\(home)/Developer/photosync", "\(home)/repos/photosync"] {
            if fm.fileExists(atPath: candidate) { return URL(fileURLWithPath: candidate) }
        }
        return nil
    }

    // MARK: - Lifecycle

    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.setActivationPolicy(.accessory)
        statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        rebuildMenu()
        updateIcon()
        // Resident only: do not start the server or open the
        // browser on launch. Just reflect a server that is
        // already running elsewhere, if any; Start in the menu
        // is the single entry point that starts it on demand.
        checkHealth { [weak self] running in
            guard let self else { return }
            self.externalRunning = running && self.child == nil
            self.serverRunning = running
            self.updateIcon()
            self.rebuildMenu()
            self.rescheduleHealthPoll()
        }
        rescheduleHealthPoll()
    }

    // Health poll cadence: every 2s while the server is running
    // or starting (child spawned, health not answering yet), so
    // the icon/menu track Stop/Quit promptly; every 10s while
    // stopped, so resident / launch-at-login mode is as light
    // as possible — it only needs to notice a server started
    // elsewhere. State changes reschedule immediately, so
    // starting never waits out a slow interval.
    private func rescheduleHealthPoll() {
        healthTimer?.invalidate()
        let interval: TimeInterval = (serverRunning || child != nil) ? 2 : 10
        healthTimer = Timer.scheduledTimer(withTimeInterval: interval, repeats: false) { [weak self] _ in
            self?.pollHealth()
        }
    }

    func applicationWillTerminate(_ notification: Notification) {
        // Quitting the menu bar app stops the server it owns.
        child?.terminate()
    }

    // MARK: - Server control

    private func startServer(openBrowser: Bool) {
        guard child == nil else { return }
        guard let repo = repoURL() else {
            alert("Could not find the photosync repo. Rebuild with 'make app' from the repo, or set PHOTOSYNC_HOME.")
            return
        }
        let binary = repo.appendingPathComponent("bin/photosync")
        if !FileManager.default.isExecutableFile(atPath: binary.path) {
            if !buildBinary(in: repo) { return }
        }
        try? FileManager.default.createDirectory(
            at: logURL.deletingLastPathComponent(), withIntermediateDirectories: true)
        if !FileManager.default.fileExists(atPath: logURL.path) {
            FileManager.default.createFile(atPath: logURL.path, contents: nil)
        }
        guard let logHandle = try? FileHandle(forWritingTo: logURL) else {
            alert("Could not open the log file at \(logURL.path).")
            return
        }
        logHandle.seekToEndOfFile()

        let process = Process()
        process.executableURL = binary
        // --no-open: the server must not open the page itself;
        // this app opens it once the health check passes.
        // Without it both opened it and Start made two tabs.
        process.arguments = ["--port", port, "--no-open"]
        process.currentDirectoryURL = repo
        process.standardOutput = logHandle
        process.standardError = logHandle
        process.terminationHandler = { [weak self] _ in
            DispatchQueue.main.async {
                guard let self else { return }
                self.child = nil
                self.serverRunning = false
                self.externalRunning = false
                self.updateIcon()
                self.rebuildMenu()
                self.rescheduleHealthPoll()
            }
        }
        do {
            try process.run()
            child = process
            externalRunning = false
            serverRunning = true
            updateIcon()
            rebuildMenu()
            rescheduleHealthPoll()
            if openBrowser { waitForHealthThenOpen(attempts: 50) }
        } catch {
            alert("Could not start Photosync: \(error.localizedDescription)")
        }
    }

    private func buildBinary(in repo: URL) -> Bool {
        // GUI apps get a minimal PATH; look where Go usually lives.
        let candidates = ["/opt/homebrew/bin/go", "/usr/local/bin/go", "/usr/bin/go"]
        guard let go = candidates.first(where: { FileManager.default.isExecutableFile(atPath: $0) }) else {
            alert("bin/photosync is missing and Go was not found. Run 'make build_all' in \(repo.path) first.")
            return false
        }
        try? FileManager.default.createDirectory(
            at: repo.appendingPathComponent("bin"), withIntermediateDirectories: true)
        let build = Process()
        build.executableURL = URL(fileURLWithPath: go)
        build.arguments = ["build", "-o", "bin/photosync", "cmd/photosync/main.go"]
        build.currentDirectoryURL = repo
        do {
            try build.run()
            build.waitUntilExit()
        } catch {
            alert("Building Photosync failed: \(error.localizedDescription)")
            return false
        }
        if build.terminationStatus != 0 {
            alert("Building Photosync failed. Run 'make build_all' in \(repo.path) to see the error.")
            return false
        }
        return true
    }

    private func stopServer() {
        if let child {
            child.terminate() // SIGTERM: graceful, same as Ctrl-C
        } else if externalRunning {
            // Started elsewhere (e.g. terminal): ask it to
            // stop through the same endpoint the web Quit uses.
            var request = URLRequest(url: baseURL.appendingPathComponent("api/shutdown"))
            request.httpMethod = "POST"
            request.setValue("1", forHTTPHeaderField: "X-Photosync-Quit")
            URLSession.shared.dataTask(with: request).resume()
        }
    }

    // MARK: - Health

    private func checkHealth(_ completion: @escaping (Bool) -> Void) {
        var request = URLRequest(url: baseURL.appendingPathComponent("api/health"))
        request.timeoutInterval = 2
        URLSession.shared.dataTask(with: request) { data, _, _ in
            var running = false
            if let data,
               let body = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
               (body["app"] as? String) == "photosync" {
                running = true
            }
            DispatchQueue.main.async { completion(running) }
        }.resume()
    }

    private func pollHealth() {
        checkHealth { [weak self] running in
            guard let self else { return }
            let wasRunning = self.serverRunning
            // An owned child counts as running while it boots,
            // before the health endpoint answers.
            self.serverRunning = running || self.child != nil
            self.externalRunning = running && self.child == nil
            if self.serverRunning != wasRunning {
                self.updateIcon()
                self.rebuildMenu()
            }
            self.rescheduleHealthPoll()
        }
    }

    private func waitForHealthThenOpen(attempts: Int) {
        checkHealth { [weak self] running in
            guard let self else { return }
            if running {
                NSWorkspace.shared.open(self.baseURL)
            } else if attempts > 0 {
                DispatchQueue.main.asyncAfter(deadline: .now() + 0.3) {
                    self.waitForHealthThenOpen(attempts: attempts - 1)
                }
            }
        }
    }

    // MARK: - Menu

    private func updateIcon() {
        guard let button = statusItem.button else { return }
        let symbol = serverRunning ? "camera.fill" : "camera"
        if let image = NSImage(systemSymbolName: symbol, accessibilityDescription: "Photosync") {
            image.isTemplate = true
            button.image = image
            button.title = ""
        } else {
            button.image = nil
            button.title = serverRunning ? "PS●" : "PS○"
        }
        button.toolTip = serverRunning ? "Photosync running on port \(port)" : "Photosync stopped"
    }

    private func rebuildMenu() {
        let menu = NSMenu()
        let status = NSMenuItem(
            title: serverRunning ? "Photosync running (port \(port))" : "Photosync stopped",
            action: nil, keyEquivalent: "")
        status.isEnabled = false
        menu.addItem(status)
        menu.addItem(.separator())

        if serverRunning {
            let open = NSMenuItem(title: "Open Photosync", action: #selector(openClicked), keyEquivalent: "o")
            open.target = self
            menu.addItem(open)

            let stop = NSMenuItem(title: "Stop Photosync", action: #selector(stopClicked), keyEquivalent: "")
            stop.target = self
            menu.addItem(stop)
        } else {
            // Single entry point while stopped: Start launches
            // the server and opens the browser. No separate
            // Open item until it is running.
            let start = NSMenuItem(title: "Start Photosync", action: #selector(startClicked), keyEquivalent: "o")
            start.target = self
            menu.addItem(start)
        }

        let logs = NSMenuItem(title: "View Logs", action: #selector(logsClicked), keyEquivalent: "l")
        logs.target = self
        menu.addItem(logs)
        menu.addItem(.separator())

        if #available(macOS 13.0, *) {
            let login = NSMenuItem(
                title: "Launch at Login", action: #selector(loginClicked), keyEquivalent: "")
            login.target = self
            login.state = SMAppService.mainApp.status == .enabled ? .on : .off
            menu.addItem(login)
            menu.addItem(.separator())
        }

        // Quitting the menu bar app also stops the server it owns
        // (applicationWillTerminate); Stop alone leaves the icon
        // resident with the server off.
        let quit = NSMenuItem(title: "Quit Photosync", action: #selector(quitClicked), keyEquivalent: "q")
        quit.target = self
        menu.addItem(quit)

        statusItem.menu = menu
    }

    @objc private func openClicked() { NSWorkspace.shared.open(baseURL) }
    @objc private func startClicked() { startServer(openBrowser: true) }
    @objc private func stopClicked() { stopServer() }
    @objc private func logsClicked() { NSWorkspace.shared.open(logURL) }
    @objc private func quitClicked() { NSApp.terminate(nil) }

    @objc private func loginClicked() {
        guard #available(macOS 13.0, *) else { return }
        do {
            if SMAppService.mainApp.status == .enabled {
                try SMAppService.mainApp.unregister()
            } else {
                try SMAppService.mainApp.register()
            }
        } catch {
            alert("Could not change launch-at-login: \(error.localizedDescription)")
        }
        rebuildMenu()
    }

    private func alert(_ message: String) {
        let alert = NSAlert()
        alert.messageText = "Photosync"
        alert.informativeText = message
        alert.runModal()
    }
}

let app = NSApplication.shared
let delegate = AppDelegate()
app.delegate = delegate
app.run()
