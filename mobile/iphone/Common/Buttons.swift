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
