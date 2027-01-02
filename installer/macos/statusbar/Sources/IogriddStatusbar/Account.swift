// Who is signed in on this Mac: a code by mail, as in the iPhone app, and then a key of its own for the VPN
// (docs/contracts/account-app-v1.md). The session lies in the Keychain. The key goes to the VPN service, and this app
// forgets it.

import Foundation
import Security
import SystemConfiguration

struct Session: Codable, Equatable {
    struct User: Codable, Equatable { let id: String }

    var access_token: String
    var access_token_expires_at: String
    var refresh_token: String
    var user: User
    var email: String?
    /// The key of this Mac, by its number.
    var device: String?
    /// This Mac works for the account, since this sign-in.
    var joined: Bool?

    var isFresh: Bool { VPNStatus.date(access_token_expires_at).map { $0.timeIntervalSinceNow > 30 } ?? false }
}

/// Where the session lies.
protocol Keeper {
    func read() -> Data?
    /// nil: nothing stays.
    func write(_ data: Data?)
}

struct Keychain: Keeper {
    var service = "org.iogrid.statusbar"

    private var item: [CFString: Any] { [kSecClass: kSecClassGenericPassword, kSecAttrService: service, kSecAttrAccount: "session"] }

    func read() -> Data? {
        var found: CFTypeRef?
        let order = item.merging([kSecReturnData: true, kSecMatchLimit: kSecMatchLimitOne]) { $1 }
        return SecItemCopyMatching(order as CFDictionary, &found) == errSecSuccess ? found as? Data : nil
    }

    func write(_ data: Data?) {
        guard let data else {
            SecItemDelete(item as CFDictionary)
            return
        }
        guard SecItemUpdate(item as CFDictionary, [kSecValueData: data] as CFDictionary) == errSecItemNotFound else { return }
        SecItemAdd(item.merging([kSecValueData: data, kSecAttrLabel: "ioGrid"]) { $1 } as CFDictionary, nil)
    }
}

/// Our server.
struct Server {
    var address = URL(string: "https://api.iogrid.org")!

    /// It has said no. Without an answer the status is 0 and the code one of `VPNTrouble`.
    struct No: Error, Equatable {
        let status: Int
        var code = ""
        var message = ""
    }

    private static let line: URLSession = {
        let plan = URLSessionConfiguration.ephemeral
        plan.timeoutIntervalForRequest = 20
        return URLSession(configuration: plan)
    }()

    func ask(_ method: String, _ path: String, _ body: [String: String]? = nil, as token: String? = nil) async throws -> Data {
        guard let url = URL(string: path, relativeTo: address) else { throw No(status: 400) }
        var request = URLRequest(url: url)
        request.httpMethod = method
        if let body {
            request.httpBody = try JSONEncoder().encode(body)
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        }
        if let token { request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization") }
        let data: Data, answer: URLResponse
        do { (data, answer) = try await Self.line.data(for: request) } catch {
            let why = (error as? URLError)?.code
            throw No(status: 0, code: why == .notConnectedToInternet || why == .networkConnectionLost ? "offline" : "service_down")
        }
        let status = (answer as? HTTPURLResponse)?.statusCode ?? 0
        guard (200..<300).contains(status) else {
            struct Why: Decodable { let code, message: String? }
            let why = try? JSONDecoder().decode(Why.self, from: data)
            throw No(status: status, code: why?.code ?? "", message: why?.message ?? "")
        }
        return data
    }
}

/// "1600000000" is "1.6": whole thousand-millionths of a GRID. Rounded down, so that nobody reads more than there is.
func gridText(_ amount: String) -> String? {
    guard !amount.isEmpty, amount.allSatisfy({ "-0123456789".contains($0) }), let whole = Decimal(string: amount) else { return nil }
    var (exact, rounded) = (max(0, whole) / 1_000_000_000, Decimal())
    NSDecimalRound(&rounded, &exact, 2, .down)
    return rounded.formatted(.number.precision(.fractionLength(0...2)).locale(Locale(identifier: "en_GB")))
}

@MainActor
final class Account: ObservableObject {
    enum Step: Equatable {
        case address
        /// A code has gone to this address.
        case code(String)
        case signedIn(String)
    }

    struct Device: Decodable, Identifiable, Equatable {
        let id, name: String
        var created_at = ""
    }

    @Published private(set) var step: Step
    @Published private(set) var isAsking = false
    /// One line at the field.
    @Published private(set) var wrong: String
    @Published private(set) var devices: [Device]
    /// What is left, as `gridText` reads it. Empty: not known yet.
    @Published private(set) var available: String
    /// The first GRID is on the way.
    @Published private(set) var isGiftWaiting: Bool
    @Published private(set) var trouble: VPNTrouble?
    /// The VPN was on before this Mac had to be signed in, and nobody has signed in since.
    @Published private(set) var wasOn = false

    let name: String
    private let vpn: VPN
    /// The VPN on this Mac is from before there were accounts.
    var isVPNOld: Bool { vpn.isOld }
    private let server: Server
    private let keeper: Keeper
    private var session: Session?
    /// Binds the code to this app: whoever reads only the mail cannot use it.
    private var secret = ""
    private var renewal: Task<Session, Error>?
    private var isFrozen = false
    private var isSettling = false
    private var settled: Word?
    private var nextTry = Date.distantPast
    /// The last amount that the service has said.
    private var heard = ""

    /// What the service says about its key.
    private struct Word: Equatable {
        let isIn: Bool?, device: String, isOut: Bool

        init(_ status: VPNStatus) {
            (isIn, device, isOut) = (status.signedIn, status.device, status.reason == VPNTrouble.signedOut)
        }
    }

    init(vpn: VPN, server: Server = Server(), keeper: Keeper = Keychain(), name: String = Account.computer) {
        (self.vpn, self.server, self.keeper, self.name) = (vpn, server, keeper, name)
        session = keeper.read().flatMap { try? JSONDecoder().decode(Session.self, from: $0) }
        step = session.map { .signedIn($0.email ?? "") } ?? .address
        wrong = ""
        devices = []
        available = ""
        isGiftWaiting = false
        own = session?.device ?? ""
    }

    /// For a picture.
    init(vpn: VPN, name: String, step: Step, device: String = "", wrong: String = "", devices: [Device] = [], available: String = "", isGiftWaiting: Bool = false) {
        struct Nowhere: Keeper {
            func read() -> Data? { nil }
            func write(_ data: Data?) {}
        }
        (self.vpn, self.server, self.keeper, self.name) = (vpn, Server(), Nowhere(), name)
        self.step = step
        self.wrong = wrong
        self.devices = devices
        self.available = available
        self.isGiftWaiting = isGiftWaiting
        own = device
    }

    /// As the person has named it in the System Settings. Our server takes 60 characters.
    nonisolated static var computer: String {
        let name = (SCDynamicStoreCopyComputerName(nil, nil) as String? ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        return name.isEmpty ? "Mac" : String(name.prefix(60))
    }

    /// As our server shortens an address for the screen of a computer: "anna@example.com" is "an…@example.com".
    nonisolated static func short(_ email: String) -> String {
        guard let at = email.lastIndex(of: "@") else { return "" }
        let name = email[..<at]
        return "\(name.prefix(name.count < 4 ? 1 : 2))…\(email[at...])".lowercased()
    }

    var isSignedIn: Bool { if case .signedIn = step { return true } else { return false } }
    /// The key of this Mac, by its number.
    @Published private(set) var own = ""
    var grid: String? { gridText(available) }
    var isUsedUp: Bool { grid == "0" && !isGiftWaiting }

    // MARK: in

    func askForCode(_ typed: String) async {
        let address = typed.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !isAsking else { return }
        guard address.contains("@"), !address.hasPrefix("@"), !address.hasSuffix("@") else { return wrong = "That is not an email address." }
        (isAsking, wrong) = (true, "")
        defer { isAsking = false }
        secret = Data((0..<32).map { _ in UInt8.random(in: 0...255) }).base64EncodedString()
        do {
            _ = try await server.ask("POST", "/v1/auth/code", ["email": address, "browser": secret])
            step = .code(address)
        } catch { wrong = Self.words(error, isCode: false) }
    }

    func useCode(_ code: String) async {
        guard case .code(let address) = step, !isAsking else { return }
        (isAsking, wrong) = (true, "")
        defer { isAsking = false }
        do {
            let data = try await server.ask("POST", "/v1/auth/code/use", ["email": address, "browser": secret, "code": code])
            session = try JSONDecoder().decode(Session.self, from: data)
            session?.email = address
            keep()
            secret = ""
            await settle()
            // Somebody may have been sent away on the way.
            if session != nil { step = .signedIn(address) }
            await look()
        } catch { wrong = Self.words(error, isCode: true) }
    }

    func changeAddress() {
        (step, wrong, secret) = (.address, "", "")
    }

    static func words(_ error: Error, isCode: Bool) -> String {
        let no = error as? Server.No ?? Server.No(status: 500)
        switch (isCode, no.status) {
        case (_, 0) where no.code == "offline": return "You are offline."
        case (false, 400): return "That is not an email address."
        case (true, 401): return "This address is not invited yet."
        case (true, 400), (true, 403): return "That is not the code. Look at the newest mail."
        case (true, 410): return "This code is too old. Send a new one."
        case (true, 429): return "Too many wrong tries. Send a new code."
        case (false, 429): return "Too many tries. Wait an hour."
        default: return "ioGrid does not answer. Try again in a minute."
        }
    }

    // MARK: the key of this Mac

    /// After each answer of the service.
    func follow() {
        guard let status = vpn.status else { return }
        if !status.available.isEmpty, status.available != heard {
            heard = status.available
            if isSignedIn, status.device == own { available = heard }
        }
        let was = !isSignedIn && status.wasOn
        if was != wasOn { wasOn = was }
        guard isSignedIn, status.signedIn != nil, !isSettling, Word(status) != settled || (trouble != nil && Date() > nextTry) else { return }
        Task { await settle() }
    }

    /// The service, our server and this app have to speak of the same key. A service from before there were accounts says
    /// nothing about one and gets none.
    func settle() async {
        guard let session, let status = vpn.status, let isIn = status.signedIn, !isSettling else { return }
        isSettling = true
        defer { isSettling = false }
        (settled, nextTry) = (Word(status), Date().addingTimeInterval(60))
        do {
            try await list()
            let all = devices.map(\.id)
            if isIn, status.reason != VPNTrouble.signedOut, all.contains(status.device) {
                if session.device != status.device {
                    self.session?.device = status.device
                    keep()
                }
            } else if let old = session.device, !all.contains(old) {
                // On another device somebody has signed this Mac out.
                if isIn, status.device == old { _ = await vpn.signOut() }
                let token = self.session?.refresh_token
                forget("This Mac was signed out.")
                if let token { _ = try? await server.ask("POST", "/v1/auth/sign-out", ["refresh_token": token]) }
                return
            } else {
                // Somebody else's, or one that has ended.
                if isIn { try await takeOut() }
                try await makeKey(insteadOf: session.device)
            }
            trouble = isFrozen ? Self.frozen : nil
        } catch {
            guard self.session != nil else { return }
            // Nobody can say now whose key that is.
            if !isOwn { try? await takeOut() }
            settled = vpn.status.map(Word.init)
            trouble = Self.trouble(error)
        }
    }

    /// The key in the service is the one of the person who is signed in. True as well where nobody is, or there is no key.
    private var isOwn: Bool {
        guard session != nil else { return true }
        guard let status = vpn.status else { return !own.isEmpty }
        return status.signedIn != true || status.device == own
    }

    /// The VPN goes off, and the key is out of the service.
    private func takeOut() async throws {
        if let trouble = VPNTrouble(await vpn.signOut()) { throw trouble }
    }

    private func makeKey(insteadOf old: String?) async throws {
        struct Made: Decodable { let id, key, customer_id: String }
        let made = try JSONDecoder().decode(Made.self, from: await inside("POST", "/api/v1/vpn/devices", ["name": name]))
        let why = await vpn.signIn(device: made.id, customer: made.customer_id, key: made.key)
        guard why.isEmpty else {
            // Nobody has this key, so it must not stay good.
            try? await end(made.id)
            throw VPNTrouble(why) ?? VPNTrouble("broken")!
        }
        settled = vpn.status.map(Word.init)
        session?.device = made.id
        keep()
        if let old { try? await end(old) }
        try await list()
    }

    /// The switch. Whoever has no key yet, because our server did not answer, gets it now. Nobody goes on with the key of
    /// somebody else.
    func go(to place: Place? = nil) async {
        if vpn.status?.signedIn == false || !isOwn { await settle() }
        if vpn.status?.signedIn != false, isOwn { vpn.go(to: place) }
    }

    private static let frozen = VPNTrouble("account_frozen")

    private static func trouble(_ error: Error) -> VPNTrouble {
        if let trouble = error as? VPNTrouble { return trouble }
        let no = error as? Server.No ?? Server.No(status: 500)
        switch no.status {
        case 409 where !no.message.isEmpty: return VPNTrouble(title: no.message)
        case 429: return VPNTrouble(title: "Too many tries", advice: "Wait an hour.")
        default: return VPNTrouble(no.code == "offline" ? "offline" : "service_down")!
        }
    }

    // MARK: what there is

    /// Somebody opens the window or the panel.
    func look() async {
        guard session != nil else { return }
        struct Balance: Decodable { let available: String, gift: String?, frozen: Bool? }
        guard let data = try? await inside("GET", "/api/v1/vpn/balance"), let balance = try? JSONDecoder().decode(Balance.self, from: data), session != nil else { return }
        (available, isGiftWaiting, isFrozen) = (balance.available, balance.gift == "waiting", balance.frozen == true)
        if isFrozen { trouble = Self.frozen } else if trouble == Self.frozen { trouble = nil }
    }

    private func list() async throws {
        struct All: Decodable { let devices: [Device] }
        devices = try JSONDecoder().decode(All.self, from: await inside("GET", "/api/v1/vpn/devices")).devices
    }

    // MARK: out

    /// The key ends at our server first: without that a copy of it would stay good.
    func signOut() async {
        while isSettling { try? await Task.sleep(nanoseconds: 50_000_000) }
        guard let session, !isAsking else { return }
        (isAsking, isSettling, wrong) = (true, true, "")
        defer { (isAsking, isSettling) = (false, false) }
        do { if let device = session.device { try await end(device) } } catch {
            // Without a session nobody can end it there any more, and here it goes all the same.
            if self.session != nil { return wrong = Self.words(error, isCode: false) }
        }
        _ = await vpn.signOut()
        if let token = self.session?.refresh_token { _ = try? await server.ask("POST", "/v1/auth/sign-out", ["refresh_token": token]) }
        forget()
    }

    /// ioGrid goes from this Mac, and nothing of the person stays on it, also when our server does not answer.
    func leave() async {
        while isSettling { try? await Task.sleep(nanoseconds: 50_000_000) }
        guard let session else { return }
        isSettling = true
        defer { isSettling = false }
        if let device = session.device { try? await end(device) }
        if let token = self.session?.refresh_token { _ = try? await server.ask("POST", "/v1/auth/sign-out", ["refresh_token": token]) }
        forget()
    }

    /// Another device.
    func signOut(_ device: Device) async {
        guard !isAsking else { return }
        (isAsking, wrong) = (true, "")
        defer { isAsking = false }
        do {
            try await end(device.id)
            devices.removeAll { $0.id == device.id }
        } catch { if session != nil { wrong = Self.words(error, isCode: false) } }
    }

    private func end(_ device: String) async throws {
        do { _ = try await inside("DELETE", "/api/v1/vpn/devices/\(device)") } catch let no as Server.No where no.status == 404 {}
    }

    private func forget(_ why: String = "") {
        session = nil
        keep()
        (step, wrong, devices, available, isGiftWaiting, isFrozen, trouble, settled, heard) = (.address, why, [], "", false, false, nil, nil, "")
    }

    private func keep() {
        own = session?.device ?? ""
        keeper.write(session.flatMap { try? JSONEncoder().encode($0) })
    }

    // MARK: what this Mac does for others

    /// Since this sign-in this Mac works for the account.
    var hasJoined: Bool { session?.joined == true }

    func join() {
        session?.joined = true
        keep()
    }

    /// Lets this Mac join the account, once and within half an hour. So the session itself stays in this app.
    func permission() async -> String? {
        struct Permission: Decodable { let token: String }
        guard let data = try? await inside("POST", "/api/v1/provide/pairing-tokens", [:]), let permission = try? JSONDecoder().decode(Permission.self, from: data),
              let line = try? JSONSerialization.data(withJSONObject: ["token": permission.token])
        else { return nil }
        return String(decoding: line, as: UTF8.self) + "\n"
    }

    // MARK: with the session

    private func inside(_ method: String, _ path: String, _ body: [String: String]? = nil) async throws -> Data {
        let token = try await fresh(insteadOf: nil)
        do { return try await server.ask(method, path, body, as: token) } catch let no as Server.No where no.status == 401 {
            return try await server.ask(method, path, body, as: fresh(insteadOf: token))
        }
    }

    /// Each renewal uses the last one up, so there is never more than one at a time.
    private func fresh(insteadOf old: String?) async throws -> String {
        guard let session else { throw Server.No(status: 401) }
        if session.isFresh, session.access_token != old { return session.access_token }
        if let renewal { return try await renewal.value.access_token }
        let task = Task { try await self.renew(session) }
        renewal = task
        defer { renewal = nil }
        return try await task.value.access_token
    }

    private func renew(_ old: Session) async throws -> Session {
        do {
            var new = try JSONDecoder().decode(Session.self, from: await server.ask("POST", "/v1/auth/refresh", ["refresh_token": old.refresh_token]))
            (new.email, new.device, new.joined) = (old.email, session?.device ?? old.device, session?.joined ?? old.joined)
            session = new
            keep()
            return new
        } catch let no as Server.No where no.status == 401 {
            // The VPN has its own key and goes on.
            forget("Sign in again.")
            throw no
        }
    }
}
