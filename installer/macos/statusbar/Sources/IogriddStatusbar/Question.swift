// The question that this app asks by itself, once: may this Mac do AI work for ioGrid?
//
// The service decides whether it is asked and has every word of it, also of the window after a yes
// (daemon/crates/core/src/services/question.rs). This file shows them and passes on which button the
// person has pressed. The service keeps the answer; this app keeps nothing.
//
// The window comes to the front without taking the keyboard, so nobody says yes with a key that was
// meant for another program. Its two buttons look the same, and none of them is pressed by Return. A
// click does: macOS gives the first one to this window too, so for a moment they take none.

import Cocoa
import IOKit.pwr_mgt

final class Question: NSObject, NSWindowDelegate {
    /// Between two looks whether there is something to ask, and before the first one: whoever has just
    /// signed in, or has just got this version, is left alone for a while. In seconds.
    private static let rest: TimeInterval = 300
    /// So many looks it waits at most while something keeps the screen on: that can be so for ever.
    private static let patience = 24
    /// Before a no is said again to a service that did not hear it.
    private static let again: TimeInterval = 20
    /// So long the buttons of a window that has just come are grey.
    private static let grey: TimeInterval = 1
    private static let width: CGFloat = 440

    /// The one on which this app asks the service.
    private let service: DispatchQueue
    private var window: NSWindow?
    /// The window that is open is the question, so closing it is an answer.
    private var asks = false
    /// The service has not heard the last answer yet.
    private var unsaid = false
    private var waited = 0
    private var page: URL?

    init(service: DispatchQueue) {
        self.service = service
        super.init()
        Timer.scheduledTimer(withTimeInterval: Self.rest, repeats: true) { [weak self] _ in
            self?.look()
        }
    }

    private func look() {
        guard window == nil, !unsaid else { return }
        if waited < Self.patience, Self.isScreenKeptOn() {
            waited += 1
            return
        }
        service.async { [weak self] in
            // An older service does not know this, and refuses it as it refuses a person who may not
            // say yes.
            guard case .success(let reply) = IogriddIPC.ask("question"), let words = reply.window else { return }
            DispatchQueue.main.async {
                guard let self = self, self.window == nil, !self.unsaid else { return }
                self.show(words, [("Yes", #selector(self.yes(_:))), ("Not now", #selector(self.close(_:)))])
                self.asks = true
            }
        }
    }

    /// Whether a program keeps the screen on, as one does that shows a film or a call.
    private static func isScreenKeptOn() -> Bool {
        var said: Unmanaged<CFDictionary>?
        guard IOPMCopyAssertionsStatus(&said) == kIOReturnSuccess, let all = said?.takeRetainedValue() else { return false }
        let count = (all as NSDictionary)["PreventUserIdleDisplaySleep"] as? Int
        return (count ?? 0) > 0
    }

    // MARK: - The window

    private func show(_ words: IogriddIPC.Window, _ buttons: [(String, Selector)]) {
        let title = NSTextField(wrappingLabelWithString: words.title)
        title.font = .boldSystemFont(ofSize: NSFont.systemFontSize + 2)
        let text = NSTextField(wrappingLabelWithString: words.words)
        // No key is equivalent to one of them, and all have the same look and size.
        let buttons = buttons.map { NSButton(title: $0.0, target: self, action: $0.1) }
        buttons.forEach { $0.isEnabled = false }
        DispatchQueue.main.asyncAfter(deadline: .now() + Self.grey) { buttons.forEach { $0.isEnabled = true } }
        let row = NSStackView(views: buttons)
        row.distribution = .fillEqually
        row.spacing = 12

        let all = NSStackView(views: [title, text, row])
        all.orientation = .vertical
        all.alignment = .leading
        all.spacing = 14
        all.setCustomSpacing(20, after: text)
        all.edgeInsets = NSEdgeInsets(top: 20, left: 20, bottom: 20, right: 20)
        for label in [title, text] {
            label.isSelectable = false
            label.preferredMaxLayoutWidth = Self.width
        }
        for part in [title, text, row] as [NSView] {
            part.widthAnchor.constraint(equalToConstant: Self.width).isActive = true
        }

        let window = NSWindow(contentRect: .zero, styleMask: [.titled, .closable], backing: .buffered, defer: false)
        window.title = "ioGrid"
        window.isReleasedWhenClosed = false
        window.delegate = self
        window.contentView = all
        window.setContentSize(all.fittingSize)
        window.center()
        // This app has no icon in the Dock: a window behind the others would be lost.
        window.level = .floating
        self.window = window
        window.orderFrontRegardless()
    }

    @objc private func yes(_ sender: Any?) {
        asks = false
        window?.close()
        say(true)
    }

    @objc private func close(_ sender: Any?) {
        window?.close()
    }

    @objc private func openPage(_ sender: Any?) {
        if let page = page { NSWorkspace.shared.open(page) }
        window?.close()
    }

    /// Also with the red button at its corner: whoever closes the question does not want it.
    func windowWillClose(_ notification: Notification) {
        window = nil
        guard asks else { return }
        asks = false
        say(false)
    }

    // MARK: - The answer

    private func say(_ yes: Bool) {
        unsaid = true
        service.async { [weak self] in
            let answer = IogriddIPC.ask("question", yes: yes)
            DispatchQueue.main.async { self?.heard(answer, yes) }
        }
    }

    private func heard(_ answer: Result<IogriddIPC.Reply, IogriddIPC.IPCError>, _ yes: Bool) {
        switch answer {
        case .success(let reply):
            unsaid = false
            if let next = reply.window { showNext(next) }
        case .failure(.noAnswer) where yes:
            // The service may have heard it, and may still do it.
            unsaid = false
            showNext(IogriddIPC.Window(
                title: "This Mac did not answer in time",
                words: "So it is not known here whether AI work is switched on now. Click the ioGrid icon at the top of the "
                    + "screen: if it is on, “voice and other AI” stands there behind “For others”.",
                page: nil))
        case .failure(let why) where yes:
            // Nothing is switched on, and it is asked again later, as long as nobody has said no.
            unsaid = false
            showNext(IogriddIPC.Window(title: "AI work is not switched on", words: "\(why)", page: nil))
        case .failure(.refused):
            unsaid = false
        case .failure:
            DispatchQueue.main.asyncAfter(deadline: .now() + Self.again) { [weak self] in self?.say(false) }
        }
    }

    /// What happens now, and the page of our website for what is left to do.
    private func showNext(_ words: IogriddIPC.Window) {
        // Nothing but our own page, whatever the service says: a `file:` would start a program in the
        // account of this person.
        page = words.page.flatMap { $0.hasPrefix("https://iogrid.org/macs/") ? URL(string: $0) : nil }
        let close = ("Close", #selector(self.close(_:)))
        show(words, page == nil ? [close] : [("Open the page", #selector(openPage(_:))), close])
    }
}
