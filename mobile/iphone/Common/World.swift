import Foundation
import Observation

/// Where somebody can go, and where they are.
@MainActor @Observable
final class World {
    static let shared = World()

    private(set) var places: [Place]
    private(set) var computers: [Place: Int] = [:]
    private(set) var isLate = false

    /// Roughly where the phone is: the city that its clock is set to. The app never asks for the location.
    let here: Point?

    private init() {
        here = Self.zones[TimeZone.current.identifier] ?? Self.countries[Locale.current.region?.identifier ?? ""]
        // The list of the last time, until the new one is there.
        places = (UserDefaults.standard.stringArray(forKey: "places") ?? []).map(Place.init(id:))
    }

    func refresh() async {
        do {
            computers = try await Coordinator.places()
            #if targetEnvironment(simulator)
            // For pictures with homes, also while our server has none (scripts/build.sh).
            for country in UserDefaults.standard.stringArray(forKey: "homes") ?? [] { computers[.home(in: country)] = 1 }
            #endif
            places = computers.keys.sorted { ($0.countryName, $0.name) < ($1.countryName, $1.name) }
            UserDefaults.standard.set(places.map(\.id), forKey: "places")
            isLate = false
        } catch {
            isLate = true
        }
    }

    /// Where a place is drawn. Of a home nobody knows more than the country, so that is its first city.
    static func point(of place: Place) -> Point? { place.point ?? (place.isHome ? countries[place.country] : nil) }

    func distance(to place: Place) -> Double? {
        guard let here, let there = Self.point(of: place) else { return nil }
        return here.distance(to: there)
    }

    /// The nearest of the large crossings. It is the suggestion for somebody who has not chosen.
    var suggested: Place? { suggested(besides: nil) }

    func suggested(besides one: Place?) -> Place? {
        // A home is somebody's own choice.
        let places = self.places.filter { $0 != one && !$0.isHome }
        if here == nil { return Place.hubs.lazy.compactMap { id in places.first { $0.id == id } }.first ?? places.first }
        let near = places.sorted { (distance(to: $0) ?? .infinity) < (distance(to: $1) ?? .infinity) }
        return near.first(where: \.isHub) ?? near.first
    }

    func entries(to goal: Place) -> [Place] { Place.entries(among: places, to: goal, from: here) }

    func place(_ id: String?) -> Place? { places.first { $0.id == id } }

    /// The places of a search: city, country, or the two letters of the country.
    func places(for search: String) -> [Place] {
        let words = search.trimmingCharacters(in: .whitespaces)
        guard !words.isEmpty else { return places }
        return places.filter {
            $0.name.localizedStandardContains(words) || $0.city.localizedStandardContains(words) || $0.countryName.localizedStandardContains(words)
                || $0.country.caseInsensitiveCompare(words) == .orderedSame
        }
    }

    /// The cities of the time zones, as the tz database has them.
    static let zones = cities.reduce(into: [String: Point]()) { $0[$1.zone] = $1.point }
    /// The first city of every country, by its two letters.
    static let countries = cities.reduce(into: [String: Point]()) { if $0[$1.country] == nil { $0[$1.country] = $1.point } }

    private static let cities: [(zone: String, country: String, point: Point)] = {
        guard let file = Bundle.main.url(forResource: "zones", withExtension: "txt"), let text = try? String(contentsOf: file, encoding: .utf8)
        else { return [] }
        return text.split(separator: "\n").compactMap { line in
            let parts = line.split(separator: " ")
            guard parts.count > 3, let latitude = Double(parts[1]), let longitude = Double(parts[2]) else { return nil }
            return (String(parts[0]), String(parts[3]), Point(latitude: latitude, longitude: longitude))
        }
    }()
}
