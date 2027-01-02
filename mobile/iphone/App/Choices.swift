import Foundation
import NetworkExtension
import Observation

/// What somebody has chosen. It stays on this iPhone.
@MainActor @Observable
final class Choices {
    static let shared = Choices()

    enum Always: String, CaseIterable { case off, wifi, everywhere }

    var shield: Shield { didSet { keep(shield.rawValue, "shield") } }
    /// In at a computer in one country, out in another.
    var isDouble: Bool { didSet { keep(isDouble, "double") } }
    /// It never looks like a VPN, also where nobody minds one.
    var isDisguised: Bool { didSet { keep(isDisguised, "disguised") } }
    /// iOS switches the VPN on by itself.
    var always: Always { didSet { keep(always.rawValue, "always") } }
    /// Wi-Fi where it need not.
    var trusted: [String] { didSet { keep(trusted, "trusted") } }
    var favourites: [String] { didSet { keep(favourites, "favourites") } }
    private(set) var recent: [String] { didSet { keep(recent, "recent") } }
    /// The place on the button.
    var place: String? { didSet { keep(place, "place") } }
    var welcomed: Bool { didSet { keep(welcomed, "welcomed") } }

    @ObservationIgnored private let store = UserDefaults.standard

    private init() {
        shield = store.string(forKey: "shield").flatMap(Shield.init) ?? .off
        isDouble = store.bool(forKey: "double")
        isDisguised = store.bool(forKey: "disguised")
        always = store.string(forKey: "always").flatMap(Always.init) ?? .off
        trusted = store.stringArray(forKey: "trusted") ?? []
        favourites = store.stringArray(forKey: "favourites") ?? []
        recent = store.stringArray(forKey: "recent") ?? []
        place = store.string(forKey: "place")
        welcomed = store.bool(forKey: "welcomed")
    }

    private func keep(_ value: Any?, _ name: String) { store.set(value, forKey: name) }

    /// Nobody at a home sees the address of this phone: the way there goes through our server. So there is no first computer.
    func isDouble(to place: Place) -> Bool { isDouble && !place.isHome }

    func went(to place: Place) {
        self.place = place.id
        recent = [place.id] + recent.filter { $0 != place.id }.prefix(5)
    }

    func isFavourite(_ place: Place) -> Bool { favourites.contains(place.id) }

    func toggle(_ place: Place) {
        if isFavourite(place) { favourites.removeAll { $0 == place.id } } else { favourites.append(place.id) }
    }

    /// The same as rules for iOS, which looks at them whenever the network changes.
    var rules: [NEOnDemandRule] {
        switch always {
        case .off: return []
        case .everywhere: return [ignoreTrusted, NEOnDemandRuleConnect()].compactMap { $0 }
        case .wifi:
            let wifi = NEOnDemandRuleConnect()
            wifi.interfaceTypeMatch = .wiFi
            return [ignoreTrusted, wifi, NEOnDemandRuleIgnore()].compactMap { $0 }
        }
    }

    private var ignoreTrusted: NEOnDemandRule? {
        guard !trusted.isEmpty else { return nil }
        let rule = NEOnDemandRuleIgnore()
        rule.interfaceTypeMatch = .wiFi
        rule.ssidMatch = trusted
        return rule
    }
}
