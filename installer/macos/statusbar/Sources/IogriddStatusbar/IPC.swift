// Talks to the iogridd service over its Unix socket. The service runs in an account of its own;
// the kernel tells it who asks, and it obeys administrators and the person who installed it.
//
// It uses the calls of BSD: URLSession knows no Unix sockets, and those of NWConnection are
// documented for macOS 14 and later only, while this app runs on 13.
//
//   question : {"cmd":"status"}\n
//   answer   : any number of {"say":"<words>"}\n, then {"ok":true,"code":4}\n without a code
//              for 0, or {"ok":false,"error":"<why>"}\n. That of `status` also has
//              "machine":{"account":"al…@example.com","iphone":true,"android":false,"connection":false,
//              "programs":false,"programs_of_others":false,"help":false,"help_others":false,
//              "share_internet":false,"own_devices":false,
//              "update":{"version":"0.1.8","words":"Version 0.1.8 is there. …","can":true}}
//
//   question : {"cmd":"question"}\n, and with what the person has pressed {"cmd":"question","yes":true}\n
//   answer   : {"ok":true,"window":{"title":"<words>","words":"<words>","page":"https://iogrid.org/macs/…"}}\n
//              without a window if there is nothing to show
//
// The other end is daemon/crates/core/src/control.rs.

import Darwin
import Foundation

enum IogriddIPC {
    /// What the service has answered.
    struct Reply {
        /// Its words, or the address of `connect`.
        var said: [String] = []
        /// As `iogridd` would end: for `status` 0 is connected and 4 is not connected yet.
        var code = 0
        /// With `status`: whose this Mac is, then what it does for others. Not from an older service.
        var machine: [String]?
        /// With `status`: the service has the page "What this Mac does". An older one has not.
        var hasPage = false
        /// With `status`, if a newer version is meant for this Mac.
        var update: Update?
        /// With `question`, if there is something to show.
        var window: Window?
    }

    /// Of Question.swift.
    struct Window {
        var title: String
        var words: String
        /// For a button that opens it.
        var page: String?
    }

    struct Update {
        var version: String
        /// How it is with it.
        var words: String
        /// The person can say yes now.
        var can: Bool
    }

    /// What a Mac can do for others: the word of the service, and ours. What is missing here stands nowhere in the menu,
    /// and the menu does not say either that it has changed.
    static let services = [
        ("iphone", "iPhone"), ("android", "Android"), ("connection", "your internet connection"),
        ("share_internet", "your internet for people at our VPN"),
        ("own_devices", "the way home for your own devices"),
        ("programs", "voice and other AI"),
        ("programs_of_others", "programs of other people"), ("help", "help with signing in to Apple"),
        ("help_others", "help other people sign in to Apple"),
    ]

    /// These go off on the page on this Mac (`openServices`), and the rest on that of the website (`connect`).
    static let onThisMac = ["programs", "programs_of_others", "help_others"]

    /// What of `Reply.machine` is for others, and not for the person himself.
    static func forOthers(_ machine: [String]?) -> [String] {
        (machine ?? []).dropFirst().filter { !["help", "own_devices"].contains($0) }
    }

    enum IPCError: Error, CustomStringConvertible {
        case unreachable(String)
        case noAnswer(String)
        case refused(String)

        var description: String {
            switch self {
            case .unreachable(let why): return "iogridd does not run: \(why)"
            case .noAnswer(let why): return "iogridd did not answer: \(why)"
            case .refused(let why): return why
            }
        }
    }

    /// The same path as in daemon/crates/platform-mac/src/service.rs.
    private static let socketPath = "/Library/Application Support/iogrid/run/iogridd.sock"
    /// Where the package puts it. The folder belongs to root.
    private static let program = "/usr/local/iogrid/iogridd"

    /// Open the page "What this Mac does". `iogridd services` does it in the account of this person: it opens
    /// the browser and stays for as long as the page counts, so nobody waits for it here. `atSignIn`: the page
    /// begins at the switch for help with signing in. `failed` hears why there is no page.
    static func openServices(atSignIn: Bool, failed: @escaping (String) -> Void) {
        let page = Process()
        page.executableURL = URL(fileURLWithPath: program)
        page.arguments = atSignIn ? ["services", "--sign-in"] : ["services"]
        page.standardInput = FileHandle.nullDevice
        page.standardOutput = FileHandle.nullDevice
        let errors = Pipe()
        page.standardError = errors
        page.terminationHandler = { page in
            guard page.terminationStatus != 0 else { return }
            let said = String(decoding: errors.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
            let why = said.replacingOccurrences(of: "Error: ", with: "").trimmingCharacters(in: .whitespacesAndNewlines)
            failed(why.isEmpty ? "iogridd does not run." : why)
        }
        do { try page.run() } catch { failed(error.localizedDescription) }
    }

    /// An answer is never longer.
    private static let longest = 64 * 1024

    private static func failed(_ call: String) -> String { "\(call): \(String(cString: strerror(errno)))" }

    /// A connection to a service of this Mac, for whoever closes it. `patience`: so many seconds for each word of
    /// it, so that a service that hangs does not hang this app.
    static func open(_ socketPath: String, patience seconds: Int) -> Result<Int32, IPCError> {
        let file = socket(AF_UNIX, SOCK_STREAM, 0)
        guard file >= 0 else { return .failure(.unreachable(failed("socket"))) }
        var isOpen = false
        defer { if !isOpen { close(file) } }

        var patience = timeval(tv_sec: seconds, tv_usec: 0)
        let size = socklen_t(MemoryLayout<timeval>.size)
        _ = setsockopt(file, SOL_SOCKET, SO_RCVTIMEO, &patience, size)
        _ = setsockopt(file, SOL_SOCKET, SO_SNDTIMEO, &patience, size)
        // Writing to a service that has just ended is an error, and not the end of this app.
        var yes: Int32 = 1
        _ = setsockopt(file, SOL_SOCKET, SO_NOSIGPIPE, &yes, socklen_t(MemoryLayout<Int32>.size))

        var address = sockaddr_un()
        address.sun_family = sa_family_t(AF_UNIX)
        address.sun_len = UInt8(MemoryLayout<sockaddr_un>.size)
        let path = Array(socketPath.utf8)
        // sun_path has room for 104 bytes with the zero at its end.
        guard path.count < MemoryLayout.size(ofValue: address.sun_path) else {
            return .failure(.unreachable("the path of the socket is too long"))
        }
        withUnsafeMutableBytes(of: &address.sun_path) { $0.copyBytes(from: path) }
        let length = socklen_t(MemoryLayout<sockaddr_un>.size)
        let connected = withUnsafePointer(to: &address) { pointer in
            pointer.withMemoryRebound(to: sockaddr.self, capacity: 1) { connect(file, $0, length) }
        }
        guard connected == 0 else { return .failure(.unreachable(failed("connect"))) }
        isOpen = true
        return .success(file)
    }

    /// Ask, and wait for the whole answer. Not on the main thread. `yes`: what the person has pressed.
    static func ask(_ command: String, yes pressed: Bool? = nil) -> Result<Reply, IPCError> {
        let file: Int32
        // It may first ask macOS whether this person is an administrator, and look at the Mac.
        switch open(socketPath, patience: 15) {
        case .success(let it): file = it
        case .failure(let why): return .failure(why)
        }
        defer { close(file) }

        let more = pressed.map { ",\"yes\":\($0)" } ?? ""
        let question = Array("{\"cmd\":\"\(command)\"\(more)}\n".utf8)
        guard write(file, question, question.count) == question.count else {
            return .failure(.noAnswer(failed("write")))
        }

        var heard = [UInt8]()
        var part = [UInt8](repeating: 0, count: 4096)
        var reply = Reply()
        while heard.count < longest {
            let count = read(file, &part, part.count)
            if count < 0 { return .failure(.noAnswer(failed("read"))) }
            if count == 0 { break }
            heard += part[0..<count]
            while let end = heard.firstIndex(of: UInt8(ascii: "\n")) {
                let line = Data(heard[..<end])
                heard.removeSubrange(...end)
                if let done = take(line, into: &reply) { return done }
            }
        }
        return .failure(.noAnswer("it ended before it had answered"))
    }

    /// One line of the answer. The last one gives the result.
    private static func take(_ line: Data, into reply: inout Reply) -> Result<Reply, IPCError>? {
        guard let fields = (try? JSONSerialization.jsonObject(with: line)) as? [String: Any] else {
            return .failure(.noAnswer("another program answers there"))
        }
        if let words = fields["say"] as? String { reply.said.append(words) }
        switch fields["ok"] as? Bool {
        case true?:
            reply.code = fields["code"] as? Int ?? 0
            if let window = fields["window"] as? [String: Any],
               let title = window["title"] as? String, let words = window["words"] as? String
            {
                reply.window = Window(title: title, words: words, page: window["page"] as? String)
            }
            if let machine = fields["machine"] as? [String: Any] {
                let on = services.map { $0.0 }.filter { machine[$0] as? Bool == true }
                reply.machine = [machine["account"] as? String ?? ""] + on
                reply.hasPage = machine["help"] is Bool
                if let update = machine["update"] as? [String: Any],
                   let version = update["version"] as? String, let words = update["words"] as? String
                {
                    reply.update = Update(version: version, words: words, can: update["can"] as? Bool == true)
                }
            }
            return .success(reply)
        case false?:
            return .failure(.refused(fields["error"] as? String ?? "iogridd refused without a reason"))
        default:
            return nil
        }
    }
}
