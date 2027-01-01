import AppIntents

struct ConnectIntent: AppIntent {
    static let title: LocalizedStringResource = "Connect the VPN"
    static let description = IntentDescription("Switches the VPN on, or goes to another place.")

    @Parameter(title: "Place", description: "Empty: the last one.")
    var place: PlaceEntity?

    static var parameterSummary: some ParameterSummary { Summary("Connect to \(\.$place)") }

    @MainActor
    func perform() async throws -> some IntentResult & ProvidesDialog {
        try await VPN.shared.turn(on: true, to: place?.place)
        return .result(dialog: "You are in \(VPN.shared.place?.spoken ?? "").")
    }
}

struct DisconnectIntent: AppIntent {
    static let title: LocalizedStringResource = "Disconnect the VPN"
    static let description = IntentDescription("Switches the VPN off.")

    @MainActor
    func perform() async throws -> some IntentResult & ProvidesDialog {
        try await VPN.shared.turn(on: false)
        return .result(dialog: "The VPN is off.")
    }
}

struct WhereIntent: AppIntent {
    static let title: LocalizedStringResource = "Where am I in the internet?"
    static let description = IntentDescription("Says whether the VPN is on, and where it goes out.")

    @MainActor
    func perform() async throws -> some IntentResult & ReturnsValue<String> & ProvidesDialog {
        await VPN.shared.look()
        guard VPN.shared.isOn, let place = VPN.shared.place else { return .result(value: "", dialog: "The VPN is off.") }
        return .result(value: place.spoken, dialog: "You are in \(place.spoken).")
    }
}

struct Phrases: AppShortcutsProvider {
    static var appShortcuts: [AppShortcut] {
        AppShortcut(
            intent: ConnectIntent(),
            phrases: ["Connect \(.applicationName)", "Go to \(\.$place) with \(.applicationName)", "Switch \(.applicationName) on"],
            shortTitle: "Connect", systemImageName: "lock.fill")
        AppShortcut(
            intent: DisconnectIntent(), phrases: ["Disconnect \(.applicationName)", "Switch \(.applicationName) off"],
            shortTitle: "Disconnect", systemImageName: "lock.open")
        AppShortcut(intent: WhereIntent(), phrases: ["Where am I with \(.applicationName)"], shortTitle: "Where am I?", systemImageName: "globe")
    }

    static let shortcutTileColor: ShortcutTileColor = .teal
}
