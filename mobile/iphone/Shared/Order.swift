import Foundation

/// What the app asks of its tunnel. The tunnel is a program of its own and may start without the app (Siri, "always
/// on", after a restart of the iPhone), so an order holds everything it needs but the key of the device.
struct Order: Codable, Equatable, Sendable {
    var place: String
    var shield: Shield
    /// The number that an earlier version of the app made up, while its paid month runs. Empty for everybody else.
    var account = ""
    /// When that month is over. An order of version 2.5 does not say it.
    var until: Date?
    var customer: String
    /// Of WireGuard, in base64.
    var privateKey: String
    var publicKey: String
    /// "Through two countries": in at one of these, the nearest first, and out at the place.
    var entry: Entry?
    /// In disguise from the start (docs/adr/0028). Without it the tunnel does that only where nobody answers otherwise.
    var isDisguised: Bool?
    /// What our server has given this iPhone. It is not in the text: that lies in the settings of iOS, and this only in
    /// the keychain.
    var deviceKey: String?

    private enum CodingKeys: String, CodingKey { case place, shield, account, until, customer, privateKey, publicKey, entry, isDisguised }

    struct Entry: Codable, Equatable, Sendable {
        var places: [String]
        /// Of its own, so that the two computers cannot tell that it is the same phone. The keys of the order itself are
        /// not those of a way through one computer either.
        var privateKey: String
        var publicKey: String
    }

    /// The order for the first computer on the way.
    func into(_ place: String, by entry: Entry) -> Order {
        var first = self
        (first.place, first.privateKey, first.publicKey, first.entry, first.isDisguised) = (place, entry.privateKey, entry.publicKey, nil, nil)
        return first
    }

    /// Whom our server takes the phone for. With a key never for the old number.
    var pass: String { deviceKey ?? account }

    /// Nobody has signed in, or the month of the old number is over.
    var isAllowed: Bool { deviceKey != nil || (!account.isEmpty && until ?? .distantFuture > .now) }

    // MARK: from the app to the tunnel

    static let key = "order"
    private static let device = "device"

    var text: String { (try? JSONEncoder().encode(self)).map { String(decoding: $0, as: UTF8.self) } ?? "" }

    init?(text: Any?) {
        guard let text = text as? String, let order = try? JSONDecoder().decode(Order.self, from: Data(text.utf8)) else { return nil }
        self = order
    }

    init(place: String, shield: Shield, customer: String, privateKey: String, publicKey: String) {
        (self.place, self.shield, self.customer, self.privateKey, self.publicKey) = (place, shield, customer, privateKey, publicKey)
    }

    /// For one start of the tunnel. iOS does not keep these.
    var options: [String: NSObject] {
        var all = [Self.key: text as NSString]
        if let deviceKey { all[Self.device] = deviceKey as NSString }
        return all
    }

    /// iOS may start a tunnel with the values of an earlier start after they were saved anew, so the values of this
    /// very start come first.
    static func choose(options: [String: Any]?, saved: [String: Any]?) -> Order? {
        var order = Order(text: options?[key]) ?? Order(text: saved?[key])
        order?.deviceKey = options?[device] as? String
        return order
    }

    /// What the tunnel keeps for a start without the app: whose key it is, and the key.
    var kept: String? { deviceKey.map { "\(customer) \($0)" } }

    /// With the key that the tunnel has kept, if it is of the same customer.
    func with(kept: String?) -> Order {
        let words = kept?.split(separator: " ") ?? []
        guard account.isEmpty, deviceKey == nil, words.count == 2, words[0] == customer else { return self }
        var order = self
        order.deviceKey = String(words[1])
        return order
    }
}

/// What the app says to a tunnel that runs.
enum Message: Codable, Sendable {
    case report
    case go(Order, deviceKey: String?)
}

/// What a tunnel that runs says to the app.
struct Report: Codable, Equatable, Sendable {
    var place: String
    /// The first computer, where there are two.
    var entry: String?
    var since: Date
    /// Bytes since the start, over every place.
    var received: UInt64
    var sent: UInt64
    /// The tunnel looks for another computer at this moment. Nothing gets out beside it.
    var moving: Bool
    /// Both ends have mixed in a second key that a quantum computer does not open.
    var hasSecondKey: Bool
    /// The network of the phone cannot tell that this is a VPN.
    var isDisguised = false
    /// What our server has last said that there is.
    var left: Left?
    /// Why the last order was not carried out.
    var problem: Problem?
}

/// What can go wrong, as a person sees it. The numbers go through iOS from the tunnel to the app.
enum Problem: Int, Error, Codable, Equatable, Sendable, CustomNSError, LocalizedError {
    case nobodyThere = 1, noAnswer = 3, offline, serviceDown, notAllowed, broken, locked, silent, noEntry, stopped
    case usedUp = 13, signedOut, frozen, signInFirst, noWorkspace

    static let errorDomain = "io.iogrid.tunnel"
    var errorCode: Int { rawValue }

    init(_ error: Error) {
        let error = error as NSError
        if let own = error as? Problem {
            self = own
        } else if error.domain == Self.errorDomain, let own = Problem(rawValue: error.code) {
            self = own
        } else if error.domain == NSURLErrorDomain {
            self = [NSURLErrorNotConnectedToInternet, NSURLErrorNetworkConnectionLost, NSURLErrorDataNotAllowed].contains(error.code)
                ? .offline : .serviceDown
        } else if error.domain == "NEVPNErrorDomain" || error.domain == "NEConfigurationErrorDomain" {
            self = .notAllowed
        } else {
            self = .broken
        }
    }

    var errorDescription: String? { title }

    var title: String {
        switch self {
        case .nobodyThere: String(localized: "Nobody is there right now")
        case .noAnswer: String(localized: "This place does not answer")
        case .offline: String(localized: "You are offline")
        case .serviceDown: String(localized: "ioGrid does not answer")
        case .notAllowed: String(localized: "iPhone needs your permission")
        case .broken: String(localized: "That did not work")
        case .locked: String(localized: "Unlock your iPhone once")
        case .silent: String(localized: "No internet through this place")
        case .noEntry: String(localized: "No first computer is there")
        case .stopped: String(localized: "We have stopped your VPN")
        case .usedUp: String(localized: "Your GRID is used up.")
        case .signedOut: String(localized: "This phone was signed out.")
        case .frozen: String(localized: "We have stopped your account")
        case .signInFirst: String(localized: "Sign in first")
        case .noWorkspace: String(localized: "You have no workspace of your own")
        }
    }

    /// Empty where the title says it all.
    var advice: String {
        switch self {
        case .nobodyThere: String(localized: "The computer in this place is switched off. Pick another one.")
        case .noAnswer: String(localized: "Pick another place, or try once more.")
        case .offline: String(localized: "Look at your Wi-Fi or mobile data, then try again.")
        case .serviceDown: String(localized: "Try again in a minute.")
        case .notAllowed: String(localized: "Tap Connect again and choose Allow. iPhone asks only once.")
        case .broken: String(localized: "Try once more. If it stays so, restart the iPhone.")
        case .locked: String(localized: "Then ioGrid can connect.")
        case .silent: String(localized: "Its computer is there and nothing comes back. Pick another place.")
        case .noEntry: String(localized: "Try again in a minute, or switch “Extra privacy” off under Protection.")
        case .stopped, .frozen: String(localized: "Questions? Write to support@iogrid.org.")
        case .usedUp, .signedOut: ""
        case .signInFirst: String(localized: "Open ioGrid and enter your e-mail address.")
        case .noWorkspace: String(localized: "Make one on iogrid.org, then try again.")
        }
    }

    /// Another place may help.
    var elsewhere: Bool { [.nobodyThere, .noAnswer, .silent].contains(self) }

    /// Nothing that the tunnel can do helps, so it goes off.
    var isFinal: Bool { [.usedUp, .signedOut, .frozen, .signInFirst].contains(self) }
}
