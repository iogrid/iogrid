// The window of ioGrid: a sidebar with the pages, or the sign-in, alone as long as this Mac does nothing for others. While
// it is open the app is in the Dock and has its menus, and without it only the sign at the top of the screen is there.

import Cocoa
import Combine
import SwiftUI

@MainActor
final class MainWindow: NSObject, NSWindowDelegate, NSToolbarDelegate {
    private let vpn: VPN
    private let account: Account
    private let parts: Parts
    private let ways: PanelWays
    private let stands: Bool
    let router = Router()
    private(set) var window: NSWindow?
    private var watch: Set<AnyCancellable> = []
    private var clock: Timer?
    /// Nobody is signed in, and this Mac works for others: its switches are here all the same, until the window closes.
    private var isShared = false
    /// While the person uninstalls ioGrid the window shows nothing else.
    private(set) var removal: Removal?
    /// With true when it opens.
    var turned: (Bool) -> Void = { _ in }
    /// ioGrid is not on this Mac any more, and then the person has read so.
    var gone: () -> Void = {}
    var quit: () -> Void = {}

    init(vpn: VPN, account: Account, parts: Parts, ways: PanelWays, stands: Bool = false) {
        (self.vpn, self.account, self.parts, self.ways, self.stands) = (vpn, account, parts, ways, stands)
    }

    var isGone: Bool { removal?.step == .done }

    func uninstall(_ new: Removal? = nil) {
        guard removal == nil else { return open() }
        let removal = new ?? Removal(helper: parts.helper, account: account)
        self.removal = removal
        // A new window has it from the start.
        if let window { fill(window, isIn: account.isSignedIn) }
        open()
        removal.$step.sink { [weak self] in if $0 == .done { self?.gone() } }.store(in: &watch)
    }

    private func stay() {
        removal = nil
        if let window { fill(window, isIn: account.isSignedIn) }
    }

    /// nil: the page where the person has been.
    func open(_ page: Page? = nil) {
        if let page, removal == nil { router.page = page }
        let isNew = window == nil
        let window = self.window ?? make()
        self.window = window
        NSApp.setActivationPolicy(.regular)
        if window.isMiniaturized { window.deminiaturize(nil) }
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        // In the same turn macOS would not show the menus of an app that was none until now.
        DispatchQueue.main.async { NSApp.activate(ignoringOtherApps: true) }
        guard isNew else { return }
        turned(true)
        clock = Timer.scheduledTimer(withTimeInterval: 60, repeats: true) { [weak self] _ in Task { @MainActor [weak self] in await self?.account.look() } }
    }

    /// The VPN was on, and the version that asks for a sign-in has switched it off. The person hears so once, without a click.
    func openIfWasOn(_ kept: UserDefaults = .standard) {
        guard account.wasOn, removal == nil, !kept.bool(forKey: "toldOff") else { return }
        kept.set(true, forKey: "toldOff")
        open(.vpn)
    }

    private func make() -> NSWindow {
        let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 780, height: 580), styleMask: [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView],
                              backing: .buffered, defer: false)
        window.isReleasedWhenClosed = false
        window.delegate = self
        (window.contentMinSize, window.contentMaxSize) = (NSSize(width: 700, height: 540), NSSize(width: 1120, height: 820))
        window.backgroundColor = NSColor(name: nil) { NSColor($0.bestMatch(from: [.aqua, .darkAqua]) == .darkAqua ? Look.dark.night : Look.light.night) }
        window.toolbarStyle = .unified
        window.titlebarAppearsTransparent = true
        window.titlebarSeparatorStyle = .none
        window.center()
        if !stands { window.setFrameAutosaveName("ioGrid") }
        fill(window, isIn: account.isSignedIn)
        account.$step.map { if case .signedIn = $0 { return true } else { return false } }.removeDuplicates().dropFirst().receive(on: DispatchQueue.main)
            .sink { [weak self, weak window] in if let self, let window, self.removal == nil { self.fill(window, isIn: $0) } }.store(in: &watch)
        parts.$all.receive(on: DispatchQueue.main).sink { [weak self, weak window] _ in
            guard let self, let window, self.removal == nil, !self.isShared, !self.account.isSignedIn, self.parts.isSharing else { return }
            self.fill(window, isIn: false)
        }.store(in: &watch)
        router.$page.dropFirst().sink { [weak self, weak window] in if let self, let window { self.dress(window, $0) } }.store(in: &watch)
        return window
    }

    private func host(_ view: some View) -> NSViewController {
        let host = NSHostingController(rootView: view)
        // The window has its own size, whatever is in it.
        host.sizingOptions = []
        return host
    }

    private func fill(_ window: NSWindow, isIn: Bool) {
        let frame = window.frame
        isShared = !isIn && (isShared || parts.isSharing)
        if let removal {
            window.toolbar = nil
            window.contentViewController = host(Wizard(removal: removal, cancel: { [weak self] in self?.stay() }, quit: { [weak self] in self?.quit() }))
        } else if isIn || isShared {
            if !isIn, router.page == .account { router.page = .vpn }
            let split = NSSplitViewController()
            let side = NSSplitViewItem(sidebarWithViewController: host(Sidebar(router: router, parts: parts, isIn: isIn)))
            side.canCollapse = false
            (side.minimumThickness, side.maximumThickness) = (190, 190)
            split.addSplitViewItem(side)
            split.addSplitViewItem(NSSplitViewItem(viewController: host(PageView(router: router, vpn: vpn, account: account, parts: parts, ways: ways, isIn: isIn, stands: stands))))
            window.contentViewController = split
            let bar = NSToolbar(identifier: "ioGrid")
            bar.delegate = self
            window.toolbar = bar
        } else {
            window.toolbar = nil
            window.contentViewController = host(SignIn(account: account))
            router.page = .vpn
        }
        window.setFrame(frame, display: true)
        dress(window, (isIn || isShared) && removal == nil ? router.page : .vpn)
    }

    /// The globe goes up to the edge, and the other pages have their name there.
    private func dress(_ window: NSWindow, _ page: Page) {
        window.title = page == .vpn ? "ioGrid" : page.title
        window.titleVisibility = page == .vpn ? .hidden : .visible
    }

    func toolbarDefaultItemIdentifiers(_ toolbar: NSToolbar) -> [NSToolbarItem.Identifier] { [.sidebarTrackingSeparator] }
    func toolbarAllowedItemIdentifiers(_ toolbar: NSToolbar) -> [NSToolbarItem.Identifier] { [.sidebarTrackingSeparator] }

    /// What has begun goes on to its end.
    func windowShouldClose(_ sender: NSWindow) -> Bool { removal?.isWorking != true }

    func windowWillClose(_ notification: Notification) {
        if isGone { return quit() }
        (removal, isShared) = (nil, false)
        clock?.invalidate()
        watch = []
        window = nil
        turned(false)
        // Nothing turns while nobody looks, and the window is still closing here.
        let closing = notification.object as? NSWindow
        DispatchQueue.main.async {
            closing?.contentViewController = nil
            if self.window == nil { NSApp.setActivationPolicy(.accessory) }
        }
    }
}

// MARK: - the menus

enum MainMenu {
    @MainActor
    static func make(for target: NSObject, about: Selector, uninstall: Selector) -> NSMenu {
        let all = NSMenu()
        func menu(_ title: String, _ items: [NSMenuItem]) -> NSMenu {
            let menu = NSMenu(title: title)
            items.forEach { menu.addItem($0) }
            all.addItem(withTitle: title, action: nil, keyEquivalent: "").submenu = menu
            return menu
        }
        func item(_ title: String, _ action: Selector, _ key: String = "", _ more: NSEvent.ModifierFlags = []) -> NSMenuItem {
            let item = NSMenuItem(title: title, action: action, keyEquivalent: key)
            item.keyEquivalentModifierMask = more.union(.command)
            return item
        }
        let own = [item("About ioGrid", about), item("Uninstall ioGrid…", uninstall)]
        own.forEach { $0.target = target }
        _ = menu("ioGrid", [
            own[0], .separator(), own[1], .separator(),
            item("Hide ioGrid", #selector(NSApplication.hide(_:)), "h"),
            item("Hide Others", #selector(NSApplication.hideOtherApplications(_:)), "h", .option),
            item("Show All", #selector(NSApplication.unhideAllApplications(_:))), .separator(),
            item("Quit ioGrid", #selector(NSApplication.terminate(_:)), "q"),
        ])
        _ = menu("Edit", [
            item("Undo", Selector(("undo:")), "z"), item("Redo", Selector(("redo:")), "z", .shift), .separator(),
            item("Cut", #selector(NSText.cut(_:)), "x"), item("Copy", #selector(NSText.copy(_:)), "c"), item("Paste", #selector(NSText.paste(_:)), "v"),
            item("Select All", #selector(NSText.selectAll(_:)), "a"),
        ])
        NSApp.windowsMenu = menu("Window", [
            item("Close", #selector(NSWindow.performClose(_:)), "w"), item("Minimize", #selector(NSWindow.performMiniaturize(_:)), "m"),
            item("Zoom", #selector(NSWindow.performZoom(_:))),
        ])
        return all
    }
}
