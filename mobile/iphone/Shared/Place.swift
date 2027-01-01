import Foundation

/// A place where one can go out. Our server names it by two letters of the country and the city: "ch-zurich". A home of
/// somebody who shares their connection has no city: it is "ch-home".
struct Place: Identifiable, Hashable, Codable, Sendable {
    let id: String
    let city: String
    /// Two letters, ISO 3166.
    let country: String
    /// Unknown for a place that is younger than this app: it stands in the list, and not on the globe.
    let latitude: Double?
    let longitude: Double?

    init(id: String) {
        self.id = id
        if let known = Self.known[id] {
            (city, country, latitude, longitude) = (known.0, known.1, known.2, known.3)
        } else {
            let parts = id.split(separator: "-")
            country = parts.first.map { $0.count == 2 ? $0.uppercased() : "" } ?? ""
            city = parts.dropFirst().map(\.capitalized).joined(separator: " ")
            (latitude, longitude) = (nil, nil)
        }
    }

    static func home(in country: String) -> Place { Place(id: country.lowercased() + "-home") }

    var isHome: Bool { id.hasSuffix("-home") }

    var countryName: String { Locale.current.localizedString(forRegionCode: country) ?? country }

    /// "Zurich" in the language of the reader, or the country where there is no city.
    var name: String { city.isEmpty ? countryName : Bundle.main.localizedString(forKey: city, value: city, table: nil) }

    /// As in "You are in Zurich". A home has the name of every other home, so there it is the country.
    var spoken: String { isHome ? countryName : name }

    var flag: String {
        guard country.count == 2 else { return "🌐" }
        return String(String.UnicodeScalarView(country.unicodeScalars.compactMap { UnicodeScalar(127_397 + $0.value) }))
    }

    var point: Point? {
        guard let latitude, let longitude else { return nil }
        return Point(latitude: latitude, longitude: longitude)
    }

    /// One of the large crossings of the internet. The app suggests only these by itself; every other place is
    /// somebody's own choice.
    var isHub: Bool { Self.hubs.contains(id) }

    /// Where to go in on the way to a place: at large crossings near the phone, in another country than the place. Six,
    /// because the tunnel may have to do with them for a day; those that nobody has seen lately come last.
    static func entries(among places: [Place], to goal: Place, from here: Point?) -> [Place] {
        guard let start = here ?? goal.point else { return [] }
        let there = Set(places.map(\.id))
        func way(_ place: Place) -> Double { (place.point.map(start.distance) ?? .infinity) + (there.contains(place.id) ? 0 : 100_000) }
        return Array(hubs.map(Place.init(id:)).filter { $0.country != goal.country }.sorted { way($0) < way($1) }.prefix(6))
    }

    static let hubs: Set = [
        "de-frankfurt", "gb-london", "fr-paris", "it-milan", "se-stockholm", "us-virginia", "us-california", "sg-singapore",
        "jp-tokyo", "au-sydney", "br-sao-paulo", "za-cape-town",
    ]

    static let known: [String: (String, String, Double, Double)] = [
        "ae-dubai": ("Dubai", "AE", 25.2, 55.3),
        "au-melbourne": ("Melbourne", "AU", -37.8, 145.0),
        "au-sydney": ("Sydney", "AU", -33.9, 151.2),
        "bh-manama": ("Manama", "BH", 26.2, 50.6),
        "br-sao-paulo": ("São Paulo", "BR", -23.6, -46.6),
        "ca-calgary": ("Calgary", "CA", 51.0, -114.1),
        "ca-montreal": ("Montréal", "CA", 45.5, -73.6),
        "ch-zurich": ("Zurich", "CH", 47.4, 8.5),
        "cl-santiago": ("Santiago", "CL", -33.4, -70.7),
        "de-frankfurt": ("Frankfurt", "DE", 50.1, 8.7),
        "es-zaragoza": ("Zaragoza", "ES", 41.6, -0.9),
        "fr-paris": ("Paris", "FR", 48.9, 2.4),
        "gb-london": ("London", "GB", 51.5, -0.1),
        "hk-hong-kong": ("Hong Kong", "HK", 22.3, 114.2),
        "id-jakarta": ("Jakarta", "ID", -6.2, 106.8),
        "ie-dublin": ("Dublin", "IE", 53.3, -6.3),
        "il-tel-aviv": ("Tel Aviv", "IL", 32.1, 34.8),
        "in-hyderabad": ("Hyderabad", "IN", 17.4, 78.5),
        "in-mumbai": ("Mumbai", "IN", 19.1, 72.9),
        "it-milan": ("Milan", "IT", 45.5, 9.2),
        "jp-osaka": ("Osaka", "JP", 34.7, 135.5),
        "jp-tokyo": ("Tokyo", "JP", 35.7, 139.7),
        "kr-seoul": ("Seoul", "KR", 37.6, 127.0),
        "mx-queretaro": ("Querétaro", "MX", 20.6, -100.4),
        "my-kuala-lumpur": ("Kuala Lumpur", "MY", 3.1, 101.7),
        "nz-auckland": ("Auckland", "NZ", -36.8, 174.8),
        "se-stockholm": ("Stockholm", "SE", 59.3, 18.1),
        "sg-singapore": ("Singapore", "SG", 1.35, 103.8),
        "th-bangkok": ("Bangkok", "TH", 13.8, 100.5),
        "tw-taipei": ("Taipei", "TW", 25.0, 121.6),
        "us-california": ("California", "US", 37.4, -121.9),
        "us-ohio": ("Ohio", "US", 40.0, -83.0),
        "us-oregon": ("Oregon", "US", 45.8, -119.7),
        "us-virginia": ("Virginia", "US", 39.0, -77.5),
        "za-cape-town": ("Cape Town", "ZA", -33.9, 18.4),
    ]
}

/// A point on the earth, in degrees.
struct Point: Hashable, Sendable {
    let latitude: Double
    let longitude: Double

    /// The way over the ground, in kilometres.
    func distance(to other: Point) -> Double {
        let (a, b) = (latitude * .pi / 180, other.latitude * .pi / 180)
        let turn = (other.longitude - longitude) * .pi / 180
        return 6371 * acos(min(1, max(-1, sin(a) * sin(b) + cos(a) * cos(b) * cos(turn))))
    }
}

/// What must not get through, besides the VPN itself. It is done by the name server that the tunnel asks.
enum Shield: String, Codable, CaseIterable, Sendable {
    case off, ads, threats, family

    var servers: [String] {
        switch self {
        case .off: ["1.1.1.1", "1.0.0.1"]
        case .ads: ["94.140.14.14", "94.140.15.15"]
        case .threats: ["9.9.9.9", "149.112.112.112"]
        case .family: ["94.140.14.15", "94.140.15.16"]
        }
    }

    /// The same one for questions that nobody on the way can read.
    var encrypted: URL {
        switch self {
        case .off: URL(string: "https://cloudflare-dns.com/dns-query")!
        case .ads: URL(string: "https://dns.adguard-dns.com/dns-query")!
        case .threats: URL(string: "https://dns.quad9.net/dns-query")!
        case .family: URL(string: "https://family.adguard-dns.com/dns-query")!
        }
    }
}
