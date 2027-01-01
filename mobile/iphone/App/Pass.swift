import Foundation
import Observation

/// The month of this iPhone. It asks our server with the number of the iPhone alone, and never with the sign-in of the
/// wallet.
@MainActor @Observable
final class Pass {
    static let shared = Pass()

    /// nil: not known.
    private(set) var plan: Plan?
    /// Another device has taken this iPhone off the month.
    private(set) var isTakenOff = false
    /// What this iPhone keeps for ever, so that it also finds the months after this one.
    private var kept = MonthCodes(nil)

    /// For the next device. nil: there is no month that one could take along.
    var code: MonthCode? { plan?.until != nil && plan?.devices != nil ? kept.now : nil }
    /// A month of version 2.4, which has no code.
    var isAlone: Bool { plan?.until != nil && kept.now == nil }

    private static let place = "iogrid.month.code"
    /// Where version 2.4 kept the secret of a month that is paid and not used yet.
    private static let old = "iogrid.month"
    private static let web = URLSession(configuration: .ephemeral)

    /// Also ends what was broken off, and finds what another device has paid.
    func refresh() async {
        if let month = Month(kept: Keychain.text(Self.old)), (try? await use(month)) == true { return }
        kept = MonthCodes(Keychain.text(Self.place))
        for code in kept.before { await finish(code) }
        if let code = kept.now, (try? await join(code)) == true { return }
        guard let me = try? Identity.mine(), let (data, status) = try? await ask("GET", "customers/\(me.customer)/plan", nil, key: me.number) else { return }
        switch status {
        case 200: adopt(data)
        case 401: plan = Plan.unused
        default: break
        }
    }

    /// The month to pay now. nil: none, because there is one more than the screen has shown. The answer to an earlier
    /// press was lost, or another device has paid. The code stays on the iPhone from here on, so whatever breaks on the
    /// way, nothing is paid twice.
    func next() async throws -> (month: Month, number: Int)? {
        let shown = plan?.months ?? 0
        if let month = Month(kept: try Keychain.read(Self.old)) {
            if try await use(month) { return nil }
            Keychain.remove(Self.old)
        }
        var paid = 0
        let code: MonthCode
        kept = MonthCodes(try Keychain.read(Self.place))
        if let mine = kept.now {
            code = mine
            if try await join(mine) { paid = plan?.months ?? 0 }
            if paid > shown { return nil }
        } else {
            code = MonthCode()
            try keep(code)
        }
        guard let month = code.month(paid + 1) else { throw Refusal(status: 409, code: "not_possible") }
        return (month, paid + 1)
    }

    /// Opens what was paid just now.
    func open(_ number: Int) async throws {
        guard let code = MonthCodes(try Keychain.read(Self.place)).now, try await join(code), (plan?.months ?? 0) >= number else { throw Refusal(status: 503) }
    }

    /// The month of another device. A person has entered its code, so an iPhone that was taken off is on it again.
    /// It can take the place of a device that is on it.
    func enter(_ code: MonthCode, insteadOf device: Plan.Device? = nil) async throws {
        kept = MonthCodes(try Keychain.read(Self.place))
        // A month that was paid here, and the answer was lost: then this iPhone needs no place on another one.
        if let mine = kept.now, mine != code, (try? await join(mine)) == true, self.code != nil { return }
        if let device { try await takeOff(device, of: code) }
        guard try await join(code, back: true) else { throw Refusal(status: 404) }
        try keep(code)
    }

    /// Takes a device off a month, also while it is connected.
    func takeOff(_ device: Plan.Device, of code: MonthCode) async throws {
        let (_, status) = try await ask("POST", "months/take-off", Ask(api_key: Identity.mine().number, secret: Month(of: code).secret, device: device.device), key: nil)
        // 404: another one was faster.
        guard status == 204 || status == 404 else { throw Refusal(status: status) }
        if device.this { forget() }
    }

    private func keep(_ code: MonthCode) throws {
        try change { $0.enter(code) }
        isTakenOff = false
    }

    private func forget() {
        try? change { $0.leave() }
        kept.leave()
    }

    private func change(_ how: (inout MonthCodes) -> Void) throws {
        var codes = MonthCodes(try Keychain.read(Self.place))
        how(&codes)
        Keychain.keep(codes.text, as: Self.place)
        guard try Keychain.read(Self.place) == codes.text else { throw Problem.locked }
        kept = codes
    }

    /// Opens what was paid with a code before this one. Without a clear answer it stays for the next time.
    private func finish(_ code: MonthCode) async {
        do {
            if let data = try await tell(code), try JSONDecoder().decode(Plan.self, from: data).complete != true { return }
        } catch {
            guard (error as? Refusal)?.code == "taken_off" else { return }
        }
        try? change { $0.drop(code) }
    }

    /// False: nobody has paid a month with this code.
    private func join(_ code: MonthCode, back: Bool = false) async throws -> Bool {
        guard let data = try await tell(code, back: back) else { return false }
        adopt(data)
        return true
    }

    /// nil: nobody has paid a month with this code.
    private func tell(_ code: MonthCode, back: Bool = false) async throws -> Data? {
        let (data, status) = try await ask("POST", "months", Ask(api_key: Identity.mine().number, secret: Month(of: code).secret, kind: "iphone", back: back), key: nil)
        switch status {
        case 200: return data
        case 404: return nil
        default:
            let said = try? JSONDecoder().decode(Refusal.Word.self, from: data)
            if said?.code == "taken_off", kept.now == code {
                forget()
                isTakenOff = true
            }
            throw Refusal(status: status, code: said?.code, devices: said?.devices)
        }
    }

    /// A month of version 2.4. False: it is not paid. Without a kind our server takes it as that version has left it.
    private func use(_ month: Month) async throws -> Bool {
        let (data, status) = try await ask("POST", "months", Ask(api_key: Identity.mine().number, secret: month.secret), key: nil)
        switch status {
        case 200:
            adopt(data)
            // They belong to a code, and this month has none.
            plan?.months = nil
            plan?.devices = nil
            Keychain.remove(Self.old)
            return true
        case 404: return false
        case 409:
            // Somebody else has it, so this secret opens nothing any more.
            Keychain.remove(Self.old)
            throw Refusal(status: status)
        default: throw Refusal(status: status)
        }
    }

    private func adopt(_ data: Data) {
        plan = try? JSONDecoder().decode(Plan.self, from: data)
        if plan?.until != nil, VPN.shared.problem == .shareUsed { VPN.shared.problem = nil }
    }

    /// What we send to the two calls of docs/contracts/vpn-month-v1.md.
    private struct Ask: Encodable {
        let api_key: String
        let secret: String
        var kind: String? = nil
        var back: Bool? = nil
        var device: String? = nil
    }

    private func ask(_ method: String, _ path: String, _ body: Ask?, key: String?) async throws -> (Data, Int) {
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
    func play(isPaid: Bool, stopped: String? = nil, devices: [String] = []) {
        plan = Plan(paid_until: isPaid ? Date.now.addingTimeInterval(30 * 86_400).formatted(.iso8601) : nil, used_bytes: 1_310_000_000, free_bytes: Plan.unused.free_bytes, stopped: stopped.map(Plan.Stop.init))
        guard !devices.isEmpty else { return }
        kept = MonthCodes("7K3M9QWX2ABT4HNRZ5E8")
        plan?.devices = devices.enumerated().map { Plan.Device(device: ["3f2a", "b41c", "07de", "9a55", "e860"][$0.offset], kind: $0.element, this: $0.offset == 0 && isPaid) }
    }
    #endif
}
