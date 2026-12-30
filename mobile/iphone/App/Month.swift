import CryptoKit
import Foundation

/// A month of the VPN without a limit. The balance that pays has an owner with a name, and the VPN knows only a number.
/// So that nobody can read in our books which belongs to which, this secret stands between them: the balance pays for
/// a fingerprint of it, and the VPN gets the month for the secret itself.
struct Month: Equatable, Sendable {
    /// 32 bytes, as 64 letters.
    let secret: String

    init() { secret = Self.hex((0..<32).map { _ in UInt8.random(in: .min ... .max) }) }

    init?(kept secret: String?) {
        guard let secret, secret.count == 64 else { return nil }
        self.secret = secret
    }

    /// What is paid. Our server makes the same of the secret (vpn-svc, internal/server/month.go).
    var paid: String { Self.hex(SHA256.hash(data: Data("ioGrid VPN month, paid\n\(secret)".utf8))) }

    private static func hex(_ bytes: some Sequence<UInt8>) -> String { bytes.map { String(format: "%02x", $0) }.joined() }
}

/// What this iPhone has: a paid month, or a part of what is free (GET /v1/vpn/customers/{id}/plan).
struct Plan: Decodable, Equatable, Sendable {
    let paid_until: String?
    let used_bytes: UInt64
    let free_bytes: UInt64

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
