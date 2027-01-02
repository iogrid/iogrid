// What all tests of this app need: the stand-ins of the VPN service and of our server (STAND_IN is that program), and
// pictures of what a person sees (PICTURES is the folder for them). ../../../../test/mac-menu.sh starts them with both.

import SwiftUI
import XCTest

@testable import IogriddStatusbar

class Trial: XCTestCase {
    let places = ["ae-dubai", "ch-zurich", "de-frankfurt", "es-zaragoza", "fr-paris", "gb-london", "it-milan", "jp-tokyo", "se-stockholm", "us-virginia", "za-cape-town"]
        .map(Place.init(id:))
    let athens = Point(latitude: 38, longitude: 23.7)
    private var running: [Process] = []
    /// They stop asking at the end.
    var watched: [VPN] = []

    override func tearDown() {
        running.forEach { $0.terminate() }
        running = []
        watched.forEach { $0.isThere = false }
        watched = []
        super.tearDown()
    }

    func status(_ more: [String: Any] = [:]) -> VPNStatus {
        let usual: [String: Any] = ["state": "off", "place": "gb-london", "since": "", "reason": "", "version": "0.1.26", "signed_in": true, "device": "mine", "available": "1600000000"]
        return VPNStatus(usual.merging(more) { $1 })!
    }

    // MARK: waiting

    func comes(within seconds: Double, _ isSo: () -> Bool) -> Bool {
        let end = Date().addingTimeInterval(seconds)
        while !isSo(), Date() < end { RunLoop.main.run(until: Date().addingTimeInterval(0.05)) }
        return isSo()
    }

    func until(_ what: String, _ seconds: Double = 8, file: StaticString = #filePath, line: UInt = #line, _ isSo: () -> Bool) {
        XCTAssertTrue(comes(within: seconds, isSo), what, file: file, line: line)
    }

    @MainActor
    func done(_ work: @escaping @MainActor () async -> Void) {
        let it = expectation(description: "it is done")
        Task {
            await work()
            it.fulfill()
        }
        wait(for: [it], timeout: 30)
    }

    // MARK: the stand-ins

    /// The path of its socket is unused before.
    func socket() -> String { "/tmp/iogrid-\(UUID().uuidString.prefix(8)).sock" }

    @discardableResult
    func start(_ words: String..., out: Pipe? = nil) throws -> Process {
        guard let program = ProcessInfo.processInfo.environment["STAND_IN"] else { throw XCTSkip("no stand-in") }
        let it = Process()
        it.executableURL = URL(fileURLWithPath: program)
        it.arguments = words
        if let out { it.standardOutput = out }
        try it.run()
        running.append(it)
        return it
    }

    func startServer() throws -> Server {
        let out = Pipe()
        try start("server", out: out)
        let said = String(decoding: out.fileHandleForReading.availableData, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
        return Server(address: try XCTUnwrap(URL(string: said)))
    }

    // MARK: pictures

    func folder() throws -> String {
        guard let folder = ProcessInfo.processInfo.environment["PICTURES"] else { throw XCTSkip("no folder for pictures") }
        return folder
    }

    /// As it is on the screen, with its frame.
    @MainActor
    func capture(_ window: NSWindow, _ file: String) throws {
        if !window.isKeyWindow, window.canBecomeKey, window.styleMask.contains(.titled) {
            NSApp.activate(ignoringOtherApps: true)
            window.makeKeyAndOrderFront(nil)
            // A test has no loop of events, and only from one of them AppKit hears that the app is in front.
            let end = Date().addingTimeInterval(0.6)
            while Date() < end {
                if let event = NSApp.nextEvent(matching: .any, until: min(end, Date().addingTimeInterval(0.05)), inMode: .default, dequeue: true) { NSApp.sendEvent(event) }
            }
            if !window.isKeyWindow { print("this window is drawn as one behind: \(file)") }
        }
        let picture = try XCTUnwrap(CGWindowListCreateImage(.null, .optionIncludingWindow, CGWindowID(window.windowNumber), .boundsIgnoreFraming))
        try write(NSBitmapImageRep(cgImage: picture), file)
    }

    func write(_ picture: NSBitmapImageRep, _ file: String) throws {
        try XCTUnwrap(picture.representation(using: .png, properties: [:])).write(to: URL(fileURLWithPath: file))
    }

    @MainActor
    func bothSchemes(_ body: (_ name: String) throws -> Void) rethrows {
        for (name, scheme) in [("dark", NSAppearance.Name.darkAqua), ("light", .aqua)] {
            NSApplication.shared.appearance = NSAppearance(named: scheme)
            try body(name)
        }
        NSApp.appearance = nil
    }
}

/// Instead of the Keychain.
final class Drawer: Keeper {
    var data: Data?
    func read() -> Data? { data }
    func write(_ data: Data?) { self.data = data }
}
