// What this Mac can do besides the VPN: against the stand-in of the program that does it, and without a password question.

import Combine
import SwiftUI
import XCTest

@testable import IogriddStatusbar

final class PartsTests: Trial {
    private var file = URL(fileURLWithPath: "/")

    override func tearDown() {
        try? FileManager.default.removeItem(at: file.deletingLastPathComponent())
        super.tearDown()
    }

    /// What the stand-in starts from.
    private func begin(_ state: [String: Any]) throws -> Helper {
        guard let program = ProcessInfo.processInfo.environment["STAND_IN"] else { throw XCTSkip("no stand-in") }
        let folder = URL(fileURLWithPath: NSTemporaryDirectory()).appendingPathComponent("parts-\(UUID().uuidString.prefix(8))")
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        file = folder.appendingPathComponent("parts.json")
        try write(state)
        return Helper(program: program, asRoot: { program, words, _ in [program] + words }, surroundings: ["STAND_IN_PARTS": folder.path])
    }

    private func write(_ more: [String: Any]) throws {
        try JSONSerialization.data(withJSONObject: kept().merging(more) { $1 }).write(to: file, options: .atomic)
    }

    private func kept() -> [String: Any] { (try? JSONSerialization.jsonObject(with: Data(contentsOf: file))) as? [String: Any] ?? [:] }

    @MainActor
    private func person() throws -> Account {
        let account = Account(vpn: VPN(socket: socket(), here: athens), server: try startServer(), keeper: Drawer(), name: "Mac")
        done {
            await account.askForCode("anna@example.com")
            await account.useCode("123456")
        }
        XCTAssertTrue(account.isSignedIn)
        return account
    }

    @MainActor
    private func part(_ id: String, in parts: Parts) throws -> Part { try XCTUnwrap(parts.all.first { $0.id == id }) }

    // MARK: what is there

    @MainActor
    func testOnlyWhatCanBeUsedTodayIsThere() throws {
        let parts = Parts(helper: try begin(["open": ["internet", "iphone"], "on": ["models"], "whole": true]))
        XCTAssertEqual(parts.shown, [])
        done { await parts.look() }
        XCTAssertEqual(parts.shown.map(\.id), ["internet", "models", "iphone"], "what is on can be switched off, and nobody knows a part of tomorrow")
        XCTAssertEqual(try part("iphone", in: parts).means, ["iphone means this.", "And that."])
        XCTAssertFalse(parts.isWorking)
        XCTAssertEqual(parts.reads(try part("internet", in: parts)), ["internet means this.", "And that."], "it earns nothing")
        var models = try part("models", in: parts)
        XCTAssertEqual(parts.reads(models), ["models means this.", "And that.", "GRID is on a test network and has no value today."])
        models.means = parts.reads(models)
        XCTAssertEqual(parts.reads(models), models.means, "once is enough")
    }

    @MainActor
    func testAServiceWithoutParts() throws {
        for program in ["/usr/bin/false", "/bin/echo", "/nowhere"] {
            let parts = Parts(helper: Helper(program: program))
            done { await parts.look() }
            XCTAssertEqual(parts.shown, [], program)
            var isOff = false
            done { isOff = await parts.switchAllOff() }
            XCTAssertTrue(isOff, "\(program): there is nothing that could be on")
        }
    }

    /// Each Mac with both packages, until the VPN has its next version too: the one of before knows no parts.
    @MainActor
    func testWhatIsOnBesideAnOlderVPN() throws {
        guard let program = ProcessInfo.processInfo.environment["STAND_IN"] else { throw XCTSkip("no stand-in") }
        // Without its folder it answers as that one does: with its usage, and 1.
        let parts = Parts(helper: Helper(program: program))
        func lines(_ machine: [String]?, isIn: Bool) -> [Note.Line] {
            Note.lines(isIn: isIn, isOld: false, parts: parts, others: IogriddIPC.forOthers(machine), isChanged: false, update: nil)
        }
        XCTAssertEqual(lines(["an…@example.com", "iphone"], isIn: true), [], "it was not asked yet, and may know it better")
        done { await parts.look() }
        XCTAssertEqual(parts.all, [])
        for isIn in [false, true] {
            XCTAssertEqual(lines(["an…@example.com", "iphone"], isIn: isIn), [Note.Line(words: "This Mac works for others", way: .pages)])
            XCTAssertEqual(lines(["an…@example.com", "help", "own_devices"], isIn: isIn), [], "only for himself")
            XCTAssertEqual(lines(nil, isIn: isIn), [])
        }
    }

    /// Signed out, with a part on: that line hides no other one.
    @MainActor
    func testTheLinesOfThePanel() throws {
        let parts = Parts(helper: try begin(["open": ["models"], "on": ["models"], "whole": true]))
        done { await parts.look() }
        func lines(isIn: Bool) -> [Note.Line] {
            Note.lines(isIn: isIn, isOld: true, parts: parts, others: ["programs"], isChanged: false, update: "0.1.26")
        }
        let more = [Note.Line(words: "Update to 0.1.26", way: .update), Note.Line(words: "Update the VPN", way: .vpn)]
        XCTAssertEqual(lines(isIn: false), [Note.Line(words: "This Mac works for others", way: .mac)] + more)
        XCTAssertEqual(lines(isIn: true), more, "the window has its page")
    }

    // MARK: on and off

    /// On a Mac with the VPN alone: ioGrid comes over the network, then the person reads what the part means, and it goes
    /// on. Nobody opens a browser.
    @MainActor
    func testOnForTheFirstTime() throws {
        let parts = Parts(helper: try begin(["open": ["internet", "iphone"]])), account = try person()
        done { await parts.look() }
        let iphone = try part("iphone", in: parts)
        XCTAssertEqual(parts.download(for: iphone), 91_015_000_000)
        XCTAssertEqual(parts.download(for: try part("internet", in: parts)), 15_000_000)

        parts.ask(iphone, for: account)
        XCTAssertEqual(parts.asked, iphone)
        var seen: [Parts.Work] = []
        let watch = parts.$work.sink { if let work = $0 { seen.append(work) } }
        defer { watch.cancel() }
        // As the page does it while it is open.
        let looks = Task { while !Task.isCancelled { await parts.look(); try? await Task.sleep(nanoseconds: 200_000_000) } }
        defer { looks.cancel() }
        XCTAssertEqual(parts.reads(iphone), ["ioGrid adds its programs to this Mac and keeps them up to date.", "Our server hears this Mac’s name, network address, processor, memory, free space and load."])
        done { await parts.switchOn(iphone, for: account) }
        XCTAssertEqual(iphone.means, [])
        XCTAssertNil(kept()["on"], "nobody agrees to what he has not read")
        XCTAssertNil(kept()["joins"])
        XCTAssertEqual(parts.busy, "")
        let read = try XCTUnwrap(parts.asked)
        XCTAssertEqual(read.means, ["iphone means this.", "And that."])
        done { await parts.switchOn(read, for: account) }
        XCTAssertNil(parts.asked)
        XCTAssertEqual(parts.refused, [:])
        XCTAssertEqual(try part("iphone", in: parts).isOn, true)
        XCTAssertTrue(seen.contains { $0.part.isEmpty && $0.step == "fetch" && $0.of == 15_000_000 }, "\(seen)")
        until("its own download ends", 15) { (try? self.part("iphone", in: parts).isThere) == true && parts.work == nil }
        XCTAssertTrue(seen.contains { $0.part == "iphone" && $0.of == 91_000_000_000 }, "\(seen)")
        XCTAssertEqual(kept()["joins"] as? Int, 1)

        // The same person does not join a second time.
        done { await parts.switchOn(try! self.part("internet", in: parts), for: account) }
        XCTAssertEqual(kept()["joins"] as? Int, 1)
        XCTAssertTrue(parts.isSharing)
        var isOff = false
        done { isOff = await parts.switchAllOff() }
        XCTAssertTrue(isOff)
        XCTAssertFalse(parts.isSharing)
        XCTAssertEqual(kept()["on"] as? [String], [])
    }

    /// The session has ended, and this Mac still works for others.
    @MainActor
    func testWhatIsOnGoesOffWithoutASignIn() throws {
        _ = NSApplication.shared
        let parts = Parts(helper: try begin(["open": ["internet", "models"], "on": ["internet"], "whole": true])), vpn = VPN(here: athens)
        let window = MainWindow(vpn: vpn, account: Account(vpn: vpn, keeper: Drawer(), name: "Mac"), parts: parts, ways: PanelWays(), stands: true)
        window.open()
        let real = try XCTUnwrap(window.window)
        XCTAssertFalse(real.contentViewController is NSSplitViewController)
        done { await parts.look() }
        until("its switches are there") { real.contentViewController is NSSplitViewController }
        window.open(.mac)
        XCTAssertEqual(real.title, "This Mac")
        let internet = try part("internet", in: parts), models = try part("models", in: parts)
        XCTAssertTrue(parts.canTurn(internet, isIn: false))
        XCTAssertFalse(parts.canTurn(models, isIn: false), "on is for who is signed in")
        XCTAssertTrue(parts.canTurn(models, isIn: true))
        done { await parts.switchOff(internet) }
        XCTAssertEqual(kept()["on"] as? [String], [])
        XCTAssertTrue(real.contentViewController is NSSplitViewController, "nothing goes away under the finger")
        real.close()
        window.open()
        XCTAssertFalse(try XCTUnwrap(window.window).contentViewController is NSSplitViewController)
        window.window?.close()
    }

    /// Somebody else has used this Mac before.
    @MainActor
    func testEachPersonJoinsAnew() throws {
        let parts = Parts(helper: try begin(["open": ["internet"], "on": ["models"], "whole": true, "account": "be…@example.com"])), account = try person()
        done { await parts.look() }
        let internet = try part("internet", in: parts)
        done { await parts.switchOn(internet, for: account) }
        XCTAssertNil(kept()["joins"], "nobody has read that it moves")
        XCTAssertEqual(kept()["on"] as? [String], ["models"])
        let read = try XCTUnwrap(parts.asked)
        XCTAssertEqual(parts.reads(read), ["This Mac works for be…@example.com. It moves to your account.", "internet means this.", "And that."])
        parts.ask(internet, for: account)
        XCTAssertEqual(parts.asked, read, "the page asks so from the start")
        done { await parts.switchOn(read, for: account) }
        XCTAssertNil(parts.asked)
        XCTAssertEqual(kept()["joins"] as? Int, 1)
        XCTAssertEqual(kept()["on"] as? [String], ["internet"], "what somebody else has switched on goes off")
        XCTAssertTrue(account.hasJoined)
    }

    /// The session has ended, and the same person is back.
    @MainActor
    func testTheSamePersonIsNotAskedAgain() throws {
        let parts = Parts(helper: try begin(["open": ["internet"], "on": ["models"], "whole": true, "account": "an…@example.com"])), account = try person()
        done { await parts.look() }
        done { await parts.switchOn(try! self.part("internet", in: parts), for: account) }
        XCTAssertNil(parts.asked)
        XCTAssertEqual(kept()["joins"] as? Int, 1)
        XCTAssertEqual(kept()["on"] as? [String], ["models", "internet"])
        // The same rule as on our server: coordinator/services/gateway-bff/internal/handlers/pairing_test.go.
        for (email, short) in ["Alice@Example.com": "al…@example.com", "bob@example.com": "b…@example.com", "ümit@example.com": "üm…@example.com", "none": ""] {
            XCTAssertEqual(Account.short(email), short)
        }
    }

    @MainActor
    func testWhatDoesNotGoOn() throws {
        let parts = Parts(helper: try begin(["open": ["internet"], "refuse": ["add": "no_room"]])), account = try person()
        done { await parts.look() }
        func on() -> String? {
            done {
                await parts.look()
                await parts.switchOn(try! self.part("internet", in: parts), for: account)
            }
            return parts.refused["internet"]
        }
        XCTAssertEqual(on(), "There is not enough free space.")
        XCTAssertFalse(parts.isSharing)
        XCTAssertEqual(parts.busy, "")
        XCTAssertNil(kept()["joins"])
        try write(["refuse": ["join": "offline"], "whole": true])
        XCTAssertEqual(on(), "No answer. Look at your network, then try again.")
        try write(["refuse": ["on": "not_allowed"]])
        XCTAssertEqual(on(), "Only an administrator of this Mac can do that.")
        try write(["refuse": ["off": "broken"]])
        XCTAssertNil(on())
        var isOff = true
        done { isOff = await parts.switchAllOff() }
        XCTAssertFalse(isOff, "it is still on, and nobody says otherwise")
        XCTAssertEqual(parts.refused["internet"], "That did not work. Try again.")
        parts.ask(try part("internet", in: parts), for: account)
        XCTAssertEqual(parts.refused, [:])
    }

    /// It starts again just now, and the last look has found every part off.
    @MainActor
    func testNobodySignsOutWhileNobodyCanSayWhatIsOn() throws {
        let parts = Parts(helper: try begin(["open": ["internet"], "on": ["internet"], "whole": true, "starts": true]))
        done { await parts.look() }
        XCTAssertFalse(parts.isSharing)
        var isOff = true
        done { isOff = await parts.switchAllOff() }
        XCTAssertFalse(isOff)
        XCTAssertEqual(kept()["on"] as? [String], ["internet"])
        try write(["starts": false])
        done { isOff = await parts.switchAllOff() }
        XCTAssertTrue(isOff)
        XCTAssertEqual(kept()["on"] as? [String], [], "it looks first")
    }

    // MARK: the password question

    @MainActor
    func testTheOrderForRoot() throws {
        let script = Helper.script("/Library/PrivilegedHelperTools/io.iogrid.vpn", ["parts", "remove", "--keep", "iphone,settings", "'; id #"], "ioGrid adds “iPhone apps”.")
        XCTAssertEqual(script, "do shell script \"'/Library/PrivilegedHelperTools/io.iogrid.vpn' 'parts' 'remove' '--keep' 'iphone,settings'\" with prompt \"ioGrid adds “iPhone apps”.\" with administrator privileges")
        var wrong: NSDictionary?
        XCTAssertEqual(NSAppleScript(source: script)?.compileAndReturnError(&wrong), true, "\(wrong ?? [:])")
    }

    /// As osascript says it, here without the question.
    @MainActor
    func testWhatOsascriptSays() {
        func say(_ script: String) -> String {
            let helper = Helper(program: "", asRoot: { _, _, _ in ["/usr/bin/osascript", "-e", script] })
            var heard = ""
            done { if case .refused(let code, let words) = await helper.run(["parts", "add"], prompt: "") { heard = words.isEmpty ? code : words } else { heard = "done" } }
            return heard
        }
        XCTAssertEqual(say("do shell script \"echo '{\\\"error\\\":\\\"no_room\\\"}' >&2; exit 1\""), "no_room")
        XCTAssertEqual(say("do shell script \"echo '{\\\"error\\\":\\\"busy\\\"}'; exit 1\""), "busy")
        XCTAssertEqual(say("do shell script \"echo '{\\\"error\\\":\\\"no_room\\\",\\\"words\\\":\\\"16 GB are missing.\\\"}' >&2; exit 1\""), "16 GB are missing.")
        XCTAssertEqual(say("error number -128"), Helper.cancelled)
        XCTAssertEqual(say("do shell script \"exit 3\""), "broken")
        XCTAssertEqual(say("do shell script \"echo '{\\\"step\\\":\\\"fetch\\\"}'; echo '{}'\""), "done")
    }

    /// What somebody has set for this app, as with launchctl, does not reach the shell of root.
    @MainActor
    func testNothingOfTheSurroundingsGoesAlong() throws {
        setenv("IOGRID_TRIAL", "here", 1)
        defer { unsetenv("IOGRID_TRIAL") }
        let say = #"printf '{"trial":"%s","path":"%s"}' "$IOGRID_TRIAL" "$PATH""#
        var heard: [String: Any] = [:]
        done { if case .said(let fields) = await Helper(program: "", asRoot: { _, _, _ in ["/bin/sh", "-c", say] }).run(["parts", "add"], prompt: "") { heard = fields } }
        XCTAssertEqual(heard["trial"] as? String, "")
        XCTAssertEqual(heard["path"] as? String, "/usr/bin:/bin:/usr/sbin:/sbin")
    }

    // MARK: the uninstall

    private func removed() -> String? { kept()["removed"] as? String }

    @MainActor
    func testUninstallAndKeepSome() throws {
        let helper = try begin(["whole": true, "there": ["iphone", "models"], "on": ["iphone"]]), account = try person()
        let removal = Removal(helper: helper, account: account)
        XCTAssertNil(removal.items)
        done { await removal.look() }
        XCTAssertEqual(removal.items?.map(\.id), ["iphone", "models", "settings"])
        XCTAssertEqual(removal.items?.last?.name, "This Mac’s place in your account")
        XCTAssertEqual(removal.stays.count, 3, "until the person says otherwise")
        XCTAssertEqual(removal.goes.count, 0)
        removal.kept.remove("models")
        removal.goOn()
        XCTAssertEqual(removal.step, .confirm)
        XCTAssertEqual(removal.goes.map(\.name), ["AI models"])
        XCTAssertEqual(removal.freed, 5_048_000_000)
        removal.goBack()
        XCTAssertEqual(removal.step, .choose)
        done { await removal.remove() }
        XCTAssertNil(removed(), "not before the person has confirmed it")
        removal.goOn()
        done { await removal.remove() }
        XCTAssertEqual(removal.step, .done)
        XCTAssertEqual(removed(), "remove --keep iphone,settings")
        XCTAssertEqual(kept()["there"] as? [String], ["iphone"])
        XCTAssertFalse(account.isSignedIn)
    }

    @MainActor
    func testUninstallEverything() throws {
        let removal = Removal(helper: try begin(["whole": true, "there": ["iphone"]]), account: try person())
        done { await removal.look() }
        removal.isKeeping = false
        removal.goOn()
        done { await removal.remove() }
        XCTAssertEqual(removed(), "remove --forget")
    }

    /// As at the end of the app: nothing of its settings stays, also not what it has written after the uninstall.
    @MainActor
    func testTheSettingsGoWithTheApp() throws {
        let name = "org.iogrid.statusbar.trial-\(UUID().uuidString)"
        let file = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Library/Preferences/\(name).plist")
        defer { try? FileManager.default.removeItem(at: file) }
        let own = try XCTUnwrap(UserDefaults(suiteName: name))
        own.set(true, forKey: "opened")
        CFPreferencesAppSynchronize(name as CFString)
        XCTAssertNotNil(UserDefaults.standard.persistentDomain(forName: name))
        IogriddStatusbarAppDelegate.forgetSettings(of: name)
        RunLoop.current.run(until: Date().addingTimeInterval(1))
        XCTAssertNil(UserDefaults.standard.persistentDomain(forName: name))
        XCTAssertFalse(FileManager.default.fileExists(atPath: file.path))
    }

    @MainActor
    func testAnUninstallThatDoesNotHappen() throws {
        let account = try person(), helper = try begin(["whole": true, "refuse": ["remove": "broken"]])
        let removal = Removal(helper: helper, account: account)
        done { await removal.look() }
        removal.goOn()
        done { await removal.remove() }
        XCTAssertEqual(removal.wrong, "That did not work, and ioGrid is still here. Try again.")
        XCTAssertEqual(removal.step, .confirm)
        XCTAssertTrue(account.isSignedIn)

        // The person has closed the password question.
        let second = Removal(helper: Helper(program: helper.program, asRoot: { _, _, _ in ["/usr/bin/osascript", "-e", "error number -128"] }, surroundings: helper.surroundings), account: account)
        done { await second.look() }
        second.goOn()
        done { await second.remove() }
        XCTAssertEqual(second.wrong, "")
        XCTAssertEqual(second.step, .confirm)

    }

    /// Nobody loses a download of a day because one question had no answer.
    @MainActor
    func testWithoutAnAnswerNothingGoes() throws {
        let helper = try begin(["whole": true, "there": ["iphone"], "refuse": ["sizes": "broken"]])
        let removal = Removal(helper: helper, account: try person())
        done { await removal.look() }
        XCTAssertNil(removal.items)
        XCTAssertEqual(removal.wrong, "That did not work. Try again.")
        removal.goOn()
        XCTAssertEqual(removal.step, .choose)
        done { await removal.remove() }
        XCTAssertNil(removed())

        try write(["refuse": [String: String]()])
        done { await removal.look() }
        XCTAssertEqual(removal.wrong, "")
        XCTAssertEqual(removal.stays.map(\.id), ["iphone", "settings"])
    }

    /// What it did not name stays, if root finds something after all.
    @MainActor
    func testWithNothingToChooseNothingIsForgotten() throws {
        let removal = Removal(helper: try begin(["whole": false, "nothing": true]), account: try person())
        done { await removal.look() }
        XCTAssertEqual(removal.step, .confirm)
        XCTAssertFalse(removal.hasChoice)
        done { await removal.remove() }
        XCTAssertEqual(removed(), "remove")
    }

    /// Beside a VPN from before 0.1.25 nobody can say what may stay. The person hears what helps, and can do it there.
    @MainActor
    func testBesideAnOlderVPNItAsksForTheUpdate() throws {
        guard let program = ProcessInfo.processInfo.environment["STAND_IN"] else { throw XCTSkip("no stand-in") }
        for (word, needsUpdate) in [(NSNull(), true), (false, false)] as [(Any, Bool)] {
            let vpn = VPN(here: athens, places: places, status: status(["signed_in": word]))
            let removal = Removal(helper: Helper(program: program), account: Account(vpn: vpn, name: "Mac", step: .address))
            done { await removal.look() }
            XCTAssertNil(removal.items)
            XCTAssertEqual(removal.needsUpdate, needsUpdate, removal.wrong)
            removal.goOn()
            XCTAssertEqual(removal.step, .choose, "nothing goes that nobody has seen")
        }
    }

    @MainActor
    func testTheWizardIsInTheWindow() throws {
        let helper = try begin(["whole": true]), account = try person(), vpn = VPN(here: athens, places: places, status: status())
        let window = MainWindow(vpn: vpn, account: account, parts: Parts(helper: helper), ways: PanelWays(), stands: true)
        var ends: [String] = []
        window.gone = { ends.append("gone") }
        window.quit = { ends.append("quit") }
        window.open()
        let real = try XCTUnwrap(window.window)
        XCTAssertTrue(real.contentViewController is NSSplitViewController)
        window.uninstall()
        XCTAssertTrue(window.window === real)
        XCTAssertFalse(real.contentViewController is NSSplitViewController)
        let removal = try XCTUnwrap(window.removal)
        until("it knows what there is") { removal.items != nil }
        removal.goOn()
        done { await removal.remove() }
        XCTAssertEqual(ends, ["gone"])
        XCTAssertTrue(window.isGone)
        XCTAssertFalse(real.contentViewController is NSSplitViewController, "it says so, also with nobody signed in")
        real.performClose(nil)
        until("and then the app ends") { ends == ["gone", "quit"] }
    }

    // MARK: pictures

    @MainActor
    func testPictures() throws {
        let folder = try self.folder()
        let nobody = Helper(program: "/nowhere"), vpn = VPN(here: athens, places: places, status: status())
        let account = Account(vpn: vpn, name: "MacBook Air", step: .signedIn("anna@example.com"), device: "mine", available: "0")
        var iphone = Part(id: "iphone", isThere: false, means: [
            "ioGrid builds iPhone apps of other people on this Mac, each in a virtual machine of its own that is deleted afterwards.",
            "A build uses up to 4 processors and 8 GB of memory while it runs, and this Mac gets warm.",
            "The first time 91 GB are downloaded. They stay on this Mac until you remove them.",
            "This Mac does not fall asleep while a build runs and it has power.",
            "Private apps and phones come only after ioGrid has checked this Mac.",
            "You get 85 % of what a customer pays for it, in GRID.", "GRID is on a test network and has no value today.",
        ], download: 91_000_000_000, disk: 120_000_000_000)
        let internet = Part(id: "internet", isOn: true), models = Part(id: "models"), programs = Part(id: "programs", cannot: "Switch on AI models first.")
        let scenes: [(String, Parts)] = [
            ("mac", Parts(helper: nobody, all: [internet, models, programs, iphone])),
            ("mac-adding", Parts(helper: nobody, all: [internet, models, programs, iphone], work: Parts.Work(part: "", step: "fetch", done: 9_300_000, of: 15_000_000), busy: "iphone")),
            ("mac-refused", Parts(helper: nobody, all: [internet, models, programs, iphone], refused: ["iphone": Parts.words("no_room")])),
        ]
        let items = [Removal.Item(id: "iphone", name: "Downloads for iPhone apps", bytes: 91_000_000_000), Removal.Item(id: "models", name: "AI models", bytes: 5_200_000_000),
                     Removal.Item(id: "settings", name: "This Mac’s place in your account", bytes: 4096)]
        func removal(_ step: Removal.Step, isKeeping: Bool, isWorking: Bool = false) -> Removal {
            Removal(helper: nobody, account: account, step: step, items: items, always: 48_000_000, isKeeping: isKeeping, kept: ["iphone", "settings"], isWorking: isWorking)
        }
        let steps = [("choose", removal(.choose, isKeeping: false)), ("keep", removal(.choose, isKeeping: true)), ("confirm", removal(.confirm, isKeeping: true)),
                     ("working", removal(.confirm, isKeeping: false, isWorking: true)), ("done", removal(.done, isKeeping: true))]
        func take(_ window: NSWindow, _ file: String) throws {
            RunLoop.main.run(until: Date().addingTimeInterval(0.7))
            try capture(window, file)
            window.close()
            RunLoop.main.run(until: Date().addingTimeInterval(0.1))
        }
        let fresh = Parts(helper: try begin([:]))
        done { await fresh.look() }
        try bothSchemes { scheme in
            for (name, parts) in scenes {
                let window = MainWindow(vpn: vpn, account: account, parts: parts, ways: PanelWays(), stands: true)
                window.open(.mac)
                try take(XCTUnwrap(window.window), "\(folder)/window-\(name)-\(scheme).png")
            }
            for (name, removal) in steps {
                let window = MainWindow(vpn: vpn, account: account, parts: Parts(helper: nobody), ways: PanelWays(), stands: true)
                window.uninstall(removal)
                let real = try XCTUnwrap(window.window)
                RunLoop.main.run(until: Date().addingTimeInterval(0.7))
                try capture(real, "\(folder)/window-uninstall-\(name)-\(scheme).png")
                real.orderOut(nil)
            }
            for (name, page) in [("sign-in-shared", Page.vpn), ("mac-signed-out", .mac)] {
                let window = MainWindow(vpn: vpn, account: Account(vpn: vpn, name: "MacBook Air", step: .address), parts: Parts(helper: nobody, all: [internet, models]), ways: PanelWays(), stands: true)
                window.open(page)
                try take(XCTUnwrap(window.window), "\(folder)/window-\(name)-\(scheme).png")
            }
            let first = MainWindow(vpn: vpn, account: account, parts: Parts(helper: nobody, all: [models]), ways: PanelWays(), stands: true)
            first.open(.vpn)
            try take(XCTUnwrap(first.window), "\(folder)/window-vpn-get-more-\(scheme).png")
            let look = scheme == "dark" ? Look.dark : Look.light
            let sheets = [("agree", Agreement(part: iphone, reads: iphone.means, size: "91 GB to download, 120 GB on this Mac", look: look, no: {}, yes: {})),
                          ("first", Agreement(part: models, reads: fresh.reads(models), isFirst: true, size: "20 MB to download", look: look, no: {}, yes: {}))]
            for (name, agreement) in sheets {
                let sheet = NSWindow(contentViewController: NSHostingController(rootView: agreement))
                (sheet.isReleasedWhenClosed, sheet.titlebarAppearsTransparent) = (false, true)
                sheet.makeKeyAndOrderFront(nil)
                try take(sheet, "\(folder)/window-mac-\(name)-\(scheme).png")
            }
        }
        // A sheet belongs to its window, so it is looked at there once.
        iphone.means = ["One sentence."]
        let parts = Parts(helper: nobody, all: [internet, iphone])
        let window = MainWindow(vpn: vpn, account: account, parts: parts, ways: PanelWays(), stands: true)
        window.open(.mac)
        let real = try XCTUnwrap(window.window)
        parts.ask(iphone, for: account)
        until("the sheet is there") { real.attachedSheet != nil }
        parts.asked = nil
        until("the sheet is gone") { real.attachedSheet == nil }
        real.close()
    }
}
