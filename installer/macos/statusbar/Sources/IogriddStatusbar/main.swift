// iogridd-statusbar: the menu bar icon of iogrid on macOS.
//
// The LaunchAgent io.iogrid.statusbar starts it in the desktop session. It says whether this
// Mac is connected with an account, and opens the page that does it, today or next week: each
// time with a new secret of the service (docs/adr/0011). "Quit" asks the service to stop and
// then ends this app. launchd starts the app again at the next login, and the service when the
// Mac starts.
//
// NSStatusItem and NSMenu are used on the main thread only. The socket (IPC.swift) is asked on
// a queue of its own, so a service that hangs does not freeze the menu.

import Cocoa

private func bundleVersionString() -> String {
    let info = Bundle.main.infoDictionary ?? [:]
    if let v = info["CFBundleShortVersionString"] as? String, !v.isEmpty {
        return v
    }
    return "dev"
}

/// How it is with this Mac.
private enum Connection {
    case unknown
    /// The program runs, and no account has this Mac.
    case missing
    case there
    /// The service does not answer.
    case stopped
}

final class IogriddStatusbarAppDelegate: NSObject, NSApplicationDelegate, NSMenuDelegate {
    private var statusItem: NSStatusItem!
    private var pageItem: NSMenuItem!
    private var connection = Connection.unknown {
        didSet { show() }
    }
    private let service = DispatchQueue(label: "org.iogrid.statusbar.service", qos: .userInitiated)

    func applicationDidFinishLaunching(_ notification: Notification) {
        // Status item with variable length so the icon's intrinsic width
        // is respected (vs `.squareLength`, which pins to 22pt).
        statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)

        if let button = statusItem.button {
            if let image = NSImage(systemSymbolName: "bolt.horizontal.circle",
                                   accessibilityDescription: "iogrid")
            {
                image.isTemplate = true
                button.image = image
                button.imagePosition = .imageLeading
            }
            button.toolTip = "iogrid"
        }

        statusItem.menu = buildMenu()
        show()
        look()
        // The page in the browser connects this Mac, and nobody tells this app.
        Timer.scheduledTimer(withTimeInterval: 20, repeats: true) { [weak self] _ in
            self?.look()
        }
    }

    private func buildMenu() -> NSMenu {
        let menu = NSMenu()
        menu.delegate = self
        // What cannot be done now is grey, as `show` says.
        menu.autoenablesItems = false

        pageItem = NSMenuItem(title: "", action: #selector(openPage(_:)), keyEquivalent: "")
        pageItem.target = self
        menu.addItem(pageItem)

        let openItem = NSMenuItem(
            title: "Open iogrid.org",
            action: #selector(openWebsite(_:)),
            keyEquivalent: ""
        )
        openItem.target = self
        menu.addItem(openItem)

        let aboutItem = NSMenuItem(
            title: "About iogrid \(bundleVersionString())",
            action: #selector(showAboutPanel(_:)),
            keyEquivalent: ""
        )
        aboutItem.target = self
        menu.addItem(aboutItem)

        menu.addItem(NSMenuItem.separator())

        // Not `NSApp.terminate(_:)`: that would only quit the menu bar app,
        // and who clicks "Quit iogrid" means the whole thing.
        let quitItem = NSMenuItem(
            title: "Quit iogrid",
            action: #selector(quitDaemon(_:)),
            keyEquivalent: "q"
        )
        quitItem.target = self
        menu.addItem(quitItem)

        return menu
    }

    /// Put the state into the menu, and next to the icon as long as something is left to do.
    private func show() {
        let (words, canOpen) = { () -> (String, Bool) in
            switch connection {
            case .unknown: return ("Looking at this Mac…", false)
            case .missing: return ("Not connected yet. Connect this Mac", true)
            case .there: return ("Choose what this Mac does for others", true)
            case .stopped: return ("iogrid does not run. It starts again with this Mac", false)
            }
        }()
        pageItem?.title = words
        pageItem?.isEnabled = canOpen
        var beside = ""
        if case .missing = connection { beside = "Connect" }
        if let button = statusItem?.button {
            button.title = button.image == nil && beside.isEmpty ? "io" : beside
        }
    }

    /// Ask the service whether this Mac is connected.
    private func look() {
        service.async { [weak self] in
            let now: Connection
            switch IogriddIPC.ask("status") {
            // The exit codes of `iogridd status`.
            case .success(let reply): now = reply.code == 4 ? .missing : reply.code == 0 ? .there : .stopped
            case .failure: now = .stopped
            }
            DispatchQueue.main.async { self?.connection = now }
        }
    }

    func menuWillOpen(_ menu: NSMenu) {
        look()
    }

    @objc private func openPage(_ sender: Any?) {
        service.async {
            let answer = IogriddIPC.ask("connect")
            DispatchQueue.main.async {
                switch answer {
                case .success(let reply):
                    // Not over `open`: everybody on this Mac can read a command line.
                    if let words = reply.said.first, let address = URL(string: words) {
                        NSWorkspace.shared.open(address)
                    }
                case .failure(let why):
                    let alert = NSAlert()
                    alert.messageText = "The page does not open"
                    alert.informativeText = "\(why)"
                    NSApp.activate(ignoringOtherApps: true)
                    alert.runModal()
                }
            }
        }
    }

    @objc private func openWebsite(_ sender: Any?) {
        NSWorkspace.shared.open(URL(string: "https://iogrid.org/provider")!)
    }

    @objc private func showAboutPanel(_ sender: Any?) {
        NSApp.activate(ignoringOtherApps: true)
        NSApp.orderFrontStandardAboutPanel(sender)
    }

    @objc private func quitDaemon(_ sender: Any?) {
        service.async {
            // Into the log of the LaunchAgent.
            switch IogriddIPC.ask("quit") {
            case .success: fputs("[iogridd-statusbar] iogridd stops\n", stderr)
            case .failure(let why): fputs("[iogridd-statusbar] iogridd was not stopped: \(why)\n", stderr)
            }
            // Also without an answer: whoever clicks this wants it gone.
            DispatchQueue.main.async { NSApp.terminate(nil) }
        }
    }
}

let app = NSApplication.shared
let delegate = IogriddStatusbarAppDelegate()
app.delegate = delegate
// Accessory activation policy: menu-bar item, no Dock icon, no app
// switcher entry. Same as `LSUIElement` in Info.plist.
app.setActivationPolicy(.accessory)
app.run()
