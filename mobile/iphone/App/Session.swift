import Foundation

/// Whoever has signed in to the wallet (POST /v1/auth/code/use and /v1/auth/refresh).
struct Session: Codable, Sendable {
    struct User: Codable, Sendable { let id: String }

    var access_token: String
    var access_token_expires_at: String
    var refresh_token: String
    var user: User
    var email: String?

    var isFresh: Bool { Date(server: access_token_expires_at).map { $0 > .now.addingTimeInterval(30) } ?? false }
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
        case (_, 402): return String(localized: "You do not have enough GRID.")
        case (.code, 403): return String(localized: "That is not the code. Look at the newest mail.")
        case (_, 403): return String(localized: "Only an owner of this balance can do that.")
        case (_, 410): return String(localized: "This code is too old. Ask for a new one.")
        case (.code, 429): return String(localized: "Too many wrong tries. Ask for a new code.")
        case (_, 429): return String(localized: "Too many tries. Please wait an hour.")
        default: return String(localized: "ioGrid does not answer right now. Nothing is lost.")
        }
    }
}
