// The VPN in the menu: its words, its switch against the stand-in of the service (STAND_IN is that program), and
// pictures of the panel (PICTURES is the folder for them). ../../../test/mac-menu.sh starts them with both, and
// vpn-package.sh the one with the real service of a Mac (REAL).

import SwiftUI
import XCTest

@testable import IogriddStatusbar

final class VPNTests: XCTestCase {
    private func status(_ more: [String: Any] = [:]) -> VPNStatus {
        VPNStatus(["state": "off", "place": "gb-london", "since": "", "reason": "", "used_bytes": 912_680_550, "free_bytes": 2_147_483_648, "paid_until": "", "version": "0.1.23"]
            .merging(more) { $1 })!
    }

    private let places = ["ae-dubai", "ch-zurich", "de-frankfurt", "es-zaragoza", "fr-paris", "gb-london", "it-milan", "jp-tokyo", "se-stockholm", "us-virginia", "za-cape-town"]
        .map(Place.init(id:))
    private let athens = Point(latitude: 38, longitude: 23.7)

    // MARK: what the service says

    func testEveryCodeOfTheServiceHasWords() {
        let plain = VPNTrouble("no such code")!
        for code in ["nobody_there", "no_answer", "share_used", "stopped", "offline", "service_down", "no_way_beside", "interrupted", "not_allowed", "silent",
                     "no_month", "month_full", "month_worn_out", "month_over", "taken_off", "sign_in", "other_person"] {
            XCTAssertNotEqual(VPNTrouble(code), plain, code)
        }
        XCTAssertEqual(VPNTrouble("broken"), plain)
        XCTAssertNil(VPNTrouble(""))
        // Nobody can pay on a Mac yet.
        XCTAssertFalse(VPNTrouble("share_used")!.advice.contains("buy"))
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

    func testWhatIsLeft() {
        XCTAssertEqual("\(sizeText(status().left)) of \(sizeText(status().free))", "1.15 GB of 2 GB")
        XCTAssertEqual(status(["used_bytes": 3_000_000_000]).left, 0)
        XCTAssertEqual(sizeText(0), "0 GB")
        // The last day that is paid for the whole world, and nothing once it is over.
        let paid = status(["paid_until": "2027-02-04T00:00:00Z"])
        XCTAssertEqual(paid.lastDay(at: Date(timeIntervalSince1970: 1_798_804_800)), "3 February")
        XCTAssertNil(paid.lastDay(at: Date(timeIntervalSince1970: 1_830_000_000)))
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
        guard let program = ProcessInfo.processInfo.environment["STAND_IN"] else { throw XCTSkip("no stand-in") }
        let socket = NSTemporaryDirectory() + "new.sock"
        let service = Process()
        service.executableURL = URL(fileURLWithPath: program)
        service.arguments = ["serve", "--socket", socket]
        try service.run()
        defer { service.terminate() }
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

    private func comes(within seconds: Double, _ isSo: () -> Bool) -> Bool {
        let end = Date().addingTimeInterval(seconds)
        while !isSo(), Date() < end { RunLoop.main.run(until: Date().addingTimeInterval(0.05)) }
        return isSo()
    }

    private func until(_ what: String, _ seconds: Double = 8, _ isSo: () -> Bool) {
        XCTAssertTrue(comes(within: seconds, isSo), what)
    }

    func testTheSwitchFollowsTheService() throws {
        guard let program = ProcessInfo.processInfo.environment["STAND_IN"] else { throw XCTSkip("no stand-in") }
        let socket = NSTemporaryDirectory() + "vpn.sock"
        let service = Process()
        service.executableURL = URL(fileURLWithPath: program)
        service.arguments = ["serve", "--socket", socket]

        let vpn = VPN(socket: socket, here: athens)
        vpn.isThere = true
        vpn.isOpen = true
        RunLoop.main.run(until: Date().addingTimeInterval(0.5))
        XCTAssertNil(vpn.status, "nobody answers yet")
        XCTAssertNil(vpn.trouble, "and that is no trouble yet")

        try service.run()
        defer { service.terminate() }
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

    /// The sign is there all day, and it must not say "on" once the service says no.
    func testWhoeverIsRefusedReadsNothingOld() throws {
        guard let program = ProcessInfo.processInfo.environment["STAND_IN"] else { throw XCTSkip("no stand-in") }
        let socket = NSTemporaryDirectory() + "refused.sock"
        let service = Process()
        service.executableURL = URL(fileURLWithPath: program)
        service.arguments = ["serve", "--socket", socket]
        try service.run()
        defer { service.terminate() }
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

    func testAMonthOfAnotherDevice() throws {
        guard let program = ProcessInfo.processInfo.environment["STAND_IN"] else { throw XCTSkip("no stand-in") }
        let socket = NSTemporaryDirectory() + "month.sock"
        let service = Process()
        service.executableURL = URL(fileURLWithPath: program)
        service.arguments = ["serve", "--socket", socket]
        try service.run()
        defer { service.terminate() }
        let vpn = VPN(socket: socket, here: athens)
        vpn.isThere = true
        vpn.isOpen = true
        defer { vpn.isThere = false }
        until("it has no month") { vpn.status?.devices == 0 }

        vpn.enter("7K3M")
        until("no month has this code") { !vpn.month.isAsking }
        XCTAssertEqual(VPNTrouble(vpn.month.refused)?.title, "No paid month has this code")
        XCTAssertNil(vpn.trouble, "the VPN itself is well")

        let code = "F123-4567-89AB-CDEF-GHJK"
        vpn.enter(code)
        until("five use it") { vpn.month.full.count == 5 }
        XCTAssertEqual(VPNTrouble(vpn.month.refused)?.title, "Five devices use this month")
        XCTAssertEqual(vpn.month.full.first.map { "\($0.name) \($0.mark)" }, "iPhone 0A5E")
        XCTAssertEqual(vpn.status?.devices, 0)
        vpn.enter(code, insteadOf: vpn.month.full[2])
        until("one of them has made room") { vpn.status?.devices == 5 }
        XCTAssertEqual(vpn.month.refused, "")
        XCTAssertNotNil(vpn.status?.lastDay())

        vpn.leaveMonth()
        until("this Mac is off it") { vpn.status?.devices == 0 }
        XCTAssertNil(vpn.status?.lastDay())

        vpn.enter("E" + code.dropFirst())
        until("its month is over") { !vpn.month.isAsking && vpn.status?.monthReason == "month_over" }
        XCTAssertEqual(VPNTrouble(vpn.month.refused)?.title, "The paid month is over")
        vpn.openMonth()
        XCTAssertEqual(vpn.month.refused, "", "and later the status says so")
        vpn.leaveMonth()
        until("nobody speaks of it any more") { vpn.status?.monthReason == "" }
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
        let host = PanelHost { Panel(vpn: vpn, today: Today(), ways: PanelWays()) }
        host.open(at: try XCTUnwrap(sign.button))
        defer {
            _ = vpn.leaveNow()
            vpn.isThere = false
            host.close()
            NSStatusBar.system.removeStatusItem(sign)
        }
        func look(_ name: String, after seconds: Double = 1) throws {
            RunLoop.main.run(until: Date().addingTimeInterval(seconds))
            print("\(name): \(vpn.status.map { "\($0.state) \($0.place) \($0.reason) \($0.used) of \($0.free)" } ?? "silent") \(vpn.refused)")
            try capture(popover(), "\(folder)/service-\(name).png")
        }

        until("it is off", 20) { vpn.status?.state == .off }
        until("there are places", 20) { !vpn.places.isEmpty }
        try look("off")
        // What our server says to a code: one that is none, and one that nobody has paid.
        for (name, code) in [("mistyped", "7K3M-7K3M"), ("unpaid", "7K3M-7K3M-7K3M-7K3M-7K3M")] {
            vpn.openMonth()
            vpn.enter(code)
            until("there is an answer to the code", 40) { !vpn.month.isAsking }
            XCTAssertEqual(VPNTrouble(vpn.month.refused)?.title, "No paid month has this code", name)
            try draw(.month, of: vpn, in: .aqua, "\(folder)/service-month-\(name).png")
        }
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

    func testMacOSUnderstandsTheRemoval() {
        var wrong: NSDictionary?
        XCTAssertEqual(NSAppleScript(source: VPNService.removal)?.compileAndReturnError(&wrong), true, "\(wrong ?? [:])")
    }

    // MARK: pictures

    @MainActor
    func testPictures() throws {
        guard let folder = ProcessInfo.processInfo.environment["PICTURES"] else { throw XCTSkip("no folder for pictures") }
        let day = ISO8601DateFormatter()
        let soon = day.string(from: Date().addingTimeInterval(20 * 86400)), now = day.string(from: Date())
        let menu = NSMenu()
        menu.autoenablesItems = false
        for (title, isOn) in [("Account: al…@example.com", false), ("For others: iPhone, Android", false), ("Choose what this Mac does for others", true), ("What this Mac does…", true),
                              ("Help with signing in…", true), ("Open iogrid.org", true), ("About iogrid 0.1.21", true), ("Quit iogrid", true)] {
            menu.addItem(withTitle: title, action: nil, keyEquivalent: "").isEnabled = isOn
        }
        let scenes: [(String, VPN, Bool)] = [
            ("off", VPN(here: athens, places: places, status: status(["place": "", "used_bytes": 0])), false),
            ("connecting", VPN(here: athens, places: places, status: status(["state": "connecting"])), false),
            ("sign-in", VPN(here: athens, places: places, status: status(["state": "connecting", "reason": "sign_in"])), false),
            ("repairing", VPN(here: athens, places: places, status: status(["state": "connecting", "since": now, "reason": "offline"])), false),
            ("on", VPN(here: athens, places: places, status: status(["state": "on", "since": now])), false),
            ("paid", VPN(here: athens, places: places, status: status(["state": "on", "since": now, "place": "jp-tokyo", "paid_until": soon, "devices": 3])), false),
            ("updated", VPN(here: athens, places: places, status: status(["state": "on", "since": now]), isNew: true), false),
            ("taken-off", VPN(here: athens, places: places, status: status(["state": "on", "since": now, "month_reason": "taken_off"])), false),
            ("failed", VPN(here: athens, places: places, status: status(["state": "failed", "reason": "nobody_there"])), false),
            ("used-up", VPN(here: athens, places: places, status: status(["state": "failed", "reason": "share_used", "used_bytes": 2_147_483_648])), false),
            ("silent", VPN(here: athens, places: places, refused: "silent"), false),
            ("refused", VPN(here: athens, places: places, refused: "not_allowed"), false),
            ("whole", VPN(here: athens, places: places, status: status(["state": "on", "since": now])), true),
        ]
        for (name, vpn, isWhole) in scenes {
            let today = Today()
            if isWhole { today.show(menu) }
            for scheme in [ColorScheme.dark, .light] {
                let picture = ImageRenderer(content: Panel(vpn: vpn, today: today, ways: PanelWays(), stands: true).environment(\.colorScheme, scheme))
                picture.scale = 2
                try write(NSBitmapImageRep(cgImage: XCTUnwrap(picture.cgImage)), "\(folder)/\(name)-\(scheme == .dark ? "dark" : "light").png")
            }
        }
        let signs = HStack(spacing: 12) {
            ForEach([status(), status(["state": "connecting"]), status(["state": "connecting", "reason": "sign_in"]), status(["state": "on"])].map { VPNSign($0).picture }, id: \.self) {
                Image(systemName: $0)
            }
        }
        let row = ImageRenderer(content: signs.font(.system(size: 15)).padding(8).background(.white))
        row.scale = 4
        try write(NSBitmapImageRep(cgImage: XCTUnwrap(row.cgImage)), "\(folder)/signs.png")
        let five = zip(["3f0c", "81aa", "b2e7", "c90d", "e411"], ["iphone", "iphone", "windows", "ipad", "android"]).compactMap { MonthDevice(["device": $0, "kind": $1]) }
        let pages: [(String, Panel.Page, VPN)] = [
            ("places", .places, VPN(here: athens, places: places, status: status(["state": "on"]))),
            ("month", .month, VPN(status: status())),
            ("month-wrong", .month, VPN(status: status(), month: VPN.Month(refused: "no_month"))),
            ("month-offline", .month, VPN(status: status(), month: VPN.Month(refused: "offline"))),
            ("month-full", .month, VPN(status: status(), month: VPN.Month(refused: "month_full", full: five))),
            ("month-taken-off", .month, VPN(status: status(["month_reason": "taken_off"]))),
            ("month-paid", .month, VPN(status: status(["paid_until": soon, "devices": 3]))),
            ("month-over", .month, VPN(status: status(["month_reason": "month_over"]))),
        ]
        for ((name, page, vpn), scheme) in pages.flatMap({ one in [NSAppearance.Name.darkAqua, .aqua].map { (one, $0) } }) {
            try draw(page, of: vpn, in: scheme, "\(folder)/\(name)-\(scheme == .aqua ? "light" : "dark").png")
        }
        // As it comes out of the sign at the top of the screen, with its arrow.
        for scheme in [NSAppearance.Name.darkAqua, .aqua] {
            NSApplication.shared.appearance = NSAppearance(named: scheme)
            let sign = NSStatusBar.system.statusItem(withLength: 30)
            let host = PanelHost { Panel(vpn: VPN(here: self.athens, places: self.places, status: self.status(["state": "on", "since": now])), today: Today(), ways: PanelWays(), stands: true) }
            host.open(at: try XCTUnwrap(sign.button))
            RunLoop.main.run(until: Date().addingTimeInterval(1))
            let window = try popover()
            XCTAssertGreaterThan(window.frame.height, 400)
            XCTAssertEqual(window.contentView?.effectiveAppearance.bestMatch(from: [.aqua, .darkAqua]), scheme)
            try capture(window, "\(folder)/real-\(scheme == .aqua ? "light" : "dark").png")
            host.close()
            NSStatusBar.system.removeStatusItem(sign)
        }
    }

    /// A page with parts that only a window draws.
    @MainActor
    private func draw(_ page: Panel.Page, of vpn: VPN, in scheme: NSAppearance.Name, _ file: String) throws {
        let view = NSHostingView(rootView: Panel(vpn: vpn, today: Today(), ways: PanelWays(), stands: true, page: page))
        let window = NSWindow(contentRect: NSRect(origin: .zero, size: view.fittingSize), styleMask: .borderless, backing: .buffered, defer: false)
        window.appearance = NSAppearance(named: scheme)
        window.contentView = view
        window.orderFront(nil)
        RunLoop.main.run(until: Date().addingTimeInterval(0.7))
        let picture = try XCTUnwrap(view.bitmapImageRepForCachingDisplay(in: view.bounds))
        view.cacheDisplay(in: view.bounds, to: picture)
        try write(picture, file)
        window.orderOut(nil)
    }

    private func popover() throws -> NSWindow {
        // A busy Mac takes more than a moment until it is there.
        let end = Date().addingTimeInterval(10)
        while !NSApp.windows.contains(where: { $0.isVisible && $0.className.contains("Popover") }), Date() < end {
            RunLoop.main.run(until: Date().addingTimeInterval(0.1))
        }
        return try XCTUnwrap(NSApp.windows.first { $0.isVisible && $0.className.contains("Popover") })
    }

    private func capture(_ window: NSWindow, _ file: String) throws {
        let picture = try XCTUnwrap(CGWindowListCreateImage(.null, .optionIncludingWindow, CGWindowID(window.windowNumber), .boundsIgnoreFraming))
        try write(NSBitmapImageRep(cgImage: picture), file)
    }

    private func write(_ picture: NSBitmapImageRep, _ file: String) throws {
        try XCTUnwrap(picture.representation(using: .png, properties: [:])).write(to: URL(fileURLWithPath: file))
    }
}
