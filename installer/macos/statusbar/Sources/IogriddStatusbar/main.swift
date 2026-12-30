// iogridd-statusbar: the menu bar icon of iogrid on macOS.
//
// The LaunchAgent io.iogrid.statusbar starts it in the desktop session. It says whether this
// Mac is connected with an account, and opens the page that does it, today or next week: each
// time with a new secret of the service (docs/adr/0011). It shows whose the Mac is and what it
// does for others, and says when that is not what the person has seen here the last time:
// another program in his account can have changed it. It also opens the page of the service on
// this Mac, "What this Mac does", without the Terminal. When there is a new version of iogrid, it
// says so and lets him take it (docs/adr/0012). "Quit" asks the service to stop and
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
    private var changedItem: NSMenuItem!
    private var accountItem: NSMenuItem!
    private var servicesItem: NSMenuItem!
    private var pageItem: NSMenuItem!
    private var whatItem: NSMenuItem!
    private var helpItem: NSMenuItem!
    private var updateItem: NSMenuItem!
    private var connection = Connection.unknown
    /// The account and what is on, as `IogriddIPC.Reply.machine`. Empty: this Mac is not connected.
    private var machine: [String]?
    private var hasPage = false
    private var update: IogriddIPC.Update?
    /// Asks once by itself whether this Mac may do AI work.
    private var question: Question?
    /// What of that the person has seen in this menu.
    private var seen: [String]? {
        get { UserDefaults.standard.stringArray(forKey: "seen") }
        set { UserDefaults.standard.set(newValue, forKey: "seen") }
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
        question = Question(service: service)
    }

    private func buildMenu() -> NSMenu {
        let menu = NSMenu()
        menu.delegate = self
        // What cannot be done now is grey, as `show` says.
        menu.autoenablesItems = false

        // These three only say something.
        changedItem = NSMenuItem(title: "Changed since you last looked here:", action: nil, keyEquivalent: "")
        accountItem = NSMenuItem(title: "", action: nil, keyEquivalent: "")
        servicesItem = NSMenuItem(title: "", action: nil, keyEquivalent: "")
        for item in [changedItem!, accountItem!, servicesItem!] {
            item.isEnabled = false
            menu.addItem(item)
        }

        pageItem = NSMenuItem(title: "", action: #selector(openPage(_:)), keyEquivalent: "")
        pageItem.target = self
        menu.addItem(pageItem)

        whatItem = NSMenuItem(title: "", action: #selector(openWhat(_:)), keyEquivalent: "")
        whatItem.target = self
        menu.addItem(whatItem)

        // The app on the iPhone sends people to exactly this name.
        helpItem = NSMenuItem(title: "Help with signing in…", action: #selector(openHelp(_:)), keyEquivalent: "")
        helpItem.target = self
        menu.addItem(helpItem)

        updateItem = NSMenuItem(title: "", action: #selector(takeUpdate(_:)), keyEquivalent: "")
        updateItem.target = self
        menu.addItem(updateItem)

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

        // Not for an older service, and not before this Mac is connected: there is no such page.
        let noPage = !hasPage || machine?.isEmpty ?? true
        whatItem?.isHidden = noPage
        helpItem?.isHidden = noPage
        let used = machine?.dropFirst().contains { ["programs", "help"].contains($0) } ?? false
        whatItem?.title = used ? "What this Mac does…" : "New: voice and help with signing in…"

        let account = machine?.first ?? ""
        let on = IogriddIPC.services.filter { machine?.dropFirst().contains($0.0) == true }.map { $0.1 }
        accountItem?.title = "Account: \(account)"
        accountItem?.isHidden = account.isEmpty
        servicesItem?.title = "For others: \(on.isEmpty ? "nothing" : on.joined(separator: ", "))"
        servicesItem?.isHidden = machine?.isEmpty ?? true
        let changed = machine != nil && seen != nil && machine != seen
        changedItem?.isHidden = !changed

        updateItem?.isHidden = update == nil
        if let update = update {
            let words = update.words.count > 90 ? update.words.prefix(88) + "…" : update.words[...]
            updateItem?.title = update.can ? "Update iogrid to \(update.version) now" : String(words)
            updateItem?.toolTip = update.words
            updateItem?.isEnabled = update.can
        }

        var beside = changed ? "Changed" : update?.can == true ? "Update" : ""
        if case .missing = connection { beside = "Connect" }
        if let button = statusItem?.button {
            button.title = button.image == nil && beside.isEmpty ? "io" : beside
        }
    }

    /// Ask the service whether this Mac is connected.
    private func look() {
        service.async { [weak self] in
            var now = Connection.stopped
            var machine: [String]?
            var update: IogriddIPC.Update?
            var hasPage = false
            if case .success(let reply) = IogriddIPC.ask("status") {
                // The exit codes of `iogridd status`.
                (update, hasPage) = (reply.update, reply.hasPage)
                switch reply.code {
                case 0: (now, machine) = (.there, reply.machine)
                case 4: (now, machine) = (.missing, [])
                default: break
                }
            }
            DispatchQueue.main.async { [now, machine, hasPage, update] in
                guard let self = self else { return }
                self.connection = now
                self.machine = machine
                self.hasPage = hasPage
                self.update = update
                // The first time there is nothing to compare it with.
                if self.seen == nil { self.seen = machine }
                self.show()
            }
        }
    }

    func menuWillOpen(_ menu: NSMenu) {
        look()
    }

    func menuDidClose(_ menu: NSMenu) {
        if let machine = machine { seen = machine }
        show()
    }

    @objc private func openPage(_ sender: Any?) {
        service.async {
            let answer = IogriddIPC.ask("connect")
            DispatchQueue.main.async {
                switch answer {
                case .success(let reply):
                    // Not over `open`: everybody on this Mac can read a command line.
                    // And nothing but our own page: a `file:` would start a program in the
                    // account of this person.
                    if let words = reply.said.first, words.hasPrefix("https://iogrid.org/connect#"),
                       let address = URL(string: words)
                    {
                        NSWorkspace.shared.open(address)
                    } else {
                        Self.say("The page does not open", "iogridd did not answer with a page of iogrid.org.")
                    }
                case .failure(let why):
                    Self.say("The page does not open", "\(why)")
                }
            }
        }
    }

    @objc private func openWhat(_ sender: Any?) {
        openServices(atSignIn: false)
    }

    @objc private func openHelp(_ sender: Any?) {
        openServices(atSignIn: true)
    }

    private func openServices(atSignIn: Bool) {
        IogriddIPC.openServices(atSignIn: atSignIn) { why in
            DispatchQueue.main.async { Self.say("The page does not open", why) }
        }
    }

    @objc private func takeUpdate(_ sender: Any?) {
        service.async { [weak self] in
            let answer = IogriddIPC.ask("update")
            DispatchQueue.main.async {
                switch answer {
                case .success(let reply): Self.say("Update iogrid", reply.said.joined(separator: "\n"))
                case .failure(let why): Self.say("iogrid does not update", "\(why)")
                }
                self?.look()
            }
        }
    }

    private static func say(_ what: String, _ more: String) {
        let alert = NSAlert()
        alert.messageText = what
        alert.informativeText = more
        NSApp.activate(ignoringOtherApps: true)
        alert.runModal()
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
