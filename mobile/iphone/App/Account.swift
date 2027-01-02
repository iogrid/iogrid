import Foundation
import Observation
import UIKit

/// Who has signed in on this iPhone. There is one sign-in for the whole app: the VPN gets a key of its own from it, the
/// wallet asks with it (docs/contracts/account-app-v1.md). The tunnel only ever hears of the key.
@MainActor @Observable
final class Account {
    static let shared = Account()

    /// What somebody types.
    var address = ""
    private(set) var asked: Asked?
    private(set) var left: Left?
    /// The first GRID is on its way.
    private(set) var isGiftWaiting = false
    private(set) var isFrozen = false
    /// Somebody has ended the key of this iPhone on another device.
    private(set) var wasSignedOut = false
    private(set) var isBusy = false
    private(set) var trouble: String?
    /// False while nobody has told us yet whether the number of an earlier version runs on a paid month.
    private(set) var isKnown = false

    private var session: Session?
    private var device: Device?
    /// Until then a paid month runs, of the old number or of the account.
    private var paid: Date?

    @ObservationIgnored private var isOpen = false
    @ObservationIgnored private var renewal: Task<Session, Error>?
    @ObservationIgnored private var preparation: Task<Void, Error>?

    private static let sessionPlace = "iogrid.session", devicePlace = "iogrid.device", askedPlace = "iogrid.asked"
    private static let paidPlace = "month.until", overPlace = "month.over"

    var who: Who { .now(device, paid: paid) }
    /// This person, for what is not the VPN. It can end while the key of the VPN still counts.
    var person: (id: String, email: String)? { session.map { ($0.user.id, $0.email ?? "") } }
    var isIn: Bool { session != nil || who != .nobody }
    var canSignOut: Bool { session != nil || device != nil }
    var isUsedUp: Bool { left?.isUsedUp == true && !isPaid && !isGiftWaiting }
    private var isPaid: Bool { paid.map { $0 > .now } ?? false }

    private init() { try? open() }

    /// What this iPhone keeps. It gives nothing before somebody has unlocked it once.
    private func open() throws {
        guard !isOpen, !Pictures.isPlaying else { return }
        let kept = (try read(Session.self, at: Self.sessionPlace), try read(Device.self, at: Self.devicePlace), try read(Asked.self, at: Self.askedPlace))
        let hasNumber = try Identity.number() != nil, settings = UserDefaults.standard
        (session, device) = (kept.0, kept.1)
        // The app was closed between the mail and the digits.
        if let last = kept.2, last.isGood { asked = last }
        if hasNumber, device == nil { paid = settings.object(forKey: Self.paidPlace) as? Date }
        isKnown = !hasNumber || settings.bool(forKey: Self.overPlace)
        isOpen = true
    }

    private func read<Kept: Decodable>(_: Kept.Type, at place: String) throws -> Kept? {
        try Keychain.read(place).flatMap { try? JSONDecoder().decode(Kept.self, from: Data($0.utf8)) }
    }

    private func keep(_ value: some Encodable, at place: String) throws {
        let text = String(decoding: try JSONEncoder().encode(value), as: UTF8.self)
        Keychain.keep(text, as: place)
        guard try Keychain.read(place) == text else { throw Problem.locked }
    }

    // MARK: the door

    /// Sends the digits to the address, also once more. Without an answer those of the last mail still count.
    func ask() async {
        let to = asked?.address ?? address.trimmingCharacters(in: .whitespacesAndNewlines)
        guard Asked.isAddress(to) else {
            trouble = Refusal(status: 400).words(at: .address)
            return
        }
        await busy(.address) {
            let new = Asked(address: to, secret: Data((0..<32).map { _ in UInt8.random(in: .min ... .max) }).base64EncodedString())
            _ = try await send("POST", "/v1/auth/code", ["email": new.address, "browser": new.secret], token: nil)
            asked = new
            try? keep(new, at: Self.askedPlace)
        }
    }

    func anotherAddress() {
        (address, trouble) = (asked?.address ?? "", nil)
        forgetAsked()
    }

    func enter(_ code: String) async {
        guard let asked else { return }
        await busy(.code) {
            let data = try await send("POST", "/v1/auth/code/use", ["email": asked.address, "browser": asked.secret, "code": code], token: nil)
            var new = try JSONDecoder().decode(Session.self, from: data)
            new.email = asked.address
            if let device, device.owner != new.user.id {
                // Somebody else, and this is not the key for them.
                forget()
                await VPN.shared.close()
            }
            session = new
            try? keep(new, at: Self.sessionPlace)
            forgetAsked()
            (address, wasSignedOut) = ("", false)
            VPN.shared.problem = nil
        }
        if session != nil { await refresh() }
    }

    private func forgetAsked() {
        asked = nil
        Keychain.remove(Self.askedPlace)
    }

    /// The key ends first: as long as it counts somebody could connect with it. Without a net everything stays as it is.
    func signOut() async {
        await busy(.inside) {
            if let device, session != nil {
                do { _ = try await signed("DELETE", "/api/v1/vpn/devices/\(device.id)", nil as String?) } catch let no as Refusal where [401, 404].contains(no.status) {}
            }
            let hadKey = device != nil, last = session
            forget()
            if hadKey { await VPN.shared.close() }
            if let last { end(last) }
        }
    }

    /// Our server knows the key no more.
    func wasEnded() async {
        guard device != nil else { return }
        let last = session
        address = last?.email ?? ""
        forget()
        wasSignedOut = true
        if let last { end(last) }
        await VPN.shared.close()
    }

    private func forget() {
        if device != nil { paid = nil }
        (session, device, left, isGiftWaiting, isFrozen, trouble) = (nil, nil, nil, false, false, nil)
        [Self.sessionPlace, Self.devicePlace].forEach(Keychain.remove)
        forgetAsked()
        Wallet.shared.forget()
    }

    private func end(_ session: Session) {
        Task { _ = try? await send("POST", "/v1/auth/sign-out", ["refresh_token": session.refresh_token], token: nil) }
    }

    // MARK: the VPN

    /// Sees to it that this iPhone may connect: it has a key, or runs on the paid month of its old number. Whoever asks
    /// while it is under way waits for the same answer.
    func ready() async throws {
        if let preparation { return try await preparation.value }
        let task = Task<Void, Error> { try await prepare() }
        preparation = task
        defer { preparation = nil }
        try await task.value
    }

    private func prepare() async throws {
        try open()
        if device != nil { return }
        if try await hasMonth() { return }
        guard let mine = session else { throw Problem.signInFirst }
        do {
            let name = Device.name(UIDevice.current.name)
            var new = try JSONDecoder().decode(Device.self, from: await signed("POST", "/api/v1/vpn/devices", ["name": name]))
            new.owner = mine.user.id
            do {
                // Somebody has signed out while this was on its way.
                guard session?.user.id == mine.user.id else { throw Problem.signInFirst }
                try Identity.renew()
                try keep(new, at: Self.devicePlace)
            } catch {
                // A key that this iPhone cannot keep is nobody's.
                Keychain.remove(Self.devicePlace)
                _ = try? await send("DELETE", "/api/v1/vpn/devices/\(new.id)", nil as String?, token: (session ?? mine).access_token)
                throw error
            }
            (device, paid) = (new, nil)
        } catch let no as Refusal { throw no.problem }
    }

    /// Whoever had paid for a month before there was a sign-in keeps it until it is over. Our server says it once, and
    /// again at the end: another device may have paid the next one.
    private func hasMonth() async throws -> Bool {
        let settings = UserDefaults.standard
        guard let number = try Identity.number() else { return false }
        if isPaid { return true }
        if settings.bool(forKey: Self.overPlace) { return false }
        do { paid = try await Coordinator.plan(of: Identity.customer(of: number), key: number).until } catch Problem.signedOut {
            // It has never connected.
            paid = nil
        }
        isKnown = true
        settings.set(paid, forKey: Self.paidPlace)
        settings.set(!isPaid, forKey: Self.overPlace)
        return isPaid
    }

    /// What is left, and whether this iPhone is still signed in.
    func refresh() async {
        guard !Pictures.isPlaying, (try? open()) != nil else { return }
        let before = device
        var fault: Problem?
        do { try await ready() } catch { fault = Problem(error) }
        isKnown = Who.isKnown(isKnown, after: fault)
        // Neither may iOS start it by itself.
        if fault == .signInFirst, !isIn { return await VPN.shared.close() }
        if device != before { await VPN.shared.adopt() }
        if let device, device == before {
            do {
                let plan = try await Coordinator.plan(of: device.customer_id, key: device.key)
                guard device == self.device else { return }
                (left, paid) = (plan.balance ?? left, plan.until)
            } catch Problem.signedOut {
                guard device == self.device else { return }
                return await wasEnded()
            } catch {}
        }
        if session != nil, let purse: Purse = try? await get("/api/v1/vpn/balance"), session != nil {
            (left, isGiftWaiting, isFrozen) = (purse.left, purse.gift == "waiting", purse.frozen == true)
        }
        // "Always on" begins again with the next arrival.
        if isUsedUp, VPN.shared.phase == .off { await VPN.shared.disarm() }
    }

    /// Our server has said so, before it says how much there is.
    func usedUp() { left = Left(available: Amount(nano: 0), price_per_gb: left?.price_per_gb ?? Amount(nano: 1_000_000_000)) }

    /// The tunnel has heard it from our server.
    func heard(_ left: Left) { if device != nil, self.left != left { self.left = left } }

    // MARK: our server

    private func busy(_ step: Refusal.Step, _ work: () async throws -> Void) async {
        guard !isBusy else { return }
        (isBusy, trouble) = (true, nil)
        defer { isBusy = false }
        do { try await work() } catch { trouble = Self.words(error, at: step) }
    }

    static func words(_ error: Error, at step: Refusal.Step) -> String {
        if let no = error as? Refusal { return no.words(at: step) }
        return Problem(error) == .offline ? Problem.offline.title : String(localized: "ioGrid does not answer right now. Nothing is lost.")
    }

    func get<Answer: Decodable>(_ path: String) async throws -> Answer {
        try JSONDecoder().decode(Answer.self, from: await signed("GET", path, nil as String?))
    }

    func signed(_ method: String, _ path: String, _ body: (some Encodable)?) async throws -> Data {
        let first = try await token()
        do { return try await send(method, path, body, token: first) } catch let no as Refusal where no.status == 401 {
            let second = try await token(insteadOf: first)
            do { return try await send(method, path, body, token: second) } catch let no as Refusal where no.status == 401 {
                isOver(no)
                throw no
            }
        }
    }

    /// A token is good for a quarter of an hour. The one that renews it works once, so only one renewal runs at a time.
    private func token(insteadOf old: String? = nil) async throws -> String {
        guard let session else { throw Refusal(status: 401) }
        if session.isFresh, session.access_token != old { return session.access_token }
        if let renewal { return try await renewal.value.access_token }
        let task = Task<Session, Error> {
            do {
                let data = try await send("POST", "/v1/auth/refresh", ["refresh_token": session.refresh_token], token: nil)
                var new = try JSONDecoder().decode(Session.self, from: data)
                new.email = session.email
                // Somebody has signed out while this was on its way: then the new one ends too.
                guard self.session?.refresh_token == session.refresh_token else {
                    end(new)
                    throw Refusal(status: 401)
                }
                self.session = new
                try? keep(new, at: Self.sessionPlace)
                return new
            } catch let no as Refusal where no.status == 401 && self.session?.refresh_token == session.refresh_token {
                isOver(no)
                throw no
            }
        }
        renewal = task
        defer { renewal = nil }
        return try await task.value.access_token
    }

    /// The sign-in has ended. The key of the VPN has not.
    private func isOver(_ no: Refusal) {
        address = session?.email ?? ""
        session = nil
        Keychain.remove(Self.sessionPlace)
        trouble = no.words(at: .inside)
        Wallet.shared.forget()
    }

    /// Without a store on the disk: what somebody has stays with our server.
    private static let web = URLSession(configuration: .ephemeral)

    private func send(_ method: String, _ path: String, _ body: (some Encodable)?, token: String?) async throws -> Data {
        var request = URLRequest(url: URL(string: "https://api.iogrid.org" + path)!, timeoutInterval: 15)
        request.httpMethod = method
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        if let token { request.setValue("Bearer " + token, forHTTPHeaderField: "Authorization") }
        if let body {
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try JSONEncoder().encode(body)
        }
        let (data, answer) = try await Self.web.data(for: request)
        let status = (answer as? HTTPURLResponse)?.statusCode ?? 0
        guard (200..<300).contains(status) else {
            throw Refusal(status: status, code: (try? JSONDecoder().decode(Refusal.Word.self, from: data))?.code)
        }
        return data
    }

    #if targetEnvironment(simulator)
    /// Pictures of the app. nil: nobody has signed in.
    func play(left: Double?, asked: String? = nil, wasSignedOut: Bool = false) {
        (isKnown, self.wasSignedOut) = (true, wasSignedOut)
        self.asked = asked.map { Asked(address: $0, secret: "") }
        guard let left else { return }
        session = Session(access_token: "", access_token_expires_at: "", refresh_token: "", user: .init(id: ""), email: "you@example.org")
        device = Device(id: "", key: "", customer_id: "")
        self.left = Left(available: Amount(nano: Int64(left * 1e9)), price_per_gb: Amount(nano: 1_000_000_000))
    }
    #endif
}
