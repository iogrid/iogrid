import Foundation

/// What the app asks of its tunnel. The tunnel is a program of its own and may start without the app (Siri, "always
/// on", after a restart of the iPhone), so an order holds everything it needs.
struct Order: Codable, Equatable, Sendable {
    var place: String
    var shield: Shield
    /// The number that stands for this customer. There is no name and no mail behind it.
    var account: String
    var customer: String
    /// Of WireGuard, in base64.
    var privateKey: String
    var publicKey: String
    /// "Through two countries": in at one of these, the nearest first, and out at the place.
    var entry: Entry?
    /// In disguise from the start (docs/adr/0028). Without it the tunnel does that only where nobody answers otherwise.
    var isDisguised: Bool?

    struct Entry: Codable, Equatable, Sendable {
        var places: [String]
        /// Of its own, so that the two computers cannot tell that it is the same phone. The keys of the order itself are
        /// not those of a way through one computer either.
        var privateKey: String
        var publicKey: String
    }

    /// The order for the first computer on the way.
    func into(_ place: String, by entry: Entry) -> Order {
        Order(place: place, shield: shield, account: account, customer: customer, privateKey: entry.privateKey, publicKey: entry.publicKey)
    }

    static let key = "order"

    var text: String { (try? JSONEncoder().encode(self)).map { String(decoding: $0, as: UTF8.self) } ?? "" }

    init?(text: Any?) {
        guard let text = text as? String, let order = try? JSONDecoder().decode(Order.self, from: Data(text.utf8)) else { return nil }
        self = order
    }

    init(place: String, shield: Shield, account: String, customer: String, privateKey: String, publicKey: String, entry: Entry? = nil) {
        (self.place, self.shield, self.account) = (place, shield, account)
        (self.customer, self.privateKey, self.publicKey, self.entry) = (customer, privateKey, publicKey, entry)
    }

    /// iOS may start a tunnel with the values of an earlier start after they were saved anew, so the values of this
    /// very start come first.
    static func choose(options: [String: Any]?, saved: [String: Any]?) -> Order? {
        Order(text: options?[key]) ?? Order(text: saved?[key])
    }
}

/// What the app says to a tunnel that runs.
enum Message: Codable, Sendable {
    case report
    case go(Order)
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
    /// Why the last order was not carried out.
    var problem: Problem?
}

/// What can go wrong, as a person sees it. The numbers go through iOS from the tunnel to the app.
enum Problem: Int, Error, Codable, Equatable, Sendable, CustomNSError, LocalizedError {
    case nobodyThere = 1, shareUsed, noAnswer, offline, serviceDown, notAllowed, broken, locked, silent, noEntry, stopped, networkStopped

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
        case .shareUsed: String(localized: "Your free 2 GB are used up")
        case .noAnswer: String(localized: "This place does not answer")
        case .offline: String(localized: "You are offline")
        case .serviceDown: String(localized: "ioGrid does not answer")
        case .notAllowed: String(localized: "iPhone needs your permission")
        case .broken: String(localized: "That did not work")
        case .locked: String(localized: "Unlock your iPhone once")
        case .silent: String(localized: "No internet through this place")
        case .noEntry: String(localized: "No first computer is there")
        case .stopped: String(localized: "We have stopped your VPN")
        case .networkStopped: String(localized: "No new free share is open from this network")
        }
    }

    var advice: String {
        switch self {
        case .nobodyThere: String(localized: "The computer in this place is switched off. Pick another one.")
        case .shareUsed: String(localized: "They begin anew on the first of the month.")
        case .noAnswer: String(localized: "Pick another place, or try once more.")
        case .offline: String(localized: "Look at your Wi-Fi or mobile data, then try again.")
        case .serviceDown: String(localized: "Try again in a minute.")
        case .notAllowed: String(localized: "Tap Connect again and choose Allow. iPhone asks only once.")
        case .broken: String(localized: "Try once more. If it stays so, restart the iPhone.")
        case .locked: String(localized: "Then ioGrid can connect.")
        case .silent: String(localized: "Its computer is there and nothing comes back. Pick another place.")
        case .noEntry: String(localized: "Try again in a minute, or switch “Extra privacy” off under Protection.")
        case .stopped: String(localized: "Questions? Write to support@iogrid.org.")
        case .networkStopped: String(localized: "A paid month works here. Or switch between Wi-Fi and mobile data.")
        }
    }

    /// Another place may help.
    var elsewhere: Bool { [.nobodyThere, .noAnswer, .silent].contains(self) }

    /// With a paid month it goes on.
    var endsWithAMonth: Bool { self == .shareUsed || self == .networkStopped }
}
