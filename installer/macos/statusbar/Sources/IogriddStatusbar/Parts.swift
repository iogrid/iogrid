// What this Mac can do besides the VPN. The program of the VPN service knows the parts, adds what is missing and switches
// them (docs/contracts/earn-computer-v1.md). What only root may do goes through the password question of macOS.

import Foundation

struct Part: Identifiable, Equatable {
    let id: String
    var isThere = true, isOn = false
    /// Somebody can use it today.
    var isOpen = true
    /// What the person agrees to, a sentence each. Empty while ioGrid does not know it, as before its first download.
    var means: [String] = []
    /// Why it cannot be switched on here, or what comes first.
    var cannot = ""
    /// How it is, when there is something to say.
    var words = ""
    /// It is on and does not run.
    var isBroken = false
    /// What comes over the network, and what it takes on the disk.
    var download: Int64 = 0, disk: Int64 = 0
    /// Only in a question: the account of somebody else, which this Mac leaves with the yes.
    var from = ""

    private static let known = [
        "internet": ("Share my internet", "VPN users go online through this Mac.", "antenna.radiowaves.left.and.right"),
        "models": ("AI models", "Runs ioGrid’s AI models. Earns GRID.", "brain"),
        "programs": ("Programs", "Runs programs of customers. Earns GRID.", "shippingbox.fill"),
        "iphone": ("iPhone apps", "Builds and tests iPhone apps. Earns GRID.", "iphone"),
        "android": ("Android apps", "Builds and tests Android apps. Earns GRID.", "candybarphone"),
    ]

    var name: String { Self.known[id]?.0 ?? id }
    var about: String { Self.known[id]?.1 ?? "" }
    /// Of SF Symbols.
    var picture: String { Self.known[id]?.2 ?? "circle" }
    var isPaid: Bool { id != "internet" }
}

extension Part {
    /// nil: a part that this version does not know.
    init?(_ fields: [String: Any]) {
        guard let id = fields["id"] as? String, Self.known[id] != nil else { return nil }
        func text(_ name: String) -> String { fields[name] as? String ?? "" }
        func bytes(_ name: String) -> Int64 { max(0, (fields[name] as? NSNumber)?.int64Value ?? 0) }
        self.init(id: id, isThere: fields["there"] as? Bool ?? false, isOn: fields["on"] as? Bool ?? false, isOpen: fields["open"] as? Bool ?? false,
                  means: fields["means"] as? [String] ?? [], cannot: text("cannot"), words: text("words"), isBroken: text("state") == "broken",
                  download: bytes("download_bytes"), disk: bytes("disk_bytes"))
    }
}

/// "91 GB", as the Finder says it.
func sizeText(_ bytes: Int64) -> String { ByteCountFormatter.string(fromByteCount: bytes, countStyle: .file) }

// MARK: - the program

/// Starts the program of the VPN service with an order, and reads its answer.
struct Helper {
    enum Answer {
        case said([String: Any])
        /// A code of the contract, or `cancelled`, and sometimes a sentence that says more.
        case refused(_ code: String, words: String = "")
    }

    /// The person has closed the password question.
    static let cancelled = "cancelled"

    var program = "/Library/PrivilegedHelperTools/io.iogrid.vpn"
    /// The command for what only root may do. macOS shows the prompt and asks for the password.
    var asRoot: (_ program: String, _ words: [String], _ prompt: String) -> [String] = { ["/usr/bin/osascript", "-e", Helper.script($0, $1, $2)] }
    /// All that the program gets of the surroundings. A variable of this app could change what the shell of root does.
    var surroundings = ["PATH": "/usr/bin:/bin:/usr/sbin:/sbin"]

    private static let looking = DispatchQueue(label: "org.iogrid.statusbar.parts", qos: .userInitiated)
    private static let working = DispatchQueue(label: "org.iogrid.statusbar.parts.orders", qos: .userInitiated)

    /// Every word is one of ours or a plain number or name, so nothing in it means anything to the shell.
    static func script(_ program: String, _ words: [String], _ prompt: String) -> String {
        let line = ([program] + words.filter(isPlain)).map { "'\($0)'" }.joined(separator: " ")
        return "do shell script \"\(line)\" with prompt \"\(prompt)\" with administrator privileges"
    }

    static func isPlain(_ word: String) -> Bool { !word.isEmpty && word.allSatisfy { $0.isASCII && ($0.isLetter || $0.isNumber || "-_,.".contains($0)) } }

    /// With a prompt it is done as root. The input is for what nobody else on this Mac may read from a command line.
    func run(_ words: [String], input: String = "", prompt: String? = nil) async -> Answer {
        let command = prompt.map { asRoot(program, words, $0) } ?? [program] + words
        // The answers to one question come in order, also while something else takes its time.
        let queue = prompt == nil && words.count == 1 ? Self.looking : Self.working
        return await withCheckedContinuation { go in queue.async { go.resume(returning: Self.run(command, input, surroundings)) } }
    }

    private static func run(_ command: [String], _ input: String, _ surroundings: [String: String]) -> Answer {
        let it = Process(), said = Pipe(), given = Pipe()
        it.executableURL = URL(fileURLWithPath: command[0])
        it.arguments = Array(command.dropFirst())
        it.environment = surroundings
        (it.standardOutput, it.standardError, it.standardInput) = (said, said, given)
        let end = given.fileHandleForWriting
        // A program that does not read must not end this app.
        _ = fcntl(end.fileDescriptor, F_SETNOSIGPIPE, 1)
        guard (try? it.run()) != nil else { return .refused("broken") }
        try? end.write(contentsOf: Data(input.utf8))
        try? end.close()
        let text = String(decoding: said.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
        it.waitUntilExit()
        if text.contains("(-128)") { return .refused(cancelled) }
        let fields = object(text)
        if let code = fields["error"] as? String, !code.isEmpty { return .refused(code, words: fields["words"] as? String ?? "") }
        return it.terminationStatus == 0 ? .said(fields) : .refused("broken")
    }

    /// The last line with an object in it. osascript writes words of its own around an error.
    static func object(_ text: String) -> [String: Any] {
        for line in text.split(whereSeparator: \.isNewline).reversed() {
            guard let from = line.firstIndex(of: "{"), let to = line.lastIndex(of: "}"), from < to else { continue }
            if let fields = (try? JSONSerialization.jsonObject(with: Data(line[from...to].utf8))) as? [String: Any] { return fields }
        }
        return [:]
    }
}

// MARK: - the parts

@MainActor
final class Parts: ObservableObject {
    /// What is being done for a part now.
    struct Work: Equatable {
        var part = "", step = ""
        /// In bytes while something is fetched.
        var done = 0.0, of = 0.0

        /// nil: nobody knows how long it takes.
        var share: Double? { of > 0 ? min(1, max(0, done / of)) : nil }

        var words: String {
            switch step {
            case "fetch" where of > 0: return "\(sizeText(Int64(done))) of \(sizeText(Int64(of)))"
            case "fetch": return "Downloading…"
            case "wait": return "Waiting for another installation…"
            case "install": return "Installing…"
            default: return "Getting ready…"
            }
        }
    }

    @Published private(set) var all: [Part]
    @Published private(set) var work: Work?
    /// The part that is being switched on or off here.
    @Published private(set) var busy: String
    /// Why the last order for a part was not carried out, in a sentence.
    @Published private(set) var refused: [String: String]
    /// The person reads first what this one means.
    @Published var asked: Part?

    /// The program that does the work is on this Mac, and how much it is if not.
    private(set) var hasWhole = true
    /// It was asked what is on, with or without an answer.
    private(set) var hasLooked = false
    /// It starts, and does not answer yet.
    private var isAwaited = false
    private var wholeBytes: Int64 = 0
    /// The account that that program works for, as our server shortens it.
    private var owner = ""
    let helper: Helper

    init(helper: Helper = Helper(), all: [Part] = [], work: Work? = nil, busy: String = "", refused: [String: String] = [:]) {
        (self.helper, self.all, self.work, self.busy, self.refused) = (helper, all, work, busy, refused)
    }

    /// What nobody can use today is not there, but what is on can always be switched off.
    var shown: [Part] { all.filter { $0.isOpen || $0.isOn } }
    var isSharing: Bool { all.contains(where: \.isOn) }
    var isWorking: Bool { !busy.isEmpty || work != nil }

    /// One after the other. What runs can always be switched off, also without a sign-in.
    func canTurn(_ part: Part, isIn: Bool) -> Bool { busy.isEmpty && (part.isOn || isIn && part.cannot.isEmpty) }

    func progress(of part: Part) -> Work? {
        if let work, work.part == part.id || work.part.isEmpty && busy == part.id { return work }
        return busy == part.id ? Work(part: part.id) : nil
    }

    static let noValue = "GRID is on a test network and has no value today."

    /// What the person reads before the yes: first what comes to this Mac at all, and then what the part means.
    func reads(_ part: Part) -> [String] {
        guard hasWhole else {
            return ["ioGrid adds its programs to this Mac and keeps them up to date.", "Our server hears this Mac’s name, network address, processor, memory, free space and load."]
        }
        var lines = part.means
        if part.isPaid, !lines.isEmpty, !lines.contains(Self.noValue) { lines.append(Self.noValue) }
        if !part.from.isEmpty { lines.insert("This Mac works for \(part.from). It moves to your account.", at: 0) }
        return lines
    }

    /// What is fetched for it, with everything that it needs.
    func download(for part: Part) -> Int64 { (part.isThere ? 0 : part.download) + (hasWhole ? 0 : wholeBytes) }

    /// False: no answer, and everything stays as it was the last time.
    @discardableResult
    func look() async -> Bool {
        defer { hasLooked = true }
        guard case .said(let fields) = await helper.run(["parts"]), let list = fields["parts"] as? [[String: Any]] else { return false }
        let whole = fields["whole"] as? [String: Any] ?? [:]
        hasWhole = whole["there"] as? Bool ?? true
        isAwaited = whole["awaited"] as? Bool ?? false
        wholeBytes = (whole["download_bytes"] as? NSNumber)?.int64Value ?? 0
        owner = fields["account"] as? String ?? ""
        let now = list.compactMap(Part.init)
        if now != all { all = now }
        let doing = fields["work"] as? [String: Any] ?? [:]
        let step = doing["step"] as? String ?? "", part = doing["part"] as? String ?? "", error = doing["error"] as? String ?? ""
        func number(_ name: String) -> Double { (doing[name] as? NSNumber)?.doubleValue ?? 0 }
        let isGoing = !step.isEmpty && step != "done" && error.isEmpty
        let new = isGoing ? Work(part: part, step: step, done: number("done"), of: number("of")) : nil
        if new != work { work = new }
        // It has failed after the order for it was taken.
        if !error.isEmpty, !part.isEmpty, busy.isEmpty {
            let why = Self.words(error, doing["words"] as? String ?? "")
            if refused[part] != why { refused[part] = why }
        }
        return true
    }

    func ask(_ part: Part, for account: Account) {
        refused[part.id] = nil
        var part = part
        part.from = elsewhere(account)
        asked = part
    }

    /// The account that this Mac works for, when it is that of somebody else.
    private func elsewhere(_ account: Account) -> String {
        guard !account.hasJoined, case .signedIn(let email) = account.step, !email.isEmpty, !owner.isEmpty else { return "" }
        return Account.short(email) == owner.lowercased() ? "" : owner
    }

    /// How a part is, as soon as ioGrid can say what it means here.
    private func known(_ part: Part) async -> Part? {
        for _ in 0..<60 {
            if !isAwaited, let now = all.first(where: { $0.id == part.id }), !now.means.isEmpty { return now }
            try? await Task.sleep(nanoseconds: 1_000_000_000)
            await look()
        }
        return nil
    }

    /// The person has read what stands in `part`, and agreed to that. When there is more to read, it asks again.
    func switchOn(_ part: Part, for account: Account) async {
        asked = nil
        guard busy.isEmpty else { return }
        (busy, refused[part.id]) = (part.id, nil)
        defer { busy = "" }
        var why = ""
        if !hasWhole {
            why = await order(["parts", "add"], prompt: "ioGrid adds “\(part.name)”.")
            await look()
        }
        if why.isEmpty {
            guard var now = await known(part) else { return refused[part.id] = Self.words("broken") }
            guard now.cannot.isEmpty else { return }
            now.from = elsewhere(account)
            guard now.means == part.means, now.from == part.from else { return asked = now }
        }
        // Another account may have had this Mac, and its name here is cut short. So each sign-in joins it anew.
        if why.isEmpty, owner.isEmpty || !account.hasJoined {
            // What the person before has said yes to does not go on for somebody else.
            if !part.from.isEmpty { for one in all where one.isOn && why.isEmpty { why = await order(["parts", "off", one.id]) } }
            if why.isEmpty {
                if let permission = await account.permission() { why = await order(["parts", "join"], input: permission) } else { why = Self.words("offline") }
            }
            if why.isEmpty { account.join() }
        }
        if why.isEmpty { why = await order(["parts", "on", part.id, "--agreed"]) }
        await look()
        if !why.isEmpty, why != Helper.cancelled { refused[part.id] = why }
    }

    func switchOff(_ part: Part) async {
        guard busy.isEmpty else { return }
        (busy, refused[part.id]) = (part.id, nil)
        defer { busy = "" }
        let why = await order(["parts", "off", part.id])
        await look()
        if !why.isEmpty { refused[part.id] = why }
    }

    /// Whoever signs out leaves nothing behind that works for him. False: something is still on, or nobody can say so. While
    /// ioGrid starts again, every part reads as off.
    func switchAllOff() async -> Bool {
        let isSure = await look()
        for part in all where part.isOn { await switchOff(part) }
        return !isSharing && (isSure ? !isAwaited : all.isEmpty)
    }

    /// Empty: it is done. Else `cancelled`, or why it is not, in a sentence.
    private func order(_ words: [String], input: String = "", prompt: String? = nil) async -> String {
        guard case .refused(let code, let more) = await helper.run(words, input: input, prompt: prompt) else { return "" }
        return code == Helper.cancelled ? code : Self.words(code, more)
    }

    static func words(_ code: String, _ more: String = "") -> String {
        if !more.isEmpty { return more }
        switch code {
        case "coming": return "Not open yet."
        case "offline": return "No answer. Look at your network, then try again."
        case "busy": return "This Mac installs something else just now. Try again soon."
        case "no_room": return "There is not enough free space."
        case "not_here": return "This Mac cannot do that."
        case "other_iogrid": return "ioGrid was set up here in another way."
        case "not_allowed": return "Only an administrator of this Mac can do that."
        case "not_signed": return "The download was not ours. Nothing was installed."
        default: return "That did not work. Try again."
        }
    }
}
