// A stand-in for `iogrid-vpn`, for trials only. It answers at the socket as docs/contracts/vpn-computer-v1.md says and
// becomes a service of the Mac in the same way, and it carries nothing: nobody's connection changes. The tests of the
// menu (../statusbar/Tests) and of the package (../../test/vpn-package.sh) use it. No release has it in it: the
// Makefile beside this file says where the real one comes in.
//
//   swiftc stand-in.swift -o iogrid-vpn
//   iogrid-vpn serve [--socket <path>] [--account] [--was-on]
//                                           "us-ohio" is a place where nobody is there. With --account nobody gets on who
//                                           has not signed in, and the key "iog_empty" has no GRID left. With --was-on the
//                                           VPN was on before this version, which asks for a sign-in. The signal USR1
//                                           brings another person to the screen, and the next one you again; USR2 ends the
//                                           key, as when another device has signed this Mac out
//   iogrid-vpn server                       a stand-in for our server (docs/contracts/account-app-v1.md) on this Mac alone.
//                                           It writes its address, and `Server` below says what provokes which answer
//   iogrid-vpn parts …                      what else this Mac can do, see `parts` below
//   sudo iogrid-vpn install | uninstall

import Foundation

let command = "/usr/local/bin/iogrid-vpn"
let program = "/Library/PrivilegedHelperTools/io.iogrid.vpn"
let job = "io.iogrid.vpn"
let plist = "/Library/LaunchDaemons/\(job).plist"
let folder = "/Library/Application Support/iogrid-vpn"
let journal = "/var/log/iogrid-vpn.log"
var socketPath = "/var/run/iogrid-vpn.sock"

func fail(_ why: String) -> Never {
    FileHandle.standardError.write(Data("\(why)\n".utf8))
    exit(1)
}

// MARK: the service

var state = "off", place = "", since = "", reason = ""
var arrives = Date.distantFuture
/// Without a key nobody gets on.
var needsKey = false
var device = "", key = "", hasEnded = false, wasOn = false
var isAnotherPerson = false

func status() -> [String: Any] {
    if state == "connecting", Date() >= arrives {
        if place == "us-ohio" {
            (state, reason) = ("failed", "nobody_there")
        } else {
            (state, since) = ("on", ISO8601DateFormatter().string(from: Date()))
        }
    }
    if hasEnded, !key.isEmpty, state != "failed" { (state, since, reason) = ("failed", "", "signed_out") }
    return ["state": state, "place": place, "since": since, "reason": reason, "version": "stand-in", "signed_in": !key.isEmpty, "device": device,
            "available": key.isEmpty ? "" : key == "iog_empty" ? "0" : "1590000000", "price_per_gb": key.isEmpty ? "" : "1000000000", "was_on": wasOn]
}

func answer(_ line: Data) -> [String: Any] {
    if isAnotherPerson { return ["error": "not_allowed"] }
    guard let order = (try? JSONSerialization.jsonObject(with: line)) as? [String: String], let what = order["do"] else { return ["error": "not_understood"] }
    switch what {
    case "status": break
    case "places":
        return ["places": ["ch-zurich", "de-frankfurt", "gb-london", "jp-tokyo", "us-ohio", "us-virginia"].map { ["id": $0, "computers": 1] as [String: Any] }]
    case "on":
        if needsKey, key.isEmpty || hasEnded { return ["error": "signed_out"] }
        place = order["place"] ?? (place.isEmpty ? "de-frankfurt" : place)
        (state, since, reason, arrives) = key == "iog_empty" ? ("failed", "", "balance_empty", .distantFuture) : ("connecting", "", "", Date().addingTimeInterval(1.5))
    case "off": (state, since, reason) = ("off", "", "")
    case "sign-in":
        guard let id = order["device"], let secret = order["key"], secret.hasPrefix("iog_"), order["customer"] != nil else { return ["error": "not_understood"] }
        (device, key, hasEnded, wasOn, state, since, reason) = (id, secret, false, false, "off", "", "")
    case "sign-out": (device, key, hasEnded, wasOn, state, since, reason) = ("", "", false, false, "off", "", "")
    default: return ["error": "not_understood"]
    }
    return status()
}

func serve() -> Never {
    signal(SIGPIPE, SIG_IGN)
    signal(SIGUSR1) { _ in isAnotherPerson.toggle() }
    signal(SIGUSR2) { _ in hasEnded = true }
    unlink(socketPath)
    let file = socket(AF_UNIX, SOCK_STREAM, 0)
    var address = sockaddr_un()
    address.sun_family = sa_family_t(AF_UNIX)
    let path = Array(socketPath.utf8)
    guard path.count < MemoryLayout.size(ofValue: address.sun_path) else { fail("the path of the socket is too long") }
    withUnsafeMutableBytes(of: &address.sun_path) { $0.copyBytes(from: path) }
    let length = socklen_t(MemoryLayout<sockaddr_un>.size)
    let isBound = withUnsafePointer(to: &address) { $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { bind(file, $0, length) } }
    guard isBound == 0, listen(file, 8) == 0, chmod(socketPath, 0o666) == 0 else { fail("the socket: \(String(cString: strerror(errno)))") }
    while true {
        let one = accept(file, nil, nil)
        guard one >= 0 else { continue }
        var patience = timeval(tv_sec: 2, tv_usec: 0)
        setsockopt(one, SOL_SOCKET, SO_RCVTIMEO, &patience, socklen_t(MemoryLayout<timeval>.size))
        var byte: UInt8 = 0
        var line = Data()
        while line.count < 4096, read(one, &byte, 1) == 1, byte != UInt8(ascii: "\n") { line.append(byte) }
        var said = (try? JSONSerialization.data(withJSONObject: answer(line), options: .sortedKeys)) ?? Data()
        said.append(UInt8(ascii: "\n"))
        _ = said.withUnsafeBytes { write(one, $0.baseAddress, $0.count) }
        close(one)
    }
}

// MARK: our server

/// One person, and everything is forgotten at the end. What the tests need to provoke:
/// - the address: `many@…` has asked too often, `broken@…` gets no mail, `stranger@…` is not invited;
/// - the code: 123456 is right, 000000 too old, 999999 one wrong try too many, and every other one wrong;
/// - `POST /test`: `available`, `gift`, `down` ("yes": no answer inside), `old` ("yes": every access has run out),
///   `out` ("yes": no renewal any more), `gone` (this key has been ended elsewhere), `full` ("yes": no new key).
struct Server {
    var secrets: [String: String] = [:]
    var number = 0
    var access = "", renewal = ""
    var devices: [[String: String]] = []
    var available = "1600000000", gift = "given", isDown = false, isFull = false

    /// The status, and what is said with it.
    mutating func answer(_ method: String, _ path: String, _ token: String, _ body: [String: String]) -> (Int, [String: Any]) {
        number += 1
        switch (method, path) {
        case ("POST", "/test"):
            available = body["available"] ?? available
            gift = body["gift"] ?? gift
            isDown = body["down"].map { $0 == "yes" } ?? isDown
            isFull = body["full"].map { $0 == "yes" } ?? isFull
            if body["old"] != nil { access = "old" }
            if body["out"] != nil { (access, renewal) = ("old", "old") }
            devices.removeAll { $0["id"] == body["gone"] }
            return (200, ["devices": devices])
        case ("POST", "/v1/auth/code"):
            let address = body["email"] ?? ""
            guard address.contains("."), let secret = body["browser"], Data(base64Encoded: secret)?.count == 32 else { return (400, [:]) }
            if address.hasPrefix("many@") { return (429, [:]) }
            if address.hasPrefix("broken@") { return (503, [:]) }
            secrets[address] = secret
            return (202, [:])
        case ("POST", "/v1/auth/code/use"):
            let address = body["email"] ?? ""
            guard body["browser"] == secrets[address] else { return (403, [:]) }
            switch body["code"] {
            case "123456": return address.hasPrefix("stranger@") ? (401, [:]) : (200, session())
            case "000000": return (410, [:])
            case "999999": return (429, [:])
            default: return (403, [:])
            }
        case ("POST", "/v1/auth/refresh"):
            return !renewal.isEmpty && body["refresh_token"] == renewal ? (200, session()) : (401, [:])
        case ("POST", "/v1/auth/sign-out"):
            (access, renewal) = ("", "")
            return (204, [:])
        default: break
        }
        if isDown { return (503, ["code": "unavailable", "message": "Later."]) }
        guard !access.isEmpty, token == access else { return (401, ["code": "unauthenticated"]) }
        switch (method, path) {
        case ("GET", "/api/v1/vpn/balance"): return (200, ["available": available, "price_per_gb": "1000000000", "gift": gift])
        case ("GET", "/api/v1/vpn/devices"): return (200, ["devices": devices])
        case ("POST", "/api/v1/vpn/devices"):
            let name = body["name"] ?? ""
            guard (1...60).contains(name.count) else { return (400, ["code": "invalid_argument"]) }
            if isFull { return (409, ["code": "failed_precondition", "message": "Not now."]) }
            let one = ["id": "device-\(number)", "name": name, "created_at": "2027-01-02T09:00:00Z"]
            devices.append(one)
            return (201, one.merging(["key": "iog_\(number)", "customer_id": "customer"]) { $1 })
        case ("POST", "/api/v1/provide/pairing-tokens"): return (201, ["id": "\(number)", "token": "permission-\(number)", "expires_in": 1800])
        case ("DELETE", _) where path.hasPrefix("/api/v1/vpn/devices/"):
            let before = devices.count
            devices.removeAll { path.hasSuffix("/" + $0["id"]!) }
            return devices.count < before ? (204, [:]) : (404, ["code": "not_found"])
        default: return (404, [:])
        }
    }

    private mutating func session() -> [String: Any] {
        (access, renewal) = ("access-\(number)", "renewal-\(number)")
        return ["access_token": access, "access_token_expires_at": ISO8601DateFormatter().string(from: Date().addingTimeInterval(900)), "refresh_token": renewal, "user": ["id": "person"]]
    }
}

func server() -> Never {
    signal(SIGPIPE, SIG_IGN)
    let file = socket(AF_INET, SOCK_STREAM, 0)
    var address = sockaddr_in()
    address.sin_family = sa_family_t(AF_INET)
    address.sin_addr.s_addr = inet_addr("127.0.0.1")
    var length = socklen_t(MemoryLayout<sockaddr_in>.size)
    let isBound = withUnsafeMutablePointer(to: &address) {
        $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { bind(file, $0, length) == 0 && listen(file, 8) == 0 && getsockname(file, $0, &length) == 0 }
    }
    guard isBound else { fail("the server: \(String(cString: strerror(errno)))") }
    FileHandle.standardOutput.write(Data("http://127.0.0.1:\(UInt16(bigEndian: address.sin_port))\n".utf8))
    var it = Server()
    let end = Data("\r\n\r\n".utf8)
    while true {
        let one = accept(file, nil, nil)
        guard one >= 0 else { continue }
        var patience = timeval(tv_sec: 2, tv_usec: 0)
        setsockopt(one, SOL_SOCKET, SO_RCVTIMEO, &patience, socklen_t(MemoryLayout<timeval>.size))
        var heard = Data()
        var part = [UInt8](repeating: 0, count: 4096)
        /// The head, and as much of the body as it promises.
        func whole() -> (head: [String], body: Data)? {
            guard let gap = heard.range(of: end) else { return nil }
            let head = String(decoding: heard[..<gap.lowerBound], as: UTF8.self).components(separatedBy: "\r\n")
            let size = head.first { $0.lowercased().hasPrefix("content-length:") }.flatMap { Int($0.dropFirst(15).trimmingCharacters(in: .whitespaces)) } ?? 0
            let body = heard[gap.upperBound...]
            guard body.count >= size else { return nil }
            return (head, Data(body))
        }
        while whole() == nil {
            let count = read(one, &part, part.count)
            guard count > 0 else { break }
            heard.append(contentsOf: part[0..<count])
        }
        if let (head, body) = whole(), let words = head.first?.split(separator: " "), words.count > 1 {
            let token = head.first { $0.lowercased().hasPrefix("authorization: bearer ") }.map { String($0.dropFirst(22)) } ?? ""
            let (status, said) = it.answer(String(words[0]), String(words[1]), token, (try? JSONSerialization.jsonObject(with: body)) as? [String: String] ?? [:])
            let text = status == 204 ? Data() : (try? JSONSerialization.data(withJSONObject: said)) ?? Data()
            let answer = Data("HTTP/1.1 \(status) -\r\nContent-Type: application/json\r\nContent-Length: \(text.count)\r\nConnection: close\r\n\r\n".utf8) + text
            _ = answer.withUnsafeBytes { write(one, $0.baseAddress, $0.count) }
        }
        close(one)
    }
}

// MARK: what else this Mac can do

/// As docs/contracts/earn-computer-v1.md says, with a file in the folder STAND_IN_PARTS instead of a real ioGrid. What a
/// test writes there counts: "whole", "account", "there", "on", "open", "nothing" (could stay), "starts" (it does not answer), and
/// "refuse": {"add": "no_room"} for an order that fails. Whatever comes over the network takes a second and a half.
func parts(_ words: [String]) -> Never {
    guard let folder = ProcessInfo.processInfo.environment["STAND_IN_PARTS"] else { fail("usage: STAND_IN_PARTS=<folder> iogrid-vpn parts") }
    let file = URL(fileURLWithPath: "\(folder)/parts.json"), takes = 1.5
    var it: [String: Any] = (try? JSONSerialization.jsonObject(with: Data(contentsOf: file))) as? [String: Any] ?? [:]
    func names(_ list: String) -> [String] { it[list] as? [String] ?? [] }
    func keep() { try? JSONSerialization.data(withJSONObject: it).write(to: file, options: .atomic) }
    func say(_ fields: [String: Any], _ status: Int32 = 0) -> Never {
        FileHandle.standardOutput.write(((try? JSONSerialization.data(withJSONObject: fields, options: .sortedKeys)) ?? Data()) + Data("\n".utf8))
        exit(status)
    }
    let what = words.first ?? "", one = words.count > 1 ? words[1] : ""
    if let code = (it["refuse"] as? [String: String])?[what] { say(["error": code], 1) }
    let sizes = ["iphone": 91_000_000_000, "models": 5_000_000_000]
    let isWhole = it["whole"] as? Bool ?? false
    switch what {
    case "":
        var work: [String: Any] = ["part": "", "step": "", "done": 0, "of": 0, "error": ""]
        if let part = it["fetches"] as? String, let since = it["since"] as? Double {
            let share = (Date().timeIntervalSince1970 - since) / takes, size = Double(sizes[part] ?? 15_000_000)
            if share < 1 { work = ["part": part, "step": "fetch", "done": share * size, "of": size, "error": ""] } else if !part.isEmpty {
                it["there"] = names("there") + [part]
                it["fetches"] = nil
                keep()
            }
        }
        // After it has come, the whole ioGrid needs a moment until it answers.
        let isAwaited = it["starts"] as? Bool == true || Date().timeIntervalSince1970 - (it["added"] as? Double ?? 0) < 1
        // Until then it says of each part that it is off.
        let there = names("there"), on = isAwaited ? [] : names("on"), open = names("open")
        let all = ["internet", "models", "programs", "iphone", "android", "tomorrow"].map { (id: String) -> [String: Any] in
            let isThere = isWhole && (sizes[id] == nil || there.contains(id)), size = sizes[id] ?? 0
            let cannot = id == "programs" && !on.contains("models") ? "Switch on AI models first." : ""
            let means = isWhole && !isAwaited ? ["\(id) means this.", "And that."] : []
            return ["id": id, "there": isThere, "on": on.contains(id), "open": open.contains(id), "state": on.contains(id) ? "on" : "off", "means": means, "cannot": cannot,
                    "words": "", "download_bytes": size, "disk_bytes": size]
        }
        let whole: [String: Any] = ["there": isWhole, "awaited": isAwaited, "download_bytes": 15_000_000]
        say(["parts": all, "whole": whole, "account": it["account"] as? String ?? "", "work": work])
    case "add":
        (it["fetches"], it["since"]) = ("", Date().timeIntervalSince1970)
        keep()
        usleep(UInt32(takes * 1_000_000))
        (it["fetches"], it["whole"], it["added"]) = (nil, true, Date().timeIntervalSince1970)
        keep()
        say([:])
    case "join":
        let given = (try? JSONSerialization.jsonObject(with: FileHandle.standardInput.readDataToEndOfFile())) as? [String: String]
        guard isWhole, given?["token"]?.hasPrefix("permission-") == true else { say(["error": "broken"], 1) }
        (it["account"], it["joins"]) = ("an…@example.com", (it["joins"] as? Int ?? 0) + 1)
    case "on":
        guard isWhole, it["account"] as? String ?? "" != "", words.contains("--agreed") else { say(["error": "broken"], 1) }
        it["on"] = names("on").filter { $0 != one } + [one]
        if sizes[one] != nil, !names("there").contains(one) { (it["fetches"], it["since"]) = (one, Date().timeIntervalSince1970) }
    case "off": it["on"] = names("on").filter { $0 != one }
    case "sizes":
        let all = names("there").compactMap { id in sizes[id].map { ["id": id, "name": id == "iphone" ? "Downloads for iPhone apps" : "AI models", "bytes": $0] as [String: Any] } }
        let settings: [[String: Any]] = it["nothing"] as? Bool == true ? [] : [["id": "settings", "name": "Settings", "bytes": 4096]]
        say(["kept_can": all + settings, "always_bytes": 48_000_000])
    case "remove":
        let kept = words.firstIndex(of: "--keep").map { words[$0 + 1].split(separator: ",").map(String.init) } ?? []
        // Without a word all of it stays.
        it["there"] = words.count == 1 ? names("there") : names("there").filter(kept.contains)
        (it["whole"], it["on"], it["removed"]) = (false, [String](), words.joined(separator: " "))
    default: fail("usage: iogrid-vpn parts [add|join|on|off|sizes|remove]")
    }
    keep()
    say([:])
}

// MARK: a service of the Mac

@discardableResult
func launchctl(_ words: String...) -> Bool {
    let it = Process()
    it.executableURL = URL(fileURLWithPath: "/bin/launchctl")
    it.arguments = words
    (it.standardOutput, it.standardError) = (FileHandle.nullDevice, FileHandle.nullDevice)
    guard (try? it.run()) != nil else { return false }
    it.waitUntilExit()
    return it.terminationStatus == 0
}

func stop() {
    launchctl("bootout", "system/\(job)")
    for _ in 0..<50 where launchctl("print", "system/\(job)") { usleep(200_000) }
}

func install() throws {
    guard geteuid() == 0 else { fail("sudo iogrid-vpn install") }
    let files = FileManager.default
    let own = URL(fileURLWithPath: CommandLine.arguments[0]).resolvingSymlinksInPath().path
    if own != program {
        try files.createDirectory(atPath: "/Library/PrivilegedHelperTools", withIntermediateDirectories: true)
        try? files.removeItem(atPath: program)
        try files.copyItem(atPath: own, toPath: program)
    }
    try files.createDirectory(atPath: "/usr/local/bin", withIntermediateDirectories: true)
    try files.createDirectory(atPath: folder, withIntermediateDirectories: true)
    unlink(command)
    try files.createSymbolicLink(atPath: command, withDestinationPath: program)
    let list: [String: Any] = ["Label": job, "ProgramArguments": [program, "serve"], "RunAtLoad": true, "KeepAlive": true, "ThrottleInterval": 1, "StandardErrorPath": journal]
    try PropertyListSerialization.data(fromPropertyList: list, format: .xml, options: 0).write(to: URL(fileURLWithPath: plist))
    chmod(plist, 0o644)
    stop()
    guard launchctl("bootstrap", "system", plist) else { fail("the service does not start") }
}

func uninstall() {
    guard geteuid() == 0 else { fail("sudo iogrid-vpn uninstall") }
    stop()
    for file in [plist, command, program, socketPath, journal, folder] { try? FileManager.default.removeItem(atPath: file) }
}

let words = Array(CommandLine.arguments.dropFirst())
if let at = words.firstIndex(of: "--socket"), at + 1 < words.count { socketPath = words[at + 1] }
needsKey = words.contains("--account")
wasOn = words.contains("--was-on")
switch words.first {
case "serve": serve()
case "server": server()
case "parts": parts(Array(words.dropFirst()))
case "install": do { try install() } catch { fail("\(error)") }
case "uninstall": uninstall()
case "version": print("stand-in")
default: fail("usage: iogrid-vpn serve|server|parts|install|uninstall|version")
}
