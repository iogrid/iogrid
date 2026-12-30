import ActivityKit
import AppIntents
import Foundation

/// The buttons outside of the app: widget, Control Center, Lock Screen. iOS starts the app in the background for them,
/// because only the app may switch its VPN.
struct SwitchIntent: SetValueIntent, LiveActivityIntent {
    static let title: LocalizedStringResource = "ioGrid VPN"
    static let isDiscoverable = false

    @Parameter(title: "On") var value: Bool

    @MainActor
    func perform() async throws -> some IntentResult {
        try await Remote.turn?(value, nil)
        return .result()
    }
}

struct GoIntent: LiveActivityIntent {
    static let title: LocalizedStringResource = "Go to a place"
    static let isDiscoverable = false

    @Parameter(title: "Place") var place: String

    init() {}
    init(to place: Place) { self.place = place.id }

    @MainActor
    func perform() async throws -> some IntentResult {
        try await Remote.turn?(true, Place(id: place))
        return .result()
    }
}

@MainActor
enum Remote {
    /// On or off, and where to. The app fills it in when it starts.
    static var turn: ((Bool, Place?) async throws -> Void)?

    /// Whether the VPN of this app is on. The widget may not ask iOS for it, but it sees the addresses of the phone, and
    /// only our tunnel has one of these (coordinator/services/vpn-svc/internal/store: 10.66.0.0/16).
    nonisolated static var isOn: Bool {
        var first: UnsafeMutablePointer<ifaddrs>?
        guard getifaddrs(&first) == 0 else { return false }
        defer { freeifaddrs(first) }
        var next = first
        while let one = next?.pointee {
            next = one.ifa_next
            guard let address = one.ifa_addr, address.pointee.sa_family == UInt8(AF_INET),
                  String(cString: one.ifa_name).hasPrefix("utun") else { continue }
            let number = address.withMemoryRebound(to: sockaddr_in.self, capacity: 1) { UInt32(bigEndian: $0.pointee.sin_addr.s_addr) }
            if number >> 16 == 10 << 8 | 66 { return true }
        }
        return false
    }
}

/// The way to a place, on the Lock Screen and in the Dynamic Island. It ends soon after the arrival: a sign that stays
/// would still say "protected" when iOS has switched the VPN off and the app sleeps.
struct Trip: ActivityAttributes {
    struct ContentState: Codable, Hashable {
        var place: String
        var isThere = false
        var trouble: String?
    }
}
