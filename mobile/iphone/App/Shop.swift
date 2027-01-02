import Foundation

/// The balance of a workspace (GET /api/v1/customer/billing/balance).
struct Balance: Codable, Sendable {
    struct Line: Codable, Identifiable, Sendable {
        let id: Int64
        let at: String
        let kind: String
        let amount: Amount
        let phone: Bool?
        let program: Bool?
        let ai: Bool?
        let minutes: Double?
        let test: Bool?

        var title: LocalizedStringResource {
            switch kind {
            case "topup": test == true ? "Bought with Ping (test)" : "Bought with Ping"
            case "grant": "A gift from ioGrid"
            case "earned": "Earned by my computers"
            case "takeback": "Taken back"
            case "refund": "Refund"
            case "storage": "A phone that is kept"
            case "vpn_gb": "The VPN"
            // Of the time when it had a price for a month.
            case "vpn": "A month of the VPN"
            case "send": "Sent to my wallet"
            case "send_back": "Came back"
            case "close": "Closed"
            default: ai == true ? "Answers of AI" : program == true ? "A program" : phone == true ? "A phone in the browser" : minutes != nil ? "An iPhone app was built" : "Used"
            }
        }

        var icon: String {
            switch kind {
            case "topup": "plus"
            case "grant": "gift.fill"
            case "earned": "desktopcomputer"
            case "vpn", "vpn_gb": "globe"
            case "send", "send_back": "arrow.up.right"
            default: amount.nano < 0 ? "minus" : "arrow.uturn.backward"
            }
        }

        var date: Date? { Date(server: at) }
    }

    let available: Amount
    let frozen: Bool
    let lines: [Line]
}

/// What GRID costs, and the purchases (GET /api/v1/customer/billing/topups). Ping takes the money, never the app.
struct Shop: Decodable, Sendable {
    struct Order: Decodable, Identifiable, Sendable {
        let id: String
        let amount: Amount
        /// Of the whole purchase, in the smallest unit of the currency.
        let price: Int
        let state: String
        /// Only while somebody can pay there.
        let pay_at: URL?

        var isOpen: Bool { ["waiting", "checking", "help"].contains(state) }
    }

    let sells: Bool
    let broken: Bool
    /// Of one GRID, in the smallest unit of the currency.
    let unit_price: Int
    let currency: String
    let min_units: Int
    let max_units: Int
    /// Nobody is charged.
    let test: Bool
    let topups: [Order]

    var amounts: [Int] { [25, 50, 100, 250].filter { $0 >= min_units && $0 <= max_units } }

    func price(of units: Int) -> String { (Decimal(units * unit_price) / 100).formatted(.currency(code: currency)) }
}

extension Shop {
    private enum Key: CodingKey { case sells, broken, unit_price, currency, min_units, max_units, test, topups }

    /// A member who may not buy hears of no price.
    init(from decoder: Decoder) throws {
        let all = try decoder.container(keyedBy: Key.self)
        self.init(
            sells: try all.decode(Bool.self, forKey: .sells), broken: try all.decode(Bool.self, forKey: .broken),
            unit_price: try all.decodeIfPresent(Int.self, forKey: .unit_price) ?? 0, currency: try all.decodeIfPresent(String.self, forKey: .currency) ?? "USD",
            min_units: try all.decodeIfPresent(Int.self, forKey: .min_units) ?? 0, max_units: try all.decodeIfPresent(Int.self, forKey: .max_units) ?? 0,
            test: try all.decodeIfPresent(Bool.self, forKey: .test) ?? false, topups: try all.decode([Order].self, forKey: .topups))
    }
}
