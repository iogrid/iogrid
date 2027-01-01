import Foundation
import Observation

/// The month of this iPhone. It asks our server with the number of the iPhone alone, and never with the sign-in of the
/// wallet.
@MainActor @Observable
final class Pass {
    static let shared = Pass()

    /// nil: not known.
    private(set) var plan: Plan?

    private static let place = "iogrid.month"
    private static let web = URLSession(configuration: .ephemeral)

    /// Also ends what was broken off: a month that is paid and not used yet.
    func refresh() async {
        if let month = Month(kept: Keychain.text(Self.place)), (try? await use(month)) == true { return }
        guard let me = try? Identity.mine(), let (data, status) = try? await ask("GET", "customers/\(me.customer)/plan", nil, key: me.number) else { return }
        switch status {
        case 200: plan = try? JSONDecoder().decode(Plan.self, from: data)
        case 401: plan = Plan.unused
        default: break
        }
    }

    /// The secret of the next month. It stays on the iPhone until the month is there, so whatever breaks on the way, the
    /// next press goes on with the same month and nothing is paid twice.
    func begin() throws -> (month: Month, isNew: Bool) {
        if let month = Month(kept: try Keychain.read(Self.place)) { return (month, false) }
        let month = Month()
        Keychain.keep(month.secret, as: Self.place)
        guard try Keychain.read(Self.place) == month.secret else { throw Problem.locked }
        return (month, true)
    }

    /// False: it is not paid.
    func use(_ month: Month) async throws -> Bool {
        let me = try Identity.mine()
        let (data, status) = try await ask("POST", "months", ["api_key": me.number, "secret": month.secret], key: nil)
        switch status {
        case 200:
            plan = try? JSONDecoder().decode(Plan.self, from: data)
            Keychain.remove(Self.place)
            if VPN.shared.problem == .shareUsed { VPN.shared.problem = nil }
            return true
        case 404: return false
        case 409:
            // Somebody else has it, so this secret opens nothing any more.
            Keychain.remove(Self.place)
            throw Refusal(status: status)
        default: throw Refusal(status: status)
        }
    }

    private func ask(_ method: String, _ path: String, _ body: [String: String]?, key: String?) async throws -> (Data, Int) {
        var request = URLRequest(url: Coordinator.base.appending(path: "v1/vpn/" + path), timeoutInterval: 15)
        request.httpMethod = method
        if let key { request.setValue(key, forHTTPHeaderField: "X-API-Key") }
        if let body {
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try JSONEncoder().encode(body)
        }
        let (data, answer) = try await Self.web.data(for: request)
        return (data, (answer as? HTTPURLResponse)?.statusCode ?? 0)
    }

    #if targetEnvironment(simulator)
    func play(isPaid: Bool, stopped: String? = nil) {
        plan = Plan(paid_until: isPaid ? Date.now.addingTimeInterval(30 * 86_400).formatted(.iso8601) : nil, used_bytes: 1_310_000_000, free_bytes: Plan.unused.free_bytes, stopped: stopped.map(Plan.Stop.init))
    }
    #endif
}
