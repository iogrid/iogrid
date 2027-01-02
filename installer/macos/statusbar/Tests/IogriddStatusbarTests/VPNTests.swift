// The VPN in the panel: its words, its switch against the stand-in of the service, and pictures of it.
// ../../../../test/vpn-package.sh starts the one with the real service of a Mac (REAL).

import SwiftUI
import XCTest

@testable import IogriddStatusbar

final class VPNTests: Trial {
    // MARK: what the service says

    func testEveryCodeOfTheServiceHasWords() {
        let plain = VPNTrouble("no such code")!
        for code in ["nobody_there", "no_answer", "balance_empty", "account_frozen", "signed_out", "offline", "service_down", "no_way_beside", "interrupted", "not_allowed", "silent",
                     "sign_in", "other_person"] {
            XCTAssertNotEqual(VPNTrouble(code), plain, code)
        }
        XCTAssertEqual(VPNTrouble("broken"), plain)
        XCTAssertNil(VPNTrouble(""))
    }

    func testAnAnswerWithLessInItIsStillAnAnswer() {
        XCTAssertEqual(VPNStatus(["state": "on"])?.place, "")
        XCTAssertNil(VPNStatus(["state": "sleeping"]))
        XCTAssertNil(VPNStatus([:]))
        let on = status(["state": "on", "since": "2027-01-01T12:00:00Z"])
        XCTAssertEqual(on.since?.timeIntervalSince1970, 1_798_804_800)
        XCTAssertNotNil(status(["since": "2027-01-01T12:00:00.25Z"]).since)
    }

    func testWithoutAVPNItNeverSaysThatItProtects() {
        XCTAssertTrue(status(["state": "connecting", "reason": "sign_in"]).isBare)
        XCTAssertFalse(status(["state": "connecting"]).isBare, "the first moment")
        XCTAssertFalse(status(["state": "connecting", "since": "2027-01-01T12:00:00Z", "reason": "offline"]).isBare, "the firewall is closed")
    }

    func testTheSignSaysHowItIs() {
        let all = [
            VPNSign(nil), VPNSign(status(["state": "on"])), VPNSign(status(["state": "connecting"])), VPNSign(status(["state": "connecting", "reason": "sign_in"])),
            VPNSign(status(["state": "connecting", "since": "2027-01-01T12:00:00Z", "reason": "offline"])),
        ]
        XCTAssertEqual(Set(all.map(\.words)).count, all.count)
        XCTAssertEqual(Set(all.map(\.picture)).count, 4)
        for sign in all { XCTAssertNotNil(NSImage(systemSymbolName: sign.picture, accessibilityDescription: nil), sign.picture) }
        XCTAssertEqual(VPNSign(status(["state": "failed", "reason": "no_answer"])), VPNSign(status()))
    }

    func testTheNearestLargeCrossingIsSuggested() {
        XCTAssertEqual(VPN(here: athens, places: places).suggested?.id, "it-milan")
        XCTAssertNil(VPN(here: athens).suggested)
        XCTAssertEqual(VPN(here: nil, places: [Place(id: "ae-dubai")]).suggested?.id, "ae-dubai")
        // What the service says comes first.
        XCTAssertEqual(VPN(here: athens, places: places, status: status()).place?.id, "gb-london")
        XCTAssertEqual(VPN(here: athens, places: places, status: status(["place": ""])).place?.id, "it-milan")
    }

    func testAPlaceIsFoundByCityOrCountry() {
        let vpn = VPN(here: nil, places: places)
        XCTAssertEqual(vpn.places(for: " tok").map(\.id), ["jp-tokyo"])
        XCTAssertEqual(vpn.places(for: "CH").map(\.id), ["ch-zurich"])
        XCTAssertEqual(vpn.places(for: "").count, places.count)
    }

    func testWhereAClockIs() {
        let table = "# a table\nCH\t+4723+00832\tEurope/Zurich\nBR\t-235150-0463700\tAmerica/Sao_Paulo\teast\n"
        XCTAssertEqual(Zone.point(of: "Europe/Zurich", in: table)!.latitude, 47.383, accuracy: 0.01)
        XCTAssertEqual(Zone.point(of: "America/Sao_Paulo", in: table)!.longitude, -46.616, accuracy: 0.01)
        XCTAssertNil(Zone.point(of: "Nowhere", in: table))
        XCTAssertNotNil(try? String(contentsOfFile: "/usr/share/zoneinfo/zone.tab", encoding: .utf8), "every Mac has the table")
    }

    // MARK: a new version

    func testANewVersionIsNewsOnce() throws {
        let socket = self.socket()
        try start("serve", "--socket", socket)
        let name = "org.iogrid.test.\(UUID().uuidString)"
        let kept = UserDefaults(suiteName: name)!
        defer { kept.removePersistentDomain(forName: name) }
        func open(_ isOpen: Bool) -> VPN {
            let vpn = VPN(socket: socket, here: athens, kept: kept)
            vpn.isThere = true
            vpn.isOpen = isOpen
            until("it answers") { vpn.status != nil }
            return vpn
        }
        XCTAssertFalse(open(true).isNew, "the first one")
        let version = try XCTUnwrap(kept.string(forKey: "version"))
        XCTAssertFalse(open(true).isNew, "the same again")
        kept.set("0.0.1", forKey: "version")
        XCTAssertFalse(open(false).isNew, "nobody looks")
        XCTAssertEqual(kept.string(forKey: "version"), "0.0.1", "so it is still to be told")
        XCTAssertTrue(open(true).isNew)
        XCTAssertEqual(kept.string(forKey: "version"), version)
        XCTAssertFalse(open(true).isNew, "it is told once")
    }

    // MARK: the switch, against the stand-in

    func testTheSwitchFollowsTheService() throws {
        let socket = self.socket()
        let vpn = VPN(socket: socket, here: athens)
        vpn.isThere = true
        vpn.isOpen = true
        RunLoop.main.run(until: Date().addingTimeInterval(0.5))
        XCTAssertNil(vpn.status, "nobody answers yet")
        XCTAssertNil(vpn.trouble, "and that is no trouble yet")

        let service = try start("serve", "--socket", socket)
        until("it is off") { vpn.status?.state == .off }
        vpn.findPlaces()
        until("there are places") { vpn.places.count == 6 }
        XCTAssertEqual(vpn.place?.id, "de-frankfurt")

        vpn.go()
        XCTAssertEqual(vpn.status?.state, .off, "a click alone changes nothing")
        XCTAssertTrue(vpn.isAsking)
        until("it is on the way") { vpn.status?.state == .connecting }
        until("it is on") { vpn.status?.state == .on }
        XCTAssertNotNil(vpn.status?.since)

        vpn.go(to: Place(id: "us-ohio"))
        until("nobody is there") { vpn.status?.state == .failed }
        XCTAssertEqual(vpn.trouble?.title, "Nobody is there right now")
        vpn.go(to: Place(id: "gb-london"))
        until("it is on again") { vpn.status?.state == .on && vpn.trouble == nil }
        vpn.leave()
        until("it is off again") { vpn.status?.state == .off }
        vpn.go()
        until("and on") { vpn.status?.state == .on }
        XCTAssertTrue(vpn.leaveNow())
        until("off, as at the end of this app") { vpn.status?.state == .off }

        if case .failure(let why) = VPNService.ask("dance", at: socket) { XCTAssertEqual(why.code, "not_understood") } else { XCTFail() }
        // As when somebody else sits at the screen: the socket is theirs.
        chmod(socket, 0)
        if case .failure(let why) = VPNService.ask("status", at: socket) { XCTAssertEqual(why.code, "not_allowed") } else { XCTFail() }
        chmod(socket, 0o600)
        service.terminate()
        until("it has gone") { vpn.status == nil }
        XCTAssertFalse(vpn.leaveNow(), "nobody has taken the order, so the sign stays")
        vpn.isThere = false
    }

    @MainActor
    func testWithoutGridItGoesOff() throws {
        let socket = self.socket()
        try start("serve", "--socket", socket, "--account")
        let vpn = VPN(socket: socket, here: athens)
        watched.append(vpn)
        vpn.isThere = true
        vpn.isOpen = true
        until("the service answers") { vpn.status != nil }
        done {
            let why = await vpn.signIn(device: "mine", customer: "customer", key: "iog_empty")
            XCTAssertEqual(why, "")
        }
        vpn.go()
        until("it says why") { vpn.trouble == VPNTrouble(title: "Your GRID is used up") }
    }

    /// This app can be newer than the service beside it.
    @MainActor
    func testAServiceFromBeforeAccountsKeepsItsSwitch() {
        for (word, hasToSignIn) in [(NSNull(), false), (false, true)] as [(Any, Bool)] {
            let vpn = VPN(here: athens, places: places, status: status(["signed_in": word]))
            XCTAssertEqual(vpn.isOld, !hasToSignIn)
            XCTAssertEqual(Panel(vpn: vpn, account: Account(vpn: vpn, name: "Mac", step: .address), note: Note(), ways: PanelWays()).hasToSignIn, hasToSignIn)
        }
    }

    /// The sign is there all day, and it must not say "on" once the service says no.
    func testWhoeverIsRefusedReadsNothingOld() throws {
        let socket = self.socket()
        let service = try start("serve", "--socket", socket)
        let vpn = VPN(socket: socket, here: athens)
        vpn.isThere = true
        defer { vpn.isThere = false }
        until("it is off") { vpn.status?.state == .off }
        vpn.go()
        until("it is on") { vpn.status?.state == .on }

        kill(service.processIdentifier, SIGUSR1)
        until("another person sits there") { vpn.trouble == VPNTrouble("not_allowed") }
        XCTAssertNil(vpn.status)
        XCTAssertEqual(VPNSign(vpn.status).words, "ioGrid VPN: off")
        vpn.leave()
        until("the order is refused too") { !vpn.isAsking }
        XCTAssertNil(vpn.status)
        XCTAssertEqual(vpn.trouble, VPNTrouble("not_allowed"))

        kill(service.processIdentifier, SIGUSR1)
        until("and it is right again by itself") { vpn.status?.state == .on && vpn.trouble == nil }
    }

    /// On, another place, off, with the real service and real computers in the places, as a person sees it.
    @MainActor
    func testTheRealService() throws {
        let given = ProcessInfo.processInfo.environment
        guard given["REAL"] != nil, let folder = given["PICTURES"] else { throw XCTSkip("only on a Mac with the service") }
        // Without it there is no place for a sign at the top of the screen.
        _ = NSApplication.shared
        let vpn = VPN()
        vpn.isThere = true
        vpn.isOpen = true
        let sign = NSStatusBar.system.statusItem(withLength: 30)
        let host = PanelHost { Panel(vpn: vpn, account: Account(vpn: vpn, name: "Mac", step: .address), note: Note(), ways: PanelWays()) }
        defer {
            _ = vpn.leaveNow()
            vpn.isThere = false
            host.close()
            NSStatusBar.system.removeStatusItem(sign)
        }
        _ = try open(host, at: try XCTUnwrap(sign.button))
        func look(_ name: String, after seconds: Double = 1) throws {
            RunLoop.main.run(until: Date().addingTimeInterval(seconds))
            print("\(name): \(vpn.status.map { "\($0.state) \($0.place) \($0.reason) \($0.available)" } ?? "silent") \(vpn.refused)")
            try capture(popover(), "\(folder)/service-\(name).png")
        }

        until("it is off", 20) { vpn.status?.state == .off }
        until("there are places", 20) { !vpn.places.isEmpty }
        try look("off")
        vpn.go()
        until("it is on the way") { vpn.status?.state == .connecting }
        try look("connecting", after: 0.15)
        until("it is on", 40) { vpn.status?.state == .on }
        try look("on", after: 3)

        // A computer at somebody's home may be gone at any moment, so a few places may say so.
        let first = vpn.status?.place
        let others = vpn.places.filter { $0.isHub && $0.id != first }.prefix(5)
        let second = others.first { other in
            vpn.go(to: other)
            let isSettled = comes(within: 40) { !vpn.isAsking && vpn.status.map { $0.state != .connecting } ?? false }
            print("\(other.id): \(vpn.status.map { "\($0.state) \($0.place) \($0.reason)" } ?? "silent")")
            return isSettled && vpn.status?.state == .on && vpn.status?.place == other.id
        }
        XCTAssertNotNil(second, "another place")
        try look("another-place")
        vpn.leave()
        until("it is off again", 20) { vpn.status?.state == .off }
        try look("off-again")
    }

    // MARK: pictures

    @MainActor
    func testPictures() throws {
        let folder = try self.folder()
        let now = ISO8601DateFormatter().string(from: Date())
        func vpn(_ more: [String: Any] = [:]) -> VPN { VPN(here: athens, places: places, status: status(more)) }
        func person(_ vpn: VPN, _ available: String = "1600000000") -> Account { Account(vpn: vpn, name: "MacBook Air", step: .signedIn("anna@example.com"), available: available) }
        let scenes: [(String, VPN, String)] = [
            ("off", vpn(["place": ""]), ""),
            ("connecting", vpn(["state": "connecting"]), ""),
            ("network-sign-in", vpn(["state": "connecting", "reason": "sign_in"]), ""),
            ("repairing", vpn(["state": "connecting", "since": now, "reason": "offline"]), ""),
            ("on", vpn(["state": "on", "since": now]), ""),
            ("updated", VPN(here: athens, places: places, status: status(["state": "on", "since": now]), isNew: true), ""),
            ("changed", vpn(["state": "on", "since": now]), "Something changed on this Mac"),
            ("failed", vpn(["state": "failed", "reason": "nobody_there"]), ""),
            ("used-up", vpn(["state": "failed", "reason": "balance_empty"]), ""),
            ("silent", VPN(here: athens, places: places, refused: "silent"), ""),
        ]
        for (name, vpn, words) in scenes {
            let note = Note()
            note.show(words.isEmpty ? [] : [Note.Line(words: words, way: .window)])
            try draw(Panel(vpn: vpn, account: person(vpn, name == "used-up" ? "0" : "1600000000"), note: note, ways: PanelWays(), stands: true), "\(folder)/panel-\(name)")
        }
        let out = vpn(["signed_in": false, "place": ""]), older = vpn(["signed_in": NSNull()])
        let strangers: [(String, VPN, [String])] = [
            ("signed-out", out, []),
            ("signed-out-shared", out, ["This Mac works for others", "Update to 0.1.26"]),
            ("older", older, ["This Mac works for others", "Update the VPN"]),
        ]
        for (name, vpn, words) in strangers {
            let note = Note()
            note.show(words.map { Note.Line(words: $0, way: .window) })
            try draw(Panel(vpn: vpn, account: Account(vpn: vpn, name: "MacBook Air", step: .address), note: note, ways: PanelWays(), stands: true), "\(folder)/panel-\(name)")
        }
        let signs = HStack(spacing: 12) {
            ForEach([status(), status(["state": "connecting"]), status(["state": "connecting", "reason": "sign_in"]), status(["state": "on"])].map { VPNSign($0).picture }, id: \.self) {
                Image(systemName: $0)
            }
        }
        let row = ImageRenderer(content: signs.font(.system(size: 15)).padding(8).background(.white))
        row.scale = 4
        try write(NSBitmapImageRep(cgImage: XCTUnwrap(row.cgImage)), "\(folder)/panel-signs.png")

        // As it comes out of the sign at the top of the screen, with its arrow, and its list. Windows of the tests before
        // this one have made an app with a Dock icon of it.
        NSApp.windows.filter { $0.isVisible && $0.styleMask.contains(.titled) }.forEach { $0.orderOut(nil) }
        NSApp.setActivationPolicy(.accessory)
        try bothSchemes { scheme in
            for isChoosing in [false, true] {
                let sign = NSStatusBar.system.statusItem(withLength: 30)
                let on = vpn(["state": "on", "since": now])
                let host = PanelHost { Panel(vpn: on, account: person(on), note: Note(), ways: PanelWays(), stands: true, isChoosing: isChoosing) }
                let window = try open(host, at: try XCTUnwrap(sign.button))
                XCTAssertGreaterThan(window.frame.height, 380)
                XCTAssertEqual(window.contentView?.effectiveAppearance.bestMatch(from: [.aqua, .darkAqua]), scheme == "light" ? .aqua : .darkAqua)
                try capture(window, "\(folder)/panel-real-\(isChoosing ? "places-" : "")\(scheme).png")
                host.close()
                NSStatusBar.system.removeStatusItem(sign)
            }
        }
    }

    /// A new sign gets its place after a moment, and before that no panel can open at it.
    @MainActor
    private func open(_ host: PanelHost, at button: NSView) throws -> NSWindow {
        for _ in 0..<2 {
            RunLoop.main.run(until: Date().addingTimeInterval(1))
            host.open(at: button)
            RunLoop.main.run(until: Date().addingTimeInterval(1))
            if let window = panel { return window }
            print("no panel: active \(NSApp.isActive), policy \(NSApp.activationPolicy().rawValue), sign \(button.window?.frame ?? .zero), open \(NSApp.windows.filter(\.isVisible).map(\.className))")
            host.close()
        }
        return try popover()
    }

    @MainActor
    private var panel: NSWindow? { NSApp.windows.first { $0.isVisible && $0.className.contains("Popover") } }

    @MainActor
    private func draw(_ panel: Panel, _ file: String) throws {
        for (name, scheme) in [("dark", ColorScheme.dark), ("light", .light)] {
            let picture = ImageRenderer(content: panel.environment(\.colorScheme, scheme))
            picture.scale = 2
            try write(NSBitmapImageRep(cgImage: XCTUnwrap(picture.cgImage)), "\(file)-\(name).png")
        }
    }

    @MainActor
    private func popover() throws -> NSWindow { try XCTUnwrap(panel) }
}
