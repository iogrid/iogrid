import CryptoKit
import Foundation

/// A month of the VPN without a limit. The balance that pays has an owner with a name, and the VPN knows only a number.
/// So that nobody can read in our books which belongs to which, this secret stands between them: the balance pays with
/// a fingerprint of it, and the VPN gets the month for the secret itself.
struct Month: Equatable, Sendable {
    /// 32 bytes, as 64 letters.
    let secret: String

    private init(secret: String) { self.secret = secret }

    /// As version 2.4 has left it.
    init?(kept secret: String?) {
        guard let secret, secret.count == 64 else { return nil }
        self.secret = secret
    }

    /// The first one of a code.
    init(of code: MonthCode) { secret = Self.print("code", code.text) }

    /// The one that is paid after this one. So each device of a code finds what any other of them has paid.
    var next: Month { Month(secret: Self.print("next", secret)) }

    /// What is paid: a fingerprint of the one that opens the month, so whoever reads this can do nothing with it. Our
    /// server makes the same (vpn-svc, internal/server/month.go).
    var paid: String { Self.print("paid", Self.print("open", secret)) }

    private static func print(_ what: String, _ of: String) -> String { hex(SHA256.hash(data: Data("ioGrid VPN month, \(what)\n\(of)".utf8))) }

    private static func hex(_ bytes: some Sequence<UInt8>) -> String { bytes.map { String(format: "%02x", $0) }.joined() }
}

/// What a person carries from one device to the other, so that both have the month (docs/contracts/vpn-month-v1.md).
struct MonthCode: Equatable, Sendable {
    /// 20 of these letters: 100 bits. Without I, L, O and U, which somebody would take for another one.
    private static let letters = Array("0123456789ABCDEFGHJKMNPQRSTVWXYZ")
    private static let alike: [Character: Character] = ["I": "1", "L": "1", "O": "0"]
    private static let start = "iogrid-month:"

    let text: String

    init() { text = String((0..<20).map { _ in Self.letters.randomElement()! }) }

    /// As somebody types it, or as a camera reads it.
    init?(_ said: String?) {
        guard let said else { return nil }
        let letters = (said.hasPrefix(Self.start) ? said.dropFirst(Self.start.count) : said[...]).uppercased()
            .filter { !$0.isWhitespace && $0 != "-" }.map { Self.alike[$0] ?? $0 }
        guard letters.count == 20, letters.allSatisfy(Self.letters.contains) else { return nil }
        text = String(letters)
    }

    var shown: String { stride(from: 0, to: text.count, by: 4).map { String(text.dropFirst($0).prefix(4)) }.joined(separator: "-") }
    var scanned: String { Self.start + text }

    /// The months that follow from it, the first one is 1. Our server knows no more than 120.
    func month(_ number: Int) -> Month? {
        (1...120).contains(number) ? (1..<number).reduce(Month(of: self)) { month, _ in month.next } : nil
    }
}

/// The codes that this iPhone keeps. Whoever has paid with a code keeps it, also when he enters another one or when somebody
/// takes his iPhone off: his month is in it.
struct MonthCodes: Equatable, Sendable {
    /// Of the month that this iPhone uses.
    private(set) var now: MonthCode?
    /// A new one, until a month is paid with it.
    private(set) var coming: MonthCode?
    /// With these a month was paid here.
    private(set) var own: [MonthCode]

    /// One text, so that it is always kept whole.
    init(_ kept: String?) {
        let words = (kept ?? "").split(separator: " ").map { MonthCode(String($0)) }
        now = words.first ?? nil
        coming = words.dropFirst().first ?? nil
        own = words.dropFirst(2).compactMap { $0 }
    }

    var text: String { ([now?.text ?? "-", coming?.text ?? "-"] + own.map(\.text)).joined(separator: " ") }

    mutating func enter(_ code: MonthCode) { now = code }

    mutating func leave() { now = nil }

    /// The next month that is paid here gets a new code. What a lost answer has left stays.
    mutating func renew() { coming = coming ?? MonthCode() }

    /// A month is paid with the code of now.
    mutating func pay() { if let now, !own.contains(now) { own.append(now) } }

    /// The new one is paid.
    mutating func settle() {
        guard let coming else { return }
        (now, self.coming) = (coming, nil)
        pay()
    }

    mutating func drop(_ code: MonthCode) { own.removeAll { $0 == code } }
}

/// What this iPhone has: a paid month, or a part of what is free (GET /v1/vpn/customers/{id}/plan).
struct Plan: Decodable, Equatable, Sendable {
    /// Of an iPhone that has never connected: our server does not know it yet.
    static let unused = Plan(paid_until: nil, used_bytes: 0, free_bytes: 2_147_483_648)

    let paid_until: String?
    let used_bytes: UInt64
    let free_bytes: UInt64
    /// We have stopped the VPN of this iPhone.
    var stopped: Stop? = nil
    /// Only for whoever shows a code: how many months are paid of it, and who is on the one that runs.
    var months: Int? = nil
    /// Not true: one more may be paid, and our server does not know it yet.
    var complete: Bool? = nil
    var devices: [Device]? = nil

    struct Stop: Decodable, Equatable, Sendable { let reason: String }

    struct Device: Decodable, Equatable, Sendable, Identifiable {
        let device: String
        let kind: String
        /// The one that asks.
        let this: Bool

        var id: String { device }
        /// Tells two iPhones apart: both show the same of each other.
        var mark: String { String(device.prefix(4)).uppercased() }
        var name: String {
            ["iphone": "iPhone", "ipad": "iPad", "mac": "Mac", "windows": "Windows", "android": "Android", "linux": "Linux"][kind] ?? "ioGrid"
        }
        var icon: String {
            ["iphone": "iphone", "ipad": "ipad", "mac": "laptopcomputer", "windows": "pc", "android": "candybarphone", "linux": "terminal"][kind] ?? "desktopcomputer"
        }
    }

    /// Nothing is left in this code: no month of it runs, none begins later, and none is paid that our server has not opened.
    var isOver: Bool { complete == true && devices?.isEmpty != false }

    var until: Date? { paid_until.flatMap(Date.init(server:)).flatMap { $0 > .now ? $0 : nil } }
    /// The last day that is paid for the whole world.
    var lastDay: String? {
        var style = Date.FormatStyle.dateTime.day().month(.wide)
        style.timeZone = .gmt
        return until?.addingTimeInterval(-1).formatted(style)
    }

    var left: UInt64 { free_bytes > used_bytes ? free_bytes - used_bytes : 0 }
    var share: Double { free_bytes == 0 ? 0 : Double(left) / Double(free_bytes) }
}
