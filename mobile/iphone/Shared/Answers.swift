import Foundation

/// GRID in its smallest unit, as our server counts it: a billion of them are one.
struct Amount: Codable, Hashable, Sendable, Comparable {
    let nano: Int64

    init(nano: Int64) { self.nano = nano }

    /// A number in quotes: JSON knows no large ones.
    init(from decoder: Decoder) throws {
        let text = try decoder.singleValueContainer().decode(String.self)
        guard let nano = Int64(text) else { throw DecodingError.dataCorrupted(.init(codingPath: decoder.codingPath, debugDescription: "no amount: \(text)")) }
        self.nano = nano
    }

    func encode(to encoder: Encoder) throws {
        var box = encoder.singleValueContainer()
        try box.encode(String(nano))
    }

    static func < (a: Amount, b: Amount) -> Bool { a.nano < b.nano }

    /// Never more than there is: it is cut, not rounded.
    func text(digits: Int = 2) -> String {
        let step = Int64(pow(10, Double(9 - digits)))
        return (Decimal(nano / step) / pow(10, digits)).formatted(.number.precision(.fractionLength(0...digits)))
    }
}

/// What is left for the VPN, and what a GB of it costs (docs/contracts/account-app-v1.md).
struct Left: Codable, Equatable, Sendable {
    let available: Amount
    let price_per_gb: Amount

    /// Our server lets nobody in with less than this.
    var isUsedUp: Bool { available.nano < price_per_gb.nano / 100 }
}

/// Who may connect, and until when (GET /v1/vpn/customers/{customer}/plan).
struct Plan: Decodable, Equatable, Sendable {
    /// Only for a device that has a key.
    let balance: Left?
    let paid_until: String?

    var until: Date? { paid_until.flatMap(Date.init(server:)) }
}

extension Date {
    /// A time as our server writes it, with up to nine digits behind the second.
    init?(server text: String) {
        guard let date = try? Date(text.replacing(#/\.\d+/#, with: ""), strategy: .iso8601) else { return nil }
        self = date
    }
}
