import Foundation

/// A code went to this address. It counts only together with the secret, so nobody else can use it.
struct Asked: Codable, Equatable, Sendable {
    let address, secret: String
    var at = Date.now

    /// Our server takes it for ten minutes.
    var isGood: Bool { at.timeIntervalSinceNow > -600 }

    /// Only what nobody can mean: our server and the mail say the rest.
    static func isAddress(_ text: String) -> Bool {
        let parts = text.split(separator: "@", omittingEmptySubsequences: false)
        return parts.count == 2 && parts.allSatisfy { !$0.isEmpty && !$0.contains(" ") }
    }
}

/// Whoever has signed in (POST /v1/auth/code/use and /v1/auth/refresh).
struct Session: Codable, Sendable {
    struct User: Codable, Sendable { let id: String }

    var access_token: String
    var access_token_expires_at: String
    var refresh_token: String
    var user: User
    var email: String?

    var isFresh: Bool { Date(server: access_token_expires_at).map { $0 > .now.addingTimeInterval(30) } ?? false }
}

/// What this iPhone gets for its VPN at the sign-in, once (POST /api/v1/vpn/devices).
struct Device: Codable, Equatable, Sendable {
    let id, key, customer_id: String
    /// Who had signed in. We add it ourselves.
    var owner: String?

    /// Our server takes 1 to 60 characters.
    static func name(_ own: String) -> String {
        let name = own.trimmingCharacters(in: .whitespacesAndNewlines).prefix(60)
        return name.isEmpty ? "iPhone" : String(name)
    }
}

/// Who may connect from this iPhone.
enum Who: Equatable, Sendable {
    case nobody
    /// The number that an earlier version of the app made up, while its paid month runs.
    case number(until: Date)
    case device(Device)

    /// A device with a key never goes back to its number.
    static func now(_ device: Device?, paid: Date?) -> Who {
        if let device { return .device(device) }
        if let paid, paid > .now { return .number(until: paid) }
        return .nobody
    }

    /// Whether the app may say that nobody has signed in. Without an answer of our server there may be a paid month.
    static func isKnown(_ before: Bool, after fault: Problem?) -> Bool { before || fault == nil || fault == .signInFirst }
}

/// The notification of the tunnel, "The VPN is off". iOS asks the person once whether it may come.
enum Asking {
    /// Not in the first hour: somebody who has just come does not know yet what it is good for.
    static func isTime(since first: Date?, now: Date = .now) -> Bool { first.map { now.timeIntervalSince($0) > 3600 } ?? false }
}

/// What is left, and the first GRID that everybody gets (GET /api/v1/vpn/balance).
struct Purse: Decodable, Sendable {
    let available, price_per_gb: Amount
    let gift: String?
    let frozen: Bool?

    var left: Left { Left(available: available, price_per_gb: price_per_gb) }
}

/// GET /api/v1/workspaces.
struct Workspaces: Decodable {
    struct Workspace: Decodable { let id: ID, owner_user_id: ID? }
    struct ID: Decodable { let value: String }

    let workspaces: [Workspace]?

    /// Their own: an invitation to somebody else's must not move anybody out of it.
    func home(of user: String?) -> String? {
        let all = workspaces ?? []
        return (all.last(where: { $0.owner_user_id?.value == user }) ?? all.first)?.id.value
    }
}

/// Our server has said no, and why, where it has a word for it.
struct Refusal: Error {
    let status: Int
    var code: String?

    struct Word: Decodable { let code: String? }

    /// The same number means something else at the door than inside.
    enum Step { case address, code, inside }

    func words(at step: Step) -> String {
        switch code ?? "" {
        case "too_many_topups": return String(localized: "Too many purchases are not finished. Please try again in an hour.")
        case "amount_not_sold", "not_possible", "other_content": return String(localized: "You cannot buy this right now. You have paid nothing.")
        case "account_frozen": return String(localized: "Your GRID cannot be used right now. Write to us, and we tell you why.")
        default: break
        }
        switch (step, status) {
        case (.address, 400): return String(localized: "That is not an e-mail address.")
        case (.code, 401): return String(localized: "Only invited people can sign in for now, and this address is not invited yet.")
        case (_, 401): return String(localized: "Please sign in again.")
        case (.code, 400), (.code, 403): return String(localized: "That is not the code. Look at the newest mail.")
        case (_, 403): return String(localized: "Only an owner of this balance can do that.")
        case (_, 410): return String(localized: "This code is too old. Ask for a new one.")
        case (.code, 429): return String(localized: "Too many wrong tries. Ask for a new code.")
        case (_, 429): return String(localized: "Too many tries. Please wait an hour.")
        default: return String(localized: "ioGrid does not answer right now. Nothing is lost.")
        }
    }

    /// Why this iPhone has got no key.
    var problem: Problem {
        switch (status, code) {
        case (401, _): .signInFirst
        case (409, "no_workspace"): .noWorkspace
        case (403, "account_frozen"): .frozen
        default: .serviceDown
        }
    }
}
