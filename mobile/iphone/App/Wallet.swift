import Foundation
import Observation

/// Our server has said no, and why, where it has a word for it.
struct Refusal: Error {
    let status: Int
    var code: String?

    struct Word: Decodable { let code: String? }
}

/// The GRID of whoever has signed in. The VPN needs none of this: it knows only the number of the iPhone.
@MainActor @Observable
final class Wallet {
    static let shared = Wallet()

    private(set) var email: String?
    /// The code went there.
    private(set) var asked: String?
    private(set) var balance: Balance?
    private(set) var shop: Shop?
    private(set) var isBusy = false
    var trouble: String?
    /// This installation has no codes for apps: then the website does it.
    private(set) var isByWebsite = false
    /// The page of Ping, while somebody pays.
    var paying: Shop.Order?
    /// What has just arrived.
    private(set) var arrived: Amount?

    @ObservationIgnored private var session: Session? { didSet { keepSession() } }
    @ObservationIgnored private var renewal: Task<Session, Error>?
    @ObservationIgnored private var workspace: String?
    @ObservationIgnored private var secret = ""
    @ObservationIgnored private var order: (id: String, units: Int)?

    private struct Session: Codable {
        struct User: Codable { let id: String }

        var access_token: String
        var access_token_expires_at: String
        var refresh_token: String
        var user: User
        var email: String?

        var isFresh: Bool { Date(server: access_token_expires_at).map { $0 > .now.addingTimeInterval(30) } ?? false }
    }

    private init() {
        session = Keychain.text(Self.place).flatMap { try? JSONDecoder().decode(Session.self, from: Data($0.utf8)) }
        email = session?.email
    }

    private static let place = "iogrid.session"

    private func keepSession() {
        guard let session, let data = try? JSONEncoder().encode(session) else { return Keychain.remove(Self.place) }
        Keychain.keep(String(decoding: data, as: UTF8.self), as: Self.place)
    }

    // MARK: the door

    func ask(for address: String) async {
        await busy {
            // The code is good only together with this secret, so nobody else can use it.
            secret = Data((0..<32).map { _ in UInt8.random(in: .min ... .max) }).base64EncodedString()
            do {
                _ = try await send("POST", "/v1/auth/code", ["email": address, "browser": secret], token: nil)
                asked = address
            } catch let refusal as Refusal where refusal.status == 404 || refusal.status == 405 {
                isByWebsite = true
            }
        }
    }

    func signIn(with code: String) async {
        guard let asked else { return }
        await busy {
            do {
                let data = try await send("POST", "/v1/auth/code/use", ["email": asked, "browser": secret, "code": code], token: nil)
                var new = try JSONDecoder().decode(Session.self, from: data)
                new.email = asked
                session = new
            } catch let refusal as Refusal where refusal.status == 401 {
                trouble = String(localized: "Only invited people can sign in for now, and this address is not invited yet.")
                return
            }
            (email, self.asked) = (asked, nil)
            try await read()
        }
    }

    func anotherAddress() { (asked, trouble) = (nil, nil) }

    func signOut() {
        if let session { Task { _ = try? await send("POST", "/v1/auth/sign-out", ["refresh_token": session.refresh_token], token: nil) } }
        forget()
    }

    private func forget() {
        (session, email, balance, shop, workspace, order, paying) = (nil, nil, nil, nil, nil, nil, nil)
    }

    // MARK: GRID

    func refresh() async {
        guard session != nil else { return }
        await busy { try await read() }
    }

    func buy(_ units: Int) async {
        guard let shown = shop.map({ units * $0.unit_price }) else { return }
        await busy {
            // The same press is one purchase, however often it is sent.
            if order?.units != units { order = (UUID().uuidString.lowercased(), units) }
            struct Purchase: Encodable { let id: String, workspace_id: String, units: Int }
            let data = try await signed("POST", "/api/v1/customer/billing/topups", Purchase(id: order!.id, workspace_id: try await home(), units: units))
            order = nil
            let bought = try JSONDecoder().decode(Shop.Order.self, from: data)
            guard bought.price == shown, bought.pay_at != nil else {
                try await read()
                trouble = String(localized: "The price has just changed. Please look again.")
                return
            }
            (paying, arrived) = (bought, nil)
            Task { await wait(for: bought) }
        }
    }

    /// A month of the VPN without a limit, from the balance.
    func buyMonth() async {
        guard let price = shop?.vpn_month else { return }
        await busy {
            let (month, isNew) = try Pass.shared.begin()
            // An earlier press may have paid already.
            if !isNew, try await Pass.shared.use(month) { return try await read() }
            struct Purchase: Encodable { let workspace_id: String, paid: String, most: String }
            do {
                _ = try await signed("POST", "/api/v1/customer/billing/vpn-months", Purchase(workspace_id: try await home(), paid: month.paid, most: String(price.nano)))
            } catch let refusal as Refusal where ["price_changed", "not_offered"].contains(refusal.code) {
                try await read()
                trouble = String(localized: "The price has just changed. Please look again.")
                return
            }
            guard try await Pass.shared.use(month) else { throw Refusal(status: 404) }
            try await read()
        }
    }

    /// Looks every few seconds whether the payment has arrived, and closes the page of Ping when it has.
    private func wait(for order: Shop.Order) async {
        for _ in 0..<200 {
            try? await Task.sleep(for: .seconds(3))
            guard session != nil, let id = try? await home() else { return }
            guard let new: Shop = try? await get("/api/v1/customer/billing/topups?workspace_id=\(id)&returned=\(order.id)") else { continue }
            shop = new
            guard let now = new.topups.first(where: { $0.id == order.id }) else { continue }
            if now.state == "added" {
                try? await read()
                (paying, arrived) = (nil, now.amount)
                return
            }
            if !now.isOpen { return }
        }
    }

    private func read() async throws {
        let id = try await home()
        async let balance: Balance = get("/api/v1/customer/billing/balance?workspace_id=\(id)")
        async let shop: Shop = get("/api/v1/customer/billing/topups?workspace_id=\(id)")
        (self.balance, self.shop) = try await (balance, shop)
    }

    /// Their own workspace: an invitation to somebody else's must not move anybody out of it.
    private func home() async throws -> String {
        if let workspace { return workspace }
        struct Answer: Decodable {
            struct Workspace: Decodable { let id: ID, owner_user_id: ID? }
            struct ID: Decodable { let value: String }
            let workspaces: [Workspace]?
        }
        let all = (try await get("/api/v1/workspaces") as Answer).workspaces ?? []
        guard let own = all.last(where: { $0.owner_user_id?.value == session?.user.id }) ?? all.first else { throw Refusal(status: 404) }
        workspace = own.id.value
        return own.id.value
    }

    // MARK: our server

    private func busy(_ work: () async throws -> Void) async {
        guard !isBusy else { return }
        (isBusy, trouble) = (true, nil)
        defer { isBusy = false }
        do { try await work() } catch let refusal as Refusal {
            trouble = switch refusal.status {
            case 400 where session == nil: String(localized: "That is not an e-mail address.")
            case 401: String(localized: "Please sign in again.")
            case 402: String(localized: "You do not have enough GRID.")
            case 403 where session == nil: String(localized: "That is not the code. Look at the newest mail.")
            case 403: String(localized: "Only an owner of this balance can do that.")
            case 410: String(localized: "This code is too old. Ask for a new one.")
            case 429: String(localized: "Too many tries. Please wait an hour.")
            default: String(localized: "ioGrid does not answer right now. Nothing is lost.")
            }
            if refusal.status == 401 { forget() }
        } catch { trouble = Problem(error) == .offline ? Problem.offline.title : String(localized: "ioGrid does not answer right now. Nothing is lost.") }
    }

    private func get<Answer: Decodable>(_ path: String) async throws -> Answer {
        try JSONDecoder().decode(Answer.self, from: await signed("GET", path, nil as String?))
    }

    private func signed(_ method: String, _ path: String, _ body: (some Encodable)?) async throws -> Data {
        try await send(method, path, body, token: token())
    }

    /// A token is good for a quarter of an hour. The one that renews it works once, so only one renewal runs at a time.
    private func token() async throws -> String {
        guard let session else { throw Refusal(status: 401) }
        if session.isFresh { return session.access_token }
        if let renewal { return try await renewal.value.access_token }
        let task = Task {
            let data = try await send("POST", "/v1/auth/refresh", ["refresh_token": session.refresh_token], token: nil)
            var new = try JSONDecoder().decode(Session.self, from: data)
            new.email = session.email
            self.session = new
            return new
        }
        renewal = task
        defer { renewal = nil }
        return try await task.value.access_token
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
    func play(email: String?, asked: String? = nil) {
        (self.email, self.asked) = (email, asked)
        guard email != nil else { return }
        func ago(_ hours: Double) -> String { Date.now.addingTimeInterval(-hours * 3600).formatted(.iso8601) }
        balance = try? JSONDecoder().decode(Balance.self, from: Data("""
        {"available":"1284500000000","frozen":false,"lines":[
        {"id":5,"at":"\(ago(0.4))","kind":"topup","amount":"100000000000"},
        {"id":4,"at":"\(ago(5))","kind":"earned","amount":"36250000000"},
        {"id":3,"at":"\(ago(26))","kind":"build","amount":"-12000000000","minutes":6},
        {"id":2,"at":"\(ago(50))","kind":"build","amount":"-4750000000","ai":true},
        {"id":1,"at":"\(ago(75))","kind":"grant","amount":"50000000000"}]}
        """.utf8))
        shop = Shop(sells: true, broken: false, unit_price: 10, currency: "USD", min_units: 10, max_units: 10000, test: false, vpn_month: Amount(nano: 60_000_000_000), topups: [])
    }
    #endif
}
