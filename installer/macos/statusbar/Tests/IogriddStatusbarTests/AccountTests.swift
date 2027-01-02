// Who is signed in, and the window: against the stand-ins of our server and of the VPN service, without the network.

import SwiftUI
import XCTest

@testable import IogriddStatusbar

final class AccountTests: Trial {
    private struct Setting {
        let service: Process, server: Server, drawer: Drawer, vpn: VPN, account: Account
    }

    /// What this Mac can do besides. Nobody is asked about it here.
    @MainActor private var others: Parts { Parts(helper: Helper(program: "/nowhere"), all: [Part(id: "internet")]) }

    /// As on a Mac with the VPN, and with somebody who has just signed in.
    @MainActor
    private func setting(isIn: Bool = true, wasOn: Bool = false) throws -> Setting {
        let path = socket(), drawer = Drawer(), server = try startServer()
        let service = try start("serve", "--socket", path, "--account", wasOn ? "--was-on" : "")
        let vpn = VPN(socket: path, here: athens)
        let account = Account(vpn: vpn, server: server, keeper: drawer, name: "MacBook Air")
        vpn.changed = { account.follow() }
        vpn.isThere = true
        vpn.isOpen = true
        watched.append(vpn)
        until("the service answers") { vpn.status != nil }
        if isIn {
            done {
                await account.askForCode("anna@example.com")
                await account.useCode("123456")
            }
            XCTAssertEqual(account.step, .signedIn("anna@example.com"))
        }
        return Setting(service: service, server: server, drawer: drawer, vpn: vpn, account: account)
    }

    /// The devices, as our server has them.
    @MainActor @discardableResult
    private func provoke(_ server: Server, _ what: [String: String] = [:]) -> [String] {
        struct All: Decodable { let devices: [Account.Device] }
        var names = ["no answer"]
        done {
            guard let data = try? await server.ask("POST", "/test", what) else { return }
            names = (try? JSONDecoder().decode(All.self, from: data))?.devices.map(\.name) ?? names
        }
        return names
    }

    // MARK: in

    @MainActor
    func testTheSignInAndEachErrorOfIt() throws {
        let server = try startServer(), drawer = Drawer()
        let vpn = VPN(socket: socket(), here: athens)
        let account = Account(vpn: vpn, server: server, keeper: drawer, name: "Mac")
        func ask(_ address: String) -> String {
            done { await account.askForCode(address) }
            return account.wrong
        }
        func use(_ code: String) -> String {
            done { await account.useCode(code) }
            return account.wrong
        }
        XCTAssertEqual(ask("anna"), "That is not an email address.")
        XCTAssertEqual(ask("anna@example"), "That is not an email address.", "our server says so")
        XCTAssertEqual(ask("many@example.com"), "Too many tries. Wait an hour.")
        XCTAssertEqual(ask("broken@example.com"), "ioGrid does not answer. Try again in a minute.")
        XCTAssertEqual(account.step, .address)

        XCTAssertEqual(ask(" stranger@example.com\n"), "")
        XCTAssertEqual(account.step, .code("stranger@example.com"))
        XCTAssertEqual(use("123456"), "This address is not invited yet.")
        account.changeAddress()
        XCTAssertEqual(account.step, .address)
        XCTAssertEqual(account.wrong, "")

        XCTAssertEqual(ask("anna@example.com"), "")
        XCTAssertEqual(use("111111"), "That is not the code. Look at the newest mail.")
        XCTAssertEqual(use("000000"), "This code is too old. Send a new one.")
        XCTAssertEqual(use("999999"), "Too many wrong tries. Send a new code.")
        XCTAssertNil(drawer.data)
        XCTAssertEqual(use("123456"), "")
        XCTAssertEqual(account.step, .signedIn("anna@example.com"))
        XCTAssertEqual(account.grid, "1.6")
        XCTAssertEqual(provoke(server), [], "without the VPN this Mac needs no key")

        // The next start of the app.
        XCTAssertEqual(Account(vpn: vpn, server: server, keeper: drawer, name: "Mac").step, .signedIn("anna@example.com"))
    }

    @MainActor
    func testWithoutOurServer() throws {
        let account = Account(vpn: VPN(here: nil), server: Server(address: URL(string: "http://127.0.0.1:9")!), keeper: Drawer(), name: "Mac")
        done { await account.askForCode("anna@example.com") }
        XCTAssertEqual(account.wrong, "ioGrid does not answer. Try again in a minute.")
        XCTAssertFalse(account.isAsking)
    }

    // MARK: the key

    @MainActor
    func testThisMacGetsAKeyOfItsOwn() throws {
        let it = try setting()
        XCTAssertEqual(provoke(it.server), ["MacBook Air"])
        XCTAssertEqual(it.account.devices.map(\.name), ["MacBook Air"])
        XCTAssertEqual(it.vpn.status?.signedIn, true)
        XCTAssertEqual(it.vpn.status?.device, it.account.own)
        XCTAssertFalse(String(decoding: try XCTUnwrap(it.drawer.data), as: UTF8.self).contains("iog_"), "the service has the key, and this app keeps none")
        done { await it.account.go() }
        until("it is on") { it.vpn.status?.state == .on }
        XCTAssertNil(it.account.trouble)
    }

    @MainActor
    func testNobodyGetsOnWithoutAKey() throws {
        let it = try setting(isIn: false)
        it.vpn.go()
        until("it is refused") { it.vpn.trouble == VPNTrouble("signed_out") }
    }

    @MainActor
    func testTheKeyComesLaterWhenOurServerIsDown() throws {
        let it = try setting(isIn: false)
        provoke(it.server, ["down": "yes"])
        done {
            await it.account.askForCode("anna@example.com")
            await it.account.useCode("123456")
        }
        XCTAssertTrue(it.account.isSignedIn)
        XCTAssertEqual(it.account.trouble, VPNTrouble("service_down"))
        XCTAssertEqual(it.vpn.status?.signedIn, false)
        provoke(it.server, ["down": "no"])
        done { await it.account.go() }
        until("it is on") { it.vpn.status?.state == .on }
        XCTAssertNil(it.account.trouble)
        XCTAssertEqual(provoke(it.server), ["MacBook Air"])
    }

    /// The key in the service is that of the person before, and our server gives the next one none just now.
    @MainActor
    func testNobodyUsesTheKeyOfThePersonBefore() throws {
        for no in ["full", "down"] {
            let it = try setting(), before = it.account.own
            done { await it.account.go() }
            until("it is on") { it.vpn.status?.state == .on }
            provoke(it.server, ["out": "yes"])
            done { await it.account.look() }
            XCTAssertEqual(it.account.step, .address)
            XCTAssertEqual(it.vpn.status?.state, .on, "until somebody else comes")

            provoke(it.server, ["gone": before, no: "yes"])
            done {
                await it.account.askForCode("bert@example.com")
                await it.account.useCode("123456")
            }
            XCTAssertTrue(it.account.isSignedIn)
            XCTAssertEqual(it.account.trouble, no == "full" ? VPNTrouble(title: "Not now.") : VPNTrouble("service_down"))
            XCTAssertEqual(it.vpn.status?.signedIn, false, no)
            XCTAssertEqual(it.vpn.status?.state, .off, no)
            done { await it.account.go() }
            XCTAssertFalse(comes(within: 1) { it.vpn.status?.state != .off }, no)

            provoke(it.server, [no: "no"])
            done { await it.account.go() }
            until("it is on") { it.vpn.status?.state == .on }
            XCTAssertNotEqual(it.account.own, before)
            XCTAssertEqual(it.vpn.status?.device, it.account.own)
        }
    }

    /// It knows neither "sign-in" nor "sign-out".
    @MainActor
    func testAServiceFromBeforeThereWereAccounts() throws {
        let server = try startServer()
        let account = Account(vpn: VPN(here: nil, status: VPNStatus(["state": "off"])), server: server, keeper: Drawer(), name: "Mac")
        done {
            await account.askForCode("anna@example.com")
            await account.useCode("123456")
        }
        XCTAssertTrue(account.isSignedIn)
        XCTAssertNil(account.trouble)
        XCTAssertEqual(provoke(server), [])
    }

    // MARK: what is left

    func testHowTheGridIsWritten() {
        for (amount, words) in ["1600000000": "1.6", "1609999999": "1.6", "2000000000": "2", "12345678900000": "12,345.67", "9999999": "0", "0": "0", "-5": "0"] {
            XCTAssertEqual(gridText(amount), words, amount)
        }
        for amount in ["", "much", "1.6"] { XCTAssertNil(gridText(amount), amount) }
    }

    @MainActor
    func testWhatIsLeft() throws {
        let it = try setting()
        XCTAssertEqual(it.account.grid, "1.6")
        provoke(it.server, ["available": "0", "gift": "waiting"])
        done { await it.account.look() }
        XCTAssertTrue(it.account.isGiftWaiting)
        XCTAssertFalse(it.account.isUsedUp, "the first GRID is still to come")
        provoke(it.server, ["gift": "given"])
        done { await it.account.look() }
        XCTAssertTrue(it.account.isUsedUp)
    }

    // MARK: the session

    /// Our server ends the whole session when a renewal comes twice.
    @MainActor
    func testTheSessionIsRenewedOnce() throws {
        let it = try setting(), account = it.account, own = account.own
        provoke(it.server, ["old": "yes", "available": "2500000000"])
        done {
            async let one: Void = account.look()
            async let two: Void = account.look()
            _ = await (one, two)
        }
        XCTAssertEqual(it.account.grid, "2.5")
        XCTAssertTrue(it.account.isSignedIn)

        provoke(it.server, ["out": "yes"])
        done { await it.account.look() }
        XCTAssertEqual(it.account.step, .address)
        XCTAssertEqual(it.account.wrong, "Sign in again.")
        XCTAssertNil(it.drawer.data)
        XCTAssertEqual(it.vpn.status?.signedIn, true, "the VPN has its own key and goes on")
        done {
            await account.askForCode("anna@example.com")
            await account.useCode("123456")
        }
        XCTAssertEqual(account.own, own, "also when the same person signs in again")
        XCTAssertEqual(it.vpn.status?.device, own)
    }

    func testTheKeychain() throws {
        let it = Keychain(service: "org.iogrid.test.\(UUID().uuidString)")
        defer { it.write(nil) }
        XCTAssertNil(it.read())
        it.write(Data("one".utf8))
        guard it.read() != nil else { throw XCTSkip("no Keychain here") }
        it.write(Data("two".utf8))
        XCTAssertEqual(it.read(), Data("two".utf8))
        it.write(nil)
        XCTAssertNil(it.read())
    }

    // MARK: out

    @MainActor
    func testSignOut() throws {
        let it = try setting()
        done { await it.account.go() }
        until("it is on") { it.vpn.status?.state == .on }
        provoke(it.server, ["down": "yes"])
        done { await it.account.signOut() }
        XCTAssertTrue(it.account.isSignedIn, "the key is still good, so it stays here too")
        XCTAssertEqual(it.account.wrong, "ioGrid does not answer. Try again in a minute.")
        XCTAssertEqual(it.vpn.status?.signedIn, true)

        provoke(it.server, ["down": "no"])
        done { await it.account.signOut() }
        XCTAssertEqual(it.account.step, .address)
        XCTAssertEqual(it.account.wrong, "")
        XCTAssertEqual(provoke(it.server), [])
        XCTAssertEqual(it.vpn.status?.signedIn, false)
        XCTAssertEqual(it.vpn.status?.state, .off)
        XCTAssertNil(it.drawer.data)
    }

    /// The service is gone already then.
    @MainActor
    func testIoGridGoesFromThisMac() throws {
        let it = try setting()
        it.vpn.isThere = false
        it.service.terminate()
        done { await it.account.leave() }
        XCTAssertEqual(provoke(it.server), [], "its key has ended")
        XCTAssertNil(it.drawer.data)
        XCTAssertFalse(it.account.isSignedIn)
    }

    @MainActor
    func testAnotherDeviceIsSignedOut() throws {
        let it = try setting()
        let session = try JSONDecoder().decode(Session.self, from: XCTUnwrap(it.drawer.data))
        done {
            _ = try? await it.server.ask("POST", "/api/v1/vpn/devices", ["name": "iPhone"], as: session.access_token)
            await it.account.settle()
        }
        let other = try XCTUnwrap(it.account.devices.first { $0.id != it.account.own })
        done { await it.account.signOut(other) }
        XCTAssertEqual(provoke(it.server), ["MacBook Air"])
        XCTAssertEqual(it.account.devices.map(\.name), ["MacBook Air"])
        XCTAssertTrue(it.account.isSignedIn)
    }

    @MainActor
    func testThisMacIsSignedOutOnAnotherDevice() throws {
        let it = try setting()
        provoke(it.server, ["gone": it.account.own])
        kill(it.service.processIdentifier, SIGUSR2)
        until("this app follows") { it.account.step == .address }
        XCTAssertEqual(it.account.wrong, "This Mac was signed out.")
        until("and the service") { it.vpn.status?.signedIn == false }
        XCTAssertNil(it.drawer.data)
        XCTAssertEqual(provoke(it.server), [], "and nobody makes a new key")
    }

    // MARK: the window

    /// Six digits out of a mail, with a space in them, and nothing else to press.
    @MainActor
    func testTheWindowFollowsThePerson() throws {
        _ = NSApplication.shared
        let it = try setting(isIn: false)
        let window = MainWindow(vpn: it.vpn, account: it.account, parts: others, ways: PanelWays(), stands: true)
        var turns: [Bool] = []
        window.turned = { turns.append($0) }
        window.open()
        let real = try XCTUnwrap(window.window)
        XCTAssertNil(real.contentViewController as? NSSplitViewController)
        XCTAssertEqual(NSApp.activationPolicy(), .regular)
        done { await it.account.askForCode("anna@example.com") }
        // Until then the one of the email still has it.
        RunLoop.main.run(until: Date().addingTimeInterval(0.5))
        until("the field has the keyboard") { real.firstResponder is NSTextView }
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString("123 456", forType: .string)
        (real.firstResponder as? NSTextView)?.paste(nil)
        until("it goes on by itself") { it.account.isSignedIn }
        until("the pages are there") { real.contentViewController is NSSplitViewController }
        XCTAssertEqual(real.contentLayoutRect.width, 780)

        window.open(.account)
        XCTAssertEqual(real.title, "Account")
        done { await it.account.signOut() }
        until("the sign-in is there again") { !(real.contentViewController is NSSplitViewController) }
        real.performClose(nil)
        until("only the sign stays") { NSApp.activationPolicy() == .accessory }
        XCTAssertEqual(turns, [true, false])
        XCTAssertNil(window.window)
    }

    /// After an update from a version that asked for no sign-in, with the VPN on.
    @MainActor
    func testTheWindowComesOnceWhenTheVPNWasOn() throws {
        _ = NSApplication.shared
        let it = try setting(isIn: false, wasOn: true), name = "org.iogrid.test.\(UUID().uuidString)"
        let kept = try XCTUnwrap(UserDefaults(suiteName: name))
        defer { kept.removePersistentDomain(forName: name) }
        let window = MainWindow(vpn: it.vpn, account: it.account, parts: others, ways: PanelWays(), stands: true)
        XCTAssertTrue(it.account.wasOn, "the sign-in says so")
        window.openIfWasOn(kept)
        try XCTUnwrap(window.window).close()
        window.openIfWasOn(kept)
        XCTAssertNil(window.window)

        done {
            await it.account.askForCode("anna@example.com")
            await it.account.useCode("123456")
        }
        XCTAssertFalse(it.account.wasOn)
        let fresh = try setting(isIn: false)
        XCTAssertFalse(fresh.account.wasOn, "nothing was on here")
    }

    // MARK: pictures

    @MainActor
    func testPictures() throws {
        let folder = try self.folder()
        let now = ISO8601DateFormatter().string(from: Date())
        func vpn(_ more: [String: Any] = [:]) -> VPN { VPN(here: athens, places: places, status: status(more)) }
        let devices = [("mine", "MacBook Air", "2027-01-02"), ("2", "Anna’s iPhone", "2026-12-30"), ("3", "Office PC", "2026-12-18")]
            .map { Account.Device(id: $0.0, name: $0.1, created_at: "\($0.2)T09:00:00Z") }
        func person(_ vpn: VPN, _ available: String = "1600000000", isGiftWaiting: Bool = false) -> Account {
            Account(vpn: vpn, name: "MacBook Air", step: .signedIn("anna@example.com"), device: "mine", devices: devices, available: available, isGiftWaiting: isGiftWaiting)
        }
        func stranger(_ step: Account.Step, _ wrong: String = "") -> Account { Account(vpn: vpn(), name: "MacBook Air", step: step, wrong: wrong) }
        func take(_ window: NSWindow, _ file: String) throws {
            RunLoop.main.run(until: Date().addingTimeInterval(0.7))
            try capture(window, file)
            window.close()
            RunLoop.main.run(until: Date().addingTimeInterval(0.1))
        }

        let pages: [(String, VPN, String, Page)] = [
            ("vpn-off", vpn(["place": ""]), "1600000000", .vpn),
            ("vpn-connecting", vpn(["state": "connecting"]), "1600000000", .vpn),
            ("vpn-on", vpn(["state": "on", "since": now]), "1600000000", .vpn),
            ("vpn-used-up", vpn(["state": "failed", "reason": "balance_empty"]), "0", .vpn),
            ("vpn-failed", vpn(["state": "failed", "reason": "nobody_there"]), "1600000000", .vpn),
            ("account", vpn(), "1600000000", .account),
        ]
        let code = Account.Step.code("anna@example.com")
        let before = Account(vpn: vpn(["signed_in": false, "was_on": true]), name: "MacBook Air", step: .address)
        before.follow()
        let typed: [(String, SignIn)] = [
            ("sign-in-was-on", SignIn(account: before)),
            ("sign-in", SignIn(account: stranger(.address))),
            ("sign-in-wrong", SignIn(account: stranger(.address, "Too many tries. Wait an hour."), email: "anna@example.com")),
            ("code", SignIn(account: stranger(code), code: "491")),
            ("code-wrong", SignIn(account: stranger(code, "That is not the code. Look at the newest mail."))),
        ]
        try bothSchemes { scheme in
            for (name, vpn, available, page) in pages {
                let window = MainWindow(vpn: vpn, account: person(vpn, available), parts: others, ways: PanelWays(), stands: true)
                window.open(page)
                try take(XCTUnwrap(window.window), "\(folder)/window-\(name)-\(scheme).png")
            }
            for (name, view) in typed {
                let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 780, height: 580), styleMask: [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView],
                                      backing: .buffered, defer: false)
                (window.isReleasedWhenClosed, window.titlebarAppearsTransparent, window.titleVisibility) = (false, true, .hidden)
                window.contentView = NSHostingView(rootView: view)
                window.makeKeyAndOrderFront(nil)
                try take(window, "\(folder)/window-\(name)-\(scheme).png")
            }
        }

        // The smallest and the largest that it can be.
        for (name, size, one) in [("small", NSSize(width: 700, height: 540), vpn(["state": "failed", "reason": "no_way_beside"])), ("large", NSSize(width: 1120, height: 820), vpn(["state": "on", "since": now]))] {
            let window = MainWindow(vpn: one, account: person(one, "0", isGiftWaiting: true), parts: others, ways: PanelWays(), stands: true)
            window.open()
            let real = try XCTUnwrap(window.window)
            real.setContentSize(size)
            real.center()
            try take(real, "\(folder)/window-\(name).png")
        }
    }
}
