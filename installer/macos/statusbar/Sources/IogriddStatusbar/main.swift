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
// A Mac can have the VPN too, or the VPN alone: two packages bring this same app. Where the VPN is, ioGrid has a window
// (Window.swift), and a click on the sign opens the quick switch (Panel.swift). Where it is not, the menu opens as ever.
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

@MainActor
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
    private var menu: NSMenu!
    private let vpn = VPN(kept: .standard)
    private let note = Note()
    private lazy var account: Account = Account(vpn: vpn)
    private let parts = Parts()
    private lazy var ways: PanelWays = PanelWays(
        open: { [unowned self] page in
            self.panel.close()
            self.window.open(page)
        },
        signIn: { [unowned self] in
            NSWorkspace.shared.open(VPNTrouble.signInPage)
            self.panel.close()
        },
        more: { [unowned self] in self.more() })
    private lazy var panel: PanelHost = PanelHost { [unowned self] in Panel(vpn: vpn, account: account, note: note, ways: ways) }
    private lazy var window: MainWindow = MainWindow(vpn: vpn, account: account, parts: parts, ways: ways)
    /// Either of the two is open.
    private var looks = (panel: false, window: false) {
        didSet {
            let isOpen = looks.panel || looks.window
            guard isOpen != vpn.isOpen else { return }
            vpn.isOpen = isOpen
            guard isOpen else { return }
            Task {
                await parts.look()
                show()
                await account.settle()
                await account.look()
            }
        }
    }
    /// Everything has been said and done before the end.
    private var isLeaving = false
    private var hasVPN = false
    /// The whole ioGrid, not only the VPN. The same path as in daemon/crates/platform-mac/src/service.rs.
    private var isWhole = true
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
            button.target = self
            button.action = #selector(turnPanel(_:))
        }

        menu = buildMenu()
        NSApp.mainMenu = MainMenu.make(for: self, about: #selector(showAboutPanel(_:)), uninstall: #selector(uninstall(_:)))
        NSApp.applicationIconImage = Icon.image
        panel.turned = { [unowned self] isOpen in
            looks.panel = isOpen
            if isWhole { isOpen ? look() : hasSeen() }
        }
        window.turned = { [unowned self] in looks.window = $0 }
        window.gone = { [unowned self] in
            statusItem.isVisible = false
            panel.close()
            vpn.isThere = false
        }
        window.quit = { NSApp.terminate(nil) }
        note.press = { [unowned self] in follow($0) }
        vpn.changed = { [unowned self] in
            account.follow()
            window.openIfWasOn()
            show()
        }
        arrange()
        openOnce()
        // The page in the browser connects this Mac, and nobody tells this app.
        Timer.scheduledTimer(withTimeInterval: 20, repeats: true) { [weak self] _ in
            Task { @MainActor [weak self] in self?.arrange() }
        }
        question = Question(service: service)
    }

    /// What is on this Mac can change while this runs: one of the two packages comes or goes.
    private func arrange() {
        guard !window.isGone else { return }
        hasVPN = VPNService.isThere
        isWhole = !hasVPN || FileManager.default.fileExists(atPath: "/Library/LaunchDaemons/org.iogrid.daemon.plist")
        // With a menu of its own the sign opens that, and without one it calls `turnPanel`.
        statusItem.menu = hasVPN ? nil : menu
        if hasVPN != vpn.isThere { vpn.isThere = hasVPN }
        if !hasVPN { panel.close() }
        show()
        if isWhole { look() }
    }

    @objc private func turnPanel(_ sender: Any?) {
        arrange()
        if let button = statusItem.button, hasVPN { panel.toggle(at: button) }
    }

    /// Whoever has just installed ioGrid, or opens it in the Finder, wants to see it. At each login launchd starts it, and
    /// then only the sign comes.
    private func openOnce() {
        guard hasVPN else { return }
        let isNew = !isWhole && !UserDefaults.standard.bool(forKey: "opened")
        let isByHand = ProcessInfo.processInfo.environment["XPC_SERVICE_NAME"] != "io.iogrid.statusbar"
        if isNew { UserDefaults.standard.set(true, forKey: "opened") }
        if isNew || isByHand { window.open() }
    }

    /// Somebody opens the app in the Finder, or clicks it in the Dock, while it runs.
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows: Bool) -> Bool {
        if hasVPN { window.open() }
        return false
    }

    private func more() {
        let menu = NSMenu()
        func add(_ title: String, _ action: Selector, _ key: String = "") { menu.addItem(withTitle: title, action: action, keyEquivalent: key).target = self }
        add("Open ioGrid", #selector(openWindow(_:)))
        // The app on the iPhone sends people to exactly this name.
        if isWhole, hasPage, machine?.isEmpty == false { add("Help with signing in…", #selector(openHelp(_:))) }
        add("About ioGrid", #selector(showAboutPanel(_:)))
        menu.addItem(.separator())
        add("Uninstall ioGrid…", #selector(uninstall(_:)))
        add("Quit ioGrid", #selector(quitAll(_:)), "q")
        menu.popUp(positioning: nil, at: NSEvent.mouseLocation, in: nil)
    }

    @objc private func openWindow(_ sender: Any?) { ways.open(nil) }

    @objc private func uninstall(_ sender: Any?) {
        panel.close()
        window.uninstall()
    }

    /// The uninstall leaves this app running, so that it can say that it is done. What launchd still knows of it goes here.
    private func forgetJob() {
        let it = Process()
        it.executableURL = URL(fileURLWithPath: "/bin/launchctl")
        it.arguments = ["bootout", "gui/\(getuid())/io.iogrid.statusbar"]
        try? it.run()
    }

    /// The uninstall has deleted them, and this app has written them again since, because it was still running.
    static func forgetSettings(of name: String) {
        UserDefaults.standard.removePersistentDomain(forName: name)
        CFPreferencesAppSynchronize(name as CFString)
        try? FileManager.default.removeItem(at: FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Library/Preferences/\(name).plist"))
    }

    @objc private func quitAll(_ sender: Any?) {
        panel.close()
        NSApp.terminate(nil)
    }

    /// The end of this app is the end of the whole ioGrid: nobody could switch it off without the sign.
    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        if window.isGone {
            Self.forgetSettings(of: Bundle.main.bundleIdentifier ?? "org.iogrid.statusbar")
            forgetJob()
            return .terminateNow
        }
        if window.removal?.isWorking == true { return .terminateCancel }
        // Nobody is asked when he logs out or restarts the Mac.
        let isEndOfSession = NSAppleEventManager.shared().currentAppleEvent?.attributeDescriptor(forKeyword: AEKeyword(kAEQuitReason)) != nil
        guard hasVPN, !isLeaving, !isEndOfSession else { return .terminateNow }
        let isOn = vpn.status.map { $0.state == .on || $0.state == .connecting } ?? false
        let isSharing = isWhole && machine?.dropFirst().isEmpty == false
        if isOn || isSharing {
            let alert = NSAlert()
            alert.messageText = "Quit ioGrid?"
            alert.informativeText = [isOn ? "The VPN goes off." : "", isSharing ? "Sharing stops until this Mac starts again." : ""].filter { !$0.isEmpty }.joined(separator: " ")
            alert.addButton(withTitle: "Quit")
            alert.addButton(withTitle: "Cancel")
            NSApp.activate(ignoringOtherApps: true)
            guard alert.runModal() == .alertFirstButtonReturn else { return .terminateCancel }
        }
        guard canLeaveVPN() else { return .terminateCancel }
        guard isWhole else { return .terminateNow }
        stopService { [weak self] in
            self?.isLeaving = true
            NSApp.reply(toApplicationShouldTerminate: true)
        }
        return .terminateLater
    }

    /// Without its sign nobody could switch it off, so it ends with it, and the sign stays when that fails.
    private func canLeaveVPN() -> Bool {
        if vpn.leaveNow() { return true }
        let alert = NSAlert()
        alert.messageText = "The VPN did not go off"
        alert.informativeText = "It does not answer, and may still be on. Without this sign you could not switch it off. Try again in a minute."
        alert.addButton(withTitle: "OK")
        alert.addButton(withTitle: "Quit anyway")
        NSApp.activate(ignoringOtherApps: true)
        return alert.runModal() == .alertSecondButtonReturn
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

    /// The sign at the top of the screen, and beside it what is left to do.
    private func showSign(_ beside: String) {
        guard let button = statusItem?.button else { return }
        let sign = VPNSign(hasVPN ? vpn.status : nil)
        let words = hasVPN ? sign.words : "iogrid"
        let image = NSImage(systemSymbolName: sign.picture, accessibilityDescription: words)
        image?.isTemplate = true
        button.image = image
        button.toolTip = words
        button.title = button.image == nil && beside.isEmpty ? "io" : beside
    }

    /// Put the state into the menu, and next to the icon as long as something is left to do.
    private func show() {
        guard isWhole else {
            note.show([])
            return showSign("")
        }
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
        if hasVPN {
            // There the window connects this Mac.
            if case .missing = connection { beside = "" }
            note.show(Note.lines(isIn: self.account.isSignedIn, isOld: vpn.isOld, parts: parts, others: IogriddIPC.forOthers(machine), isChanged: changed,
                                 update: update?.can == true ? update?.version : nil))
        }
        showSign(beside)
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

    func menuDidClose(_ menu: NSMenu) { hasSeen() }

    private func hasSeen() {
        if let machine = machine { seen = machine }
        show()
    }

    /// Somebody has clicked a line of the panel.
    private func follow(_ way: Note.Way) {
        switch way {
        case .window: ways.open(nil)
        case .mac: ways.open(.mac)
        case .pages: openPages()
        case .update: takeUpdate(nil)
        case .vpn:
            NSWorkspace.shared.open(URL(string: "https://iogrid.org/vpn")!)
            panel.close()
        }
    }

    /// Where what is on goes off without the page "This Mac".
    private func openPages() {
        let on = IogriddIPC.services.filter { IogriddIPC.forOthers(machine).contains($0.0) }
        let here = on.filter { IogriddIPC.onThisMac.contains($0.0) }, there = on.filter { !IogriddIPC.onThisMac.contains($0.0) }
        guard !here.isEmpty, !there.isEmpty else {
            panel.close()
            return here.isEmpty ? openPage(nil) : openWhat(nil)
        }
        let menu = NSMenu()
        for (services, action) in [(there, #selector(openPage(_:))), (here, #selector(openWhat(_:)))] {
            let names = services.map { $0.1 }.joined(separator: ", ")
            menu.addItem(withTitle: "For others: \(names)…", action: action, keyEquivalent: "").target = self
        }
        menu.popUp(positioning: nil, at: NSEvent.mouseLocation, in: nil)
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
        NSApp.orderFrontStandardAboutPanel(options: [.applicationName: "ioGrid", .applicationIcon: Icon.image])
    }

    @objc private func quitDaemon(_ sender: Any?) {
        // Also without an answer: whoever clicks this wants it gone.
        stopService { NSApp.terminate(nil) }
    }

    private func stopService(_ then: @escaping () -> Void) {
        service.async {
            // Into the log of the LaunchAgent.
            switch IogriddIPC.ask("quit") {
            case .success: fputs("[iogridd-statusbar] iogridd stops\n", stderr)
            case .failure(let why): fputs("[iogridd-statusbar] iogridd was not stopped: \(why)\n", stderr)
            }
            DispatchQueue.main.async(execute: then)
        }
    }
}

let app = NSApplication.shared
let delegate = MainActor.assumeIsolated { IogriddStatusbarAppDelegate() }
app.delegate = delegate
// Without a window only the sign at the top of the screen: no Dock icon, no app switcher entry. Same as `LSUIElement`
// in Info.plist.
app.setActivationPolicy(.accessory)
app.run()
