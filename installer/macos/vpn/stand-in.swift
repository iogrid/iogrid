// A stand-in for `iogrid-vpn`, for trials only. It answers at the socket as docs/contracts/vpn-computer-v1.md says and
// becomes a service of the Mac in the same way, and it carries nothing: nobody's connection changes. The tests of the
// menu (../statusbar/Tests) and of the package (../../test/vpn-package.sh) use it. No release has it in it: the
// Makefile beside this file says where the real one comes in.
//
//   swiftc stand-in.swift -o iogrid-vpn
//   iogrid-vpn serve [--socket <path>]      "us-ohio" is a place where nobody is there. Each code of 20 letters is that
//                                           of a paid month; five devices use the one that begins with F, and the
//                                           month of the one that begins with E is over. The signal USR1 brings
//                                           another person to the screen, and the next one you again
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
/// Who uses the paid month besides this Mac.
var others = ["iphone", "ipad", "windows", "android", "linux"].enumerated().map { ["device": "\($0)a5e00", "kind": $1, "this": false] as [String: Any] }
var hasMonth = false, isOver = false
var isAnotherPerson = false

func status() -> [String: Any] {
    if state == "connecting", Date() >= arrives {
        if place == "us-ohio" {
            (state, reason) = ("failed", "nobody_there")
        } else {
            (state, since) = ("on", ISO8601DateFormatter().string(from: Date()))
        }
    }
    return ["state": state, "place": place, "since": since, "reason": reason, "used_bytes": 912_680_550, "free_bytes": 2_147_483_648,
            "paid_until": hasMonth ? ISO8601DateFormatter().string(from: Date().addingTimeInterval(20 * 86400)) : "",
            "devices": hasMonth ? others.count + 1 : 0, "month_reason": isOver ? "month_over" : "", "version": "stand-in"]
}

func answer(_ line: Data) -> [String: Any] {
    if isAnotherPerson { return ["error": "not_allowed"] }
    guard let order = (try? JSONSerialization.jsonObject(with: line)) as? [String: String], let what = order["do"] else { return ["error": "not_understood"] }
    switch what {
    case "status": break
    case "places":
        return ["places": ["ch-zurich", "de-frankfurt", "gb-london", "jp-tokyo", "us-ohio", "us-virginia"].map { ["id": $0, "computers": 1] as [String: Any] }]
    case "on":
        place = order["place"] ?? (place.isEmpty ? "de-frankfurt" : place)
        (state, since, reason, arrives) = ("connecting", "", "", Date().addingTimeInterval(1.5))
    case "off": (state, since, reason) = ("off", "", "")
    case "month":
        let code = (order["code"] ?? "").filter { $0 != "-" }
        guard code.count == 20 else { return ["error": "no_month"] }
        if code.hasPrefix("F"), others.count == 5 { return ["error": "month_full", "devices": others] }
        isOver = code.hasPrefix("E")
        if isOver { return ["error": "month_over"] }
        hasMonth = true
    case "month-off":
        if let device = order["device"] { others.removeAll { $0["device"] as? String == device } } else { (hasMonth, isOver) = (false, false) }
    default: return ["error": "not_understood"]
    }
    return status()
}

func serve() -> Never {
    signal(SIGPIPE, SIG_IGN)
    signal(SIGUSR1) { _ in isAnotherPerson.toggle() }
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
        while line.count < 256, read(one, &byte, 1) == 1, byte != UInt8(ascii: "\n") { line.append(byte) }
        var said = (try? JSONSerialization.data(withJSONObject: answer(line), options: .sortedKeys)) ?? Data()
        said.append(UInt8(ascii: "\n"))
        _ = said.withUnsafeBytes { write(one, $0.baseAddress, $0.count) }
        close(one)
    }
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
if words.count == 3, words[1] == "--socket" { socketPath = words[2] }
switch words.first {
case "serve": serve()
case "install": do { try install() } catch { fail("\(error)") }
case "uninstall": uninstall()
case "version": print("stand-in")
default: fail("usage: iogrid-vpn serve|install|uninstall|version")
}
