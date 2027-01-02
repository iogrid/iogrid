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
    /// Somebody is signed in here. nil: a service from before there were accounts.
    var signedIn: Bool?
    /// Whose key it has, by its number.
    var device = ""
    /// What is left, as our server counts it. Empty: not known yet.
    var available = ""
    /// Of the service, which fetches its next one by itself.
    var version = ""
    /// It was on when a version came that asks for a sign-in, and nobody has signed in since.
    var wasOn = false

    /// nil: another program answers there.
    init?(_ fields: [String: Any]) {
        guard let word = fields["state"] as? String, let state = State(rawValue: word) else { return nil }
        self.state = state
        place = fields["place"] as? String ?? ""
        since = Self.date(fields["since"])
        reason = fields["reason"] as? String ?? ""
        signedIn = fields["signed_in"] as? Bool
        device = fields["device"] as? String ?? ""
        available = fields["available"] as? String ?? ""
        version = fields["version"] as? String ?? ""
        wasOn = fields["was_on"] as? Bool ?? false
    }

    /// Connecting, and until then this Mac is on its own connection for longer than a moment.
    var isBare: Bool { state == .connecting && since == nil && !reason.isEmpty }

    static func date(_ field: Any?) -> Date? {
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
struct VPNTrouble: Equatable, Error {
    let title: String
    let advice: String

    init(title: String, advice: String = "") { (self.title, self.advice) = (title, advice) }

    init?(_ code: String) {
        switch code {
        case "": return nil
        case "nobody_there":
            (title, advice) = ("Nobody is there right now", "The computer in this place is switched off. Pick another one.")
        case "no_answer":
            (title, advice) = ("This place does not answer", "Pick another place, or try once more.")
        case Self.empty:
            (title, advice) = ("Your GRID is used up", "")
        case "share_used": // of a service from before there were accounts
            (title, advice) = ("Your free 2 GB are used up", "Update the VPN and sign in.")
        case "account_frozen", "stopped":
            (title, advice) = ("We have stopped your account", "Questions? Write to support@iogrid.org.")
        case Self.signedOut:
            (title, advice) = ("This Mac was signed out", "Sign in again.")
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
        case Self.silent:
            (title, advice) = ("The VPN does not run", "It starts again by itself. If it stays so, restart the Mac.")
        default:
            (title, advice) = ("That did not work", "Try once more. If it stays so, restart the Mac.")
        }
    }

    /// Ours, for a service that does not answer.
    static let silent = "silent"
    static let signIn = "sign_in"
    static let empty = "balance_empty"
    static let signedOut = "signed_out"
    /// A network that wants a sign-in answers it with its own page. Apple's, and not encrypted for that reason.
    static let signInPage = URL(string: "http://captive.apple.com/hotspot-detect.html")!
}

enum VPNService {
    /// Is it on this Mac at all?
    static var isThere: Bool { FileManager.default.fileExists(atPath: "/Library/LaunchDaemons/io.iogrid.vpn.plist") }

    /// Anything but an answer: a code of `VPNTrouble`.
    struct Refusal: Error, Equatable {
        let code: String
    }

    /// Ask, and wait for the one line of the answer. Not on the main thread.
    static func ask(_ what: String, _ more: [String: String] = [:], at socket: String = "/var/run/iogrid-vpn.sock") -> Result<[String: Any], Refusal> {
        let silent = Result<[String: Any], Refusal>.failure(Refusal(code: VPNTrouble.silent))
        // On a bad network our server may take long.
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
            return .failure(Refusal(code: code))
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
    /// The person sees a new version for the first time. After a minute it is an old story.
    @Published private(set) var isNew = false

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

    init(socket: String = "/var/run/iogrid-vpn.sock", here: Point? = Zone.here, places: [Place] = [], status: VPNStatus? = nil, refused: String = "", isNew: Bool = false,
         kept: UserDefaults? = nil) {
        self.socket = socket
        self.kept = kept
        self.isNew = isNew
        self.here = here
        self.places = places
        self.status = status
        self.refused = refused
    }

    /// The service is from before there were accounts, and its switch works without one.
    var isOld: Bool { status.map { $0.signedIn == nil } ?? false }

    var trouble: VPNTrouble? { VPNTrouble(reason) }
    private var reason: String { refused.isEmpty ? status?.reason ?? "" : refused }
    /// It is off because no GRID is left. That is said in large letters, and not a second time below.
    var isUsedUp: Bool { reason == VPNTrouble.empty }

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

    /// The key that our server has made for this Mac. The service keeps it, and this app forgets it. "": done, else a code of
    /// `VPNTrouble`.
    @MainActor
    func signIn(device: String, customer: String, key: String) async -> String {
        await tell("sign-in", ["device": device, "customer": customer, "key": key])
    }

    /// The VPN goes off, and the key is gone.
    @MainActor
    func signOut() async -> String { await tell("sign-out") }

    @MainActor
    private func tell(_ what: String, _ more: [String: String] = [:]) async -> String {
        let answer = await withCheckedContinuation { done in
            queue.async { [socket] in done.resume(returning: VPNService.ask(what, more, at: socket)) }
        }
        take(answer, isOrder: false)
        if case .failure(let why) = answer { return why.code }
        return ""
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
