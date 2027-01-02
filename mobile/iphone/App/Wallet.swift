import Foundation
import Observation

/// The GRID of whoever has signed in, and how to get more.
@MainActor @Observable
final class Wallet {
    static let shared = Wallet()

    private(set) var balance: Balance?
    private(set) var shop: Shop?
    private(set) var isBusy = false
    var trouble: String?
    /// The page of Ping, while somebody pays.
    var paying: Shop.Order?
    /// What has just arrived.
    private(set) var arrived: Amount?

    @ObservationIgnored private var workspace: String?
    @ObservationIgnored private var order: (id: String, units: Int)?

    private var account: Account { .shared }

    private init() {}

    /// Nobody is signed in any more.
    func forget() {
        (balance, shop, workspace, order, paying, arrived, trouble) = (nil, nil, nil, nil, nil, nil, nil)
    }

    // MARK: GRID

    func refresh() async {
        guard account.person != nil else { return }
        await busy { try await read() }
    }

    func buy(_ units: Int) async {
        guard let shown = shop.map({ units * $0.unit_price }) else { return }
        await busy {
            let first = try await purchase(units)
            // Without a page it is that of an earlier press: its answer was lost, and its time to pay is over. Nobody has
            // seen the page, so nothing is paid.
            let bought = try await first.pay_at == nil ? purchase(units) : first
            guard bought.price == shown, bought.pay_at != nil else {
                try await read()
                trouble = String(localized: "The price has just changed. Please look again.")
                return
            }
            (paying, arrived) = (bought, nil)
            Task { await wait(for: bought) }
        }
    }

    /// The same press is one purchase, however often it is sent. An answer ends it, also a no.
    private func purchase(_ units: Int) async throws -> Shop.Order {
        if order?.units != units { order = (UUID().uuidString.lowercased(), units) }
        struct Purchase: Encodable { let id: String, workspace_id: String, units: Int }
        do {
            let data = try await account.signed("POST", "/api/v1/customer/billing/topups", Purchase(id: order!.id, workspace_id: try await home(), units: units))
            order = nil
            return try JSONDecoder().decode(Shop.Order.self, from: data)
        } catch let refusal as Refusal where (400..<500).contains(refusal.status) {
            order = nil
            throw refusal
        }
    }

    /// Looks every few seconds whether the payment has arrived, and closes the page of Ping when it has.
    private func wait(for order: Shop.Order) async {
        for _ in 0..<200 {
            try? await Task.sleep(for: .seconds(3))
            guard account.person != nil, let id = try? await home() else { return }
            guard let new: Shop = try? await account.get("/api/v1/customer/billing/topups?workspace_id=\(id)&returned=\(order.id)") else { continue }
            shop = new
            guard let now = new.topups.first(where: { $0.id == order.id }) else { continue }
            if now.state == "added" {
                try? await read()
                (paying, arrived) = (nil, now.amount)
                return await account.refresh()
            }
            if !now.isOpen { return }
        }
    }

    private func read() async throws {
        let id = try await home(), account = Account.shared
        async let balance: Balance = account.get("/api/v1/customer/billing/balance?workspace_id=\(id)")
        async let shop: Shop = account.get("/api/v1/customer/billing/topups?workspace_id=\(id)")
        let new = try await (balance, shop)
        // Somebody may have signed out in the meantime.
        guard workspace == id else { return }
        (self.balance, self.shop) = new
    }

    private func home() async throws -> String {
        if let workspace { return workspace }
        let all: Workspaces = try await account.get("/api/v1/workspaces")
        guard let person = account.person else { throw Refusal(status: 401) }
        guard let own = all.home(of: person.id) else { throw Refusal(status: 404) }
        workspace = own
        return own
    }

    private func busy(_ work: () async throws -> Void) async {
        guard !isBusy else { return }
        (isBusy, trouble) = (true, nil)
        defer { isBusy = false }
        do { try await work() } catch { if account.person != nil { trouble = Account.words(error, at: .inside) } }
    }

    #if targetEnvironment(simulator)
    func play() {
        func ago(_ hours: Double) -> String { Date.now.addingTimeInterval(-hours * 3600).formatted(.iso8601) }
        balance = try? JSONDecoder().decode(Balance.self, from: Data("""
        {"available":"1284500000000","frozen":false,"lines":[
        {"id":5,"at":"\(ago(0.4))","kind":"topup","amount":"100000000000"},
        {"id":4,"at":"\(ago(5))","kind":"earned","amount":"36250000000"},
        {"id":3,"at":"\(ago(26))","kind":"vpn_gb","amount":"-1250000000"},
        {"id":2,"at":"\(ago(50))","kind":"build","amount":"-4750000000","ai":true},
        {"id":1,"at":"\(ago(75))","kind":"grant","amount":"50000000000"}]}
        """.utf8))
        shop = Shop(sells: true, broken: false, unit_price: 10, currency: "USD", min_units: 10, max_units: 10000, test: false, topups: [])
    }
    #endif
}
