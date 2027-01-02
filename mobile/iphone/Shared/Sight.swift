import Foundation

/// What the widget and the control say of the VPN. The three programs share nothing, so each of them looks for itself.
enum Sight: Equatable, Sendable {
    case on, off
    /// The last look is too long ago. iOS lets a widget look again when it likes, and a tunnel that falls tells nobody.
    case unsure

    /// So long a card may say "Protected" after a look.
    static let holds: TimeInterval = 30 * 60

    /// What a card says from now on, until somebody tells it to look again.
    static func ahead(isOn: Bool, from now: Date) -> [(at: Date, sight: Sight)] {
        isOn ? [(at: now, sight: .on), (at: now + holds, sight: .unsure)] : [(at: now, sight: .off)]
    }

    var word: String {
        switch self {
        case .on: String(localized: "Protected")
        case .off: String(localized: "Off")
        case .unsure: "ioGrid"
        }
    }

    var sign: String {
        switch self {
        case .on: "lock.fill"
        case .off: "lock.open"
        case .unsure: "globe"
        }
    }

    /// Whether our tunnel is up. Only the app may ask iOS for it, but everybody sees the addresses of the phone.
    static var isUp: Bool {
        var first: UnsafeMutablePointer<ifaddrs>?
        guard getifaddrs(&first) == 0 else { return false }
        defer { freeifaddrs(first) }
        var next = first
        while let one = next?.pointee {
            next = one.ifa_next
            guard let address = one.ifa_addr, address.pointee.sa_family == UInt8(AF_INET),
                  String(cString: one.ifa_name).hasPrefix("utun") else { continue }
            let number = address.withMemoryRebound(to: sockaddr_in.self, capacity: 1) { UInt32(bigEndian: $0.pointee.sin_addr.s_addr) }
            if isOurs(number) { return true }
        }
        return false
    }

    /// Only our tunnel has one of these: 10.66.0.0/16 on the way to a place (coordinator/services/vpn-svc/internal/store),
    /// and 198.18.111.2 on the way to a home (Tunnel/HomeLine.swift).
    static func isOurs(_ address: UInt32) -> Bool { address >> 16 == 0x0A42 || address == 0xC612_6F02 }

    /// A tunnel that is about to end has its address for a moment longer, so it counts when it is still there after that.
    static func isUpToStay() async -> Bool {
        guard isUp else { return false }
        try? await Task.sleep(for: .seconds(1))
        return isUp
    }
}
