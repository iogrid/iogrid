// The VPN of this Mac, as its menu sees it. The service `iogrid-vpn` does the work and runs without this
// app. What is said at its socket is written in docs/contracts/vpn-computer-v1.md.
//
// The switch shows what the service says and never what was clicked. So everything here comes from an answer.

import Foundation

struct VPNStatus: Equatable {
    enum State: String { case off, connecting, on, failed }

    var state = State.off
    /// Where it goes out or is on the way to; while it is off, the last one. Empty: none yet.
    var place = ""
    /// Since when the person is protected.
    var since: Date?
    /// A code of `VPNTrouble`.
    var reason = ""
    var used: UInt64 = 0
    /// Of each month. 0 with `used` 0: not known yet.
    var free: UInt64 = 0
    var paidUntil: Date?
    /// How many use the paid month whose code is on this Mac, with this one. 0: there is none.
    var devices = 0
    /// Why that month does not count here any more: a code of `VPNTrouble`.
    var monthReason = ""
    /// Of the service, which fetches its next one by itself.
    var version = ""

    /// nil: another program answers there.
    init?(_ fields: [String: Any]) {
        guard let word = fields["state"] as? String, let state = State(rawValue: word) else { return nil }
        self.state = state
        place = fields["place"] as? String ?? ""
        since = Self.date(fields["since"])
        reason = fields["reason"] as? String ?? ""
        used = (fields["used_bytes"] as? NSNumber)?.uint64Value ?? 0
        free = (fields["free_bytes"] as? NSNumber)?.uint64Value ?? 0
        paidUntil = Self.date(fields["paid_until"])
        devices = fields["devices"] as? Int ?? 0
        monthReason = fields["month_reason"] as? String ?? ""
        version = fields["version"] as? String ?? ""
    }

    var left: UInt64 { free > used ? free - used : 0 }
    /// Connecting, and until then this Mac is on its own connection for longer than a moment.
    var isBare: Bool { state == .connecting && since == nil && !reason.isEmpty }
    var share: Double { free == 0 ? 1 : Double(left) / Double(free) }

    /// The last day that is paid for the whole world, as the iPhone app counts it.
    func lastDay(at now: Date = Date()) -> String? {
        guard let until = paidUntil, until > now else { return nil }
        var style = Date.FormatStyle(locale: Locale(identifier: "en_GB")).day().month(.wide)
        style.timeZone = TimeZone(secondsFromGMT: 0)!
        return until.addingTimeInterval(-1).formatted(style)
    }

    private static func date(_ field: Any?) -> Date? {
        guard let text = field as? String, !text.isEmpty else { return nil }
        let reader = ISO8601DateFormatter()
        if let date = reader.date(from: text) { return date }
        reader.formatOptions.insert(.withFractionalSeconds)
        return reader.date(from: text)
    }
}

/// What the sign at the top of the screen shows.
struct VPNSign: Equatable {
    /// Of SF Symbols.
    let picture: String
    let words: String

    init(_ status: VPNStatus?) {
        switch status?.state {
        case .on: (picture, words) = ("bolt.horizontal.circle.fill", "ioGrid VPN: on")
        case .connecting where status?.isBare == true: (picture, words) = ("exclamationmark.circle", "ioGrid VPN: not protected now")
        // It has lost its way: whoever has no internet then sees here why.
        case .connecting where status?.since != nil: (picture, words) = ("ellipsis.circle", "ioGrid VPN: connecting again. Until then nothing leaves your Mac")
        case .connecting: (picture, words) = ("ellipsis.circle", "ioGrid VPN: connecting")
        case .off, .failed, nil: (picture, words) = ("bolt.horizontal.circle", "ioGrid VPN: off")
        }
    }
}

/// Why it does not work, in the words of the iPhone app.
struct VPNTrouble: Equatable {
    let title: String
    let advice: String

    init?(_ code: String) {
        switch code {
        case "": return nil
        case "nobody_there":
            (title, advice) = ("Nobody is there right now", "The computer in this place is switched off. Pick another one.")
        case "no_answer":
            (title, advice) = ("This place does not answer", "Pick another place, or try once more.")
        case "share_used":
            (title, advice) = ("Your free 2 GB are used up", "They begin anew on the first of the month.")
        case "stopped":
            (title, advice) = ("We have stopped your VPN", "Questions? Write to support@iogrid.org.")
        case "network_stopped":
            (title, advice) = ("No new free share is open from this network", "A paid month works here. Or try from another network.")
        case "many_new":
            (title, advice) = ("Many are joining right now", "Try again in a few minutes, or from another network.")
        case "offline":
            (title, advice) = ("You are offline", "Look at your network, then try again.")
        case "service_down":
            (title, advice) = ("ioGrid does not answer", "Try again in a minute.")
        case "no_way_beside":
            (title, advice) = ("The VPN cannot protect this Mac", "Another VPN or a firewall is in the way. Switch it off, then try again.")
        case Self.signIn:
            (title, advice) = ("This network wants a sign-in first", "Sign in on its page, as in a hotel. After that the VPN goes on by itself.")
        case "other_person":
            (title, advice) = ("Another person sat down at this Mac", "So the VPN has gone off. Switch it on if you want it.")
        case "interrupted":
            (title, advice) = ("The VPN has stopped by itself", "You are on your own connection now. Switch it on again.")
        case "not_allowed":
            (title, advice) = ("Somebody else sits at this Mac", "Only the person at the screen can switch the VPN.")
        case "no_month":
            (title, advice) = ("No paid month has this code", "Please look at it again.")
        case "month_full":
            (title, advice) = ("Five devices use this month", "Take one of them off, then this Mac can use it.")
        case "month_worn_out":
            (title, advice) = ("This month takes no more devices", "Ten different ones have used it. The next month takes new ones.")
        case "month_over":
            (title, advice) = ("The paid month is over", "The next one counts here too, once it is paid. If it has a new code, enter that one.")
        case "taken_off":
            (title, advice) = ("This Mac was taken off the month", "To bring it back, enter the code again.")
        case Self.silent:
            (title, advice) = ("The VPN does not run", "It starts again by itself. If it stays so, restart the Mac.")
        default:
            (title, advice) = ("That did not work", "Try once more. If it stays so, restart the Mac.")
        }
    }

    /// Ours, for a service that does not answer.
    static let silent = "silent"
    static let signIn = "sign_in"
    /// A network that wants a sign-in answers it with its own page. Apple's, and not encrypted for that reason.
    static let signInPage = URL(string: "http://captive.apple.com/hotspot-detect.html")!
}

/// Another device on the same month.
struct MonthDevice: Equatable, Identifiable {
    /// Only for taking it off.
    let id: String
    let kind: String

    init?(_ fields: [String: Any]) {
        guard let id = fields["device"] as? String else { return nil }
        self.id = id
        kind = fields["kind"] as? String ?? ""
    }

    /// Tells two iPhones apart: the iPhone app shows the same.
    var mark: String { String(id.prefix(4)).uppercased() }
    var name: String {
        ["iphone": "iPhone", "ipad": "iPad", "mac": "Mac", "windows": "Windows", "android": "Android", "linux": "Linux"][kind] ?? "ioGrid"
    }
    var icon: String {
        ["iphone": "iphone", "ipad": "ipad", "mac": "laptopcomputer", "windows": "pc", "android": "candybarphone", "linux": "terminal"][kind] ?? "desktopcomputer"
    }
}

enum VPNService {
    /// Is it on this Mac at all?
    static var isThere: Bool { FileManager.default.fileExists(atPath: "/Library/LaunchDaemons/io.iogrid.vpn.plist") }

    /// For osascript: macOS asks for the password, as it did when the VPN was installed. The script of the package belongs
    /// to root. On a Mac with the VPN alone it also ends this app.
    static let removal = """
        do shell script "'/Library/Application Support/iogrid-vpn/uninstall'" \
        with prompt "ioGrid takes the VPN off this Mac." with administrator privileges
        """

    /// Anything but an answer: a code of `VPNTrouble`.
    struct Refusal: Error, Equatable {
        let code: String
        /// With `month_full`: who uses it.
        var devices: [MonthDevice] = []
    }

    /// Ask, and wait for the one line of the answer. Not on the main thread.
    static func ask(_ what: String, _ more: [String: String] = [:], at socket: String = "/var/run/iogrid-vpn.sock") -> Result<[String: Any], Refusal> {
        let silent = Result<[String: Any], Refusal>.failure(Refusal(code: VPNTrouble.silent))
        // On a bad network the list of the places may take 15 seconds, and a month twice as long.
        guard case .success(let file) = IogriddIPC.open(socket, patience: 40) else {
            // The socket belongs to whoever sits at the screen, and macOS itself sends everybody else away.
            return access(socket, W_OK) != 0 && errno == EACCES ? .failure(Refusal(code: "not_allowed")) : silent
        }
        defer { close(file) }
        guard var line = try? JSONSerialization.data(withJSONObject: more.merging(["do": what]) { $1 }) else { return silent }
        line.append(UInt8(ascii: "\n"))
        // Whoever may not ask hears so, also when the other end has closed already. So a failed write is no answer yet.
        _ = line.withUnsafeBytes { write(file, $0.baseAddress, $0.count) }
        var heard = Data()
        var part = [UInt8](repeating: 0, count: 4096)
        while heard.count < 64 * 1024, !heard.contains(UInt8(ascii: "\n")) {
            let count = read(file, &part, part.count)
            guard count > 0 else { break }
            heard.append(contentsOf: part[0..<count])
        }
        guard let end = heard.firstIndex(of: UInt8(ascii: "\n")),
              let fields = (try? JSONSerialization.jsonObject(with: heard[..<end])) as? [String: Any]
        else { return silent }
        if let code = fields["error"] as? String {
            return .failure(Refusal(code: code, devices: (fields["devices"] as? [[String: Any]] ?? []).compactMap(MonthDevice.init)))
        }
        return .success(fields)
    }
}

/// What the panel shows. Used on the main thread only; the socket is asked beside it.
final class VPN: ObservableObject {
    /// The last answer. nil: none yet, a refusal, or the service does not run.
    @Published private(set) var status: VPNStatus?
    /// Where a computer is on now, by country and city.
    @Published private(set) var places: [Place]
    /// An order is under way, and a second click would be one too many.
    @Published private(set) var isAsking = false
    /// Of the last order or the last look, besides what the status says itself.
    @Published private(set) var refused = ""
    /// Of the list.
    @Published private(set) var placesRefused = ""
    @Published private(set) var month = Month()
    /// The person sees a new version for the first time. After a minute it is an old story.
    @Published private(set) var isNew = false

    /// What came of the last order about a month.
    struct Month {
        var isAsking = false
        /// A code of `VPNTrouble`.
        var refused = ""
        /// Who uses it, when there is no place for this Mac.
        var full: [MonthDevice] = []
    }

    /// It is on this Mac.
    var isThere = false { didSet { isThere ? look() : next?.cancel() } }
    /// Somebody looks at it.
    var isOpen = false { didSet { if isOpen { look(); findPlaces() } } }
    /// The sign at the top of the screen follows it.
    var changed: () -> Void = {}

    /// Roughly where this Mac is: the city that its clock is set to. Nobody is asked for the location.
    let here: Point?
    private let socket: String
    /// Keeps the version that the person has seen.
    private let kept: UserDefaults?
    private let queue = DispatchQueue(label: "org.iogrid.statusbar.vpn", qos: .userInitiated)
    private var next: DispatchWorkItem?
    private var silentSince: Date?

    init(socket: String = "/var/run/iogrid-vpn.sock", here: Point? = Zone.here, places: [Place] = [], status: VPNStatus? = nil, refused: String = "", month: Month = Month(), isNew: Bool = false,
         kept: UserDefaults? = nil) {
        self.socket = socket
        self.kept = kept
        self.isNew = isNew
        self.here = here
        self.places = places
        self.status = status
        self.refused = refused
        self.month = month
    }

    var trouble: VPNTrouble? { VPNTrouble(refused.isEmpty ? status?.reason ?? "" : refused) }

    /// What the service says, or for somebody who has not chosen yet the nearest of the large crossings. The service
    /// chooses in the same way.
    var place: Place? {
        if let id = status?.place, !id.isEmpty { return Place(id: id) }
        return suggested
    }

    var suggested: Place? {
        let hubs = places.filter(\.isHub)
        guard let here else { return hubs.first ?? places.first }
        return hubs.min { far($0, here) < far($1, here) } ?? places.first
    }

    private func far(_ place: Place, _ here: Point) -> Double { place.point.map(here.distance) ?? .infinity }

    /// The places of a search: city, country, or the two letters of the country.
    func places(for search: String) -> [Place] {
        let words = search.trimmingCharacters(in: .whitespaces)
        guard !words.isEmpty else { return places }
        return places.filter {
            $0.name.localizedStandardContains(words) || $0.countryName.localizedStandardContains(words)
                || $0.country.caseInsensitiveCompare(words) == .orderedSame
        }
    }

    func look() {
        ask("status")
    }

    /// Without a place: where the panel says.
    func go(to place: Place? = nil) {
        isAsking = true
        ask("on", (place ?? self.place).map { ["place": $0.id] } ?? [:])
    }

    func leave() {
        isAsking = true
        ask("off")
    }

    /// Use the month that has this code, or without one the month whose code is here. With `device` that one goes off it first.
    func enter(_ code: String = "", insteadOf device: MonthDevice? = nil) {
        // The service takes a line of 256 bytes, and no code is longer than this.
        let typed = String(code.filter(\.isASCII).prefix(48))
        askMonth((device.map { [("month-off", ["device": $0.id])] } ?? []) + [("month", typed.isEmpty ? [:] : ["code": typed])])
    }

    /// Take this Mac off the month.
    func leaveMonth() { askMonth([("month-off", [:])]) }

    /// Whoever opens the page hears nothing old, and who uses a month that is full.
    func openMonth() {
        month = Month()
        if status?.monthReason == "month_full" { enter() }
    }

    /// Not in the queue of the switch: our server may take long, and the person may want the VPN off.
    private func askMonth(_ orders: [(String, [String: String])]) {
        guard !month.isAsking else { return }
        month.isAsking = true
        DispatchQueue.global(qos: .userInitiated).async { [weak self, socket] in
            var answer = Result<[String: Any], VPNService.Refusal>.success([:])
            for (what, more) in orders {
                answer = VPNService.ask(what, more, at: socket)
                if case .failure = answer { break }
            }
            DispatchQueue.main.async {
                guard let self else { return }
                switch answer {
                case .success: self.month = Month()
                case .failure(let why): self.month = Month(refused: why.code, full: why.devices)
                }
                self.look()
            }
        }
    }

    /// For the end of this app: an order that waits for its answer. false: nobody has taken it.
    func leaveNow() -> Bool {
        queue.sync {
            // It may just be starting again, and then it goes on.
            for pause in [1.0, 2.0, 0] {
                if case .success = VPNService.ask("off", at: socket) { return true }
                Thread.sleep(forTimeInterval: pause)
            }
            return false
        }
    }

    private func ask(_ what: String, _ more: [String: String] = [:]) {
        next?.cancel()
        queue.async { [weak self, socket] in
            let answer = VPNService.ask(what, more, at: socket)
            DispatchQueue.main.async { self?.take(answer, isOrder: what != "status") }
        }
    }

    private func take(_ answer: Result<[String: Any], VPNService.Refusal>, isOrder: Bool) {
        if isOrder { isAsking = false }
        switch answer {
        case .success(let fields):
            silentSince = nil
            status = VPNStatus(fields)
            refused = status == nil ? "broken" : ""
        case .failure(let why) where why.code == VPNTrouble.silent:
            // It is just starting, or an update puts a new one there. That is no trouble yet.
            let since = silentSince ?? Date()
            silentSince = since
            status = nil
            refused = Date().timeIntervalSince(since) > 15 ? why.code : ""
        case .failure(let why):
            // What was true before may be over, and nobody reads "on" who is not told so.
            status = nil
            refused = why.code
        }
        compare()
        changed()
        lookLater()
    }

    /// The first version that is seen here is no news.
    private func compare() {
        guard let kept, let version = status?.version, !version.isEmpty else { return }
        let seen = kept.string(forKey: "version")
        guard seen != version, isOpen || seen == nil else { return }
        kept.set(version, forKey: "version")
        guard seen != nil else { return }
        isNew = true
        DispatchQueue.main.asyncAfter(deadline: .now() + 60) { [weak self] in self?.isNew = false }
    }

    /// Nobody tells this app when something changes. While the VPN is off and nobody looks, it hardly ever asks: each
    /// question may make the service ask ours.
    private func lookLater() {
        next?.cancel()
        guard isThere else { return }
        let pause: Double
        switch (status?.state, isOpen) {
        case (.connecting, _): pause = 0.5
        // Whoever is refused now may be told a moment later, and then the sign has to be right.
        case (nil, _): pause = refused != VPNTrouble.silent || isOpen ? 2 : 20
        case (_, true): pause = 1.5
        // Only the service of this Mac is asked so often.
        case (.on, false): pause = 3
        default: pause = 300
        }
        let work = DispatchWorkItem { [weak self] in self?.look() }
        next = work
        DispatchQueue.main.asyncAfter(deadline: .now() + pause, execute: work)
    }

    func findPlaces() {
        DispatchQueue.global(qos: .userInitiated).async { [weak self, socket] in
            let answer = VPNService.ask("places", at: socket)
            DispatchQueue.main.async {
                guard let self else { return }
                switch answer {
                case .success(let fields):
                    let all = (fields["places"] as? [[String: Any]] ?? []).filter { ($0["computers"] as? Int ?? 1) > 0 }
                    self.places = all.compactMap { $0["id"] as? String }.map(Place.init(id:))
                        .sorted { ($0.countryName, $0.name) < ($1.countryName, $1.name) }
                    self.placesRefused = ""
                case .failure(let why):
                    // The list of the last time stays.
                    self.placesRefused = why.code
                }
            }
        }
    }
}

enum Zone {
    /// From the table that every Mac has: "CH	+4723+00832	Europe/Zurich".
    static let here: Point? = {
        guard let table = try? String(contentsOfFile: "/usr/share/zoneinfo/zone.tab", encoding: .utf8) else { return nil }
        return point(of: TimeZone.current.identifier, in: table)
    }()

    static func point(of zone: String, in table: String) -> Point? {
        for line in table.split(separator: "\n") where !line.hasPrefix("#") {
            let parts = line.split(separator: "\t")
            guard parts.count > 2, parts[2] == zone else { continue }
            guard let middle = parts[1].dropFirst().firstIndex(where: { "+-".contains($0) }),
                  let north = degrees(parts[1][..<middle], digits: 2), let east = degrees(parts[1][middle...], digits: 3)
            else { return nil }
            return Point(latitude: north, longitude: east)
        }
        return nil
    }

    /// "+4723" or "+472300", and "-0711" with three digits for the degrees.
    private static func degrees(_ text: Substring, digits: Int) -> Double? {
        let number = text.dropFirst()
        guard let whole = Double(number.prefix(digits)), let minutes = Double(number.dropFirst(digits).prefix(2)) else { return nil }
        return (text.hasPrefix("-") ? -1 : 1) * (whole + minutes / 60)
    }
}
