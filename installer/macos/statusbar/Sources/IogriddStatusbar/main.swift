// iogridd-statusbar: the menu bar icon of iogrid on macOS.
//
// The LaunchAgent io.iogrid.statusbar starts it in the desktop session. "Quit"
// asks the iogridd service over its socket to stop (IPC.swift) and then ends
// this app. launchd starts the app again at the next login, and the service when
// the Mac starts.
//
// NSStatusItem and NSMenu are used on the main thread only. The socket call
// runs on a background queue, so a stuck program does not freeze the menu.

import Cocoa

private func bundleVersionString() -> String {
    let info = Bundle.main.infoDictionary ?? [:]
    if let v = info["CFBundleShortVersionString"] as? String, !v.isEmpty {
        return v
    }
    return "dev"
}

final class IogriddStatusbarAppDelegate: NSObject, NSApplicationDelegate {
    private var statusItem: NSStatusItem!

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
            } else {
                button.title = "io"
            }
            button.toolTip = "iogrid"
        }

        statusItem.menu = buildMenu()
    }

    private func buildMenu() -> NSMenu {
        let menu = NSMenu()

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

    @objc private func openWebsite(_ sender: Any?) {
        NSWorkspace.shared.open(URL(string: "https://iogrid.org/provider")!)
    }

    @objc private func showAboutPanel(_ sender: Any?) {
        NSApp.activate(ignoringOtherApps: true)
        NSApp.orderFrontStandardAboutPanel(sender)
    }

    @objc private func quitDaemon(_ sender: Any?) {
        // Fire-and-forget the daemon quit. The daemon's IPC listener
        // (Rust side, crate `iogrid-core::control`) closes the socket
        // after acking; we don't block the UI thread on that.
        DispatchQueue.global(qos: .userInitiated).async {
            let result = IogriddIPC.send(command: "quit")
            // Log to stderr (captured by the LaunchAgent's StandardErrorPath)
            // so we have a trail when debugging quit failures.
            switch result {
            case .success:
                fputs("[iogridd-statusbar] daemon quit ack received\n", stderr)
            case .failure(let err):
                fputs("[iogridd-statusbar] daemon quit IPC failed: \(err)\n", stderr)
            }
            // Always terminate the menu-bar process; if the daemon UDS
            // wasn't reachable the user already wanted to stop, no need
            // to leave the icon dangling.
            DispatchQueue.main.async {
                NSApp.terminate(nil)
            }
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
