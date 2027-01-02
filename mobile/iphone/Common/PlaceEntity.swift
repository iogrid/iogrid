import AppIntents

/// A place, as Siri and the Shortcuts app know it.
struct PlaceEntity: AppEntity {
    static let typeDisplayRepresentation: TypeDisplayRepresentation = "Place"
    static let defaultQuery = PlaceQuery()

    let place: Place
    var id: String { place.id }

    /// Shortcuts shows the title alone, and there every home has the same name.
    private var title: String { place.isHome ? "\(place.name), \(place.countryName)" : place.name }

    var displayRepresentation: DisplayRepresentation {
        DisplayRepresentation(title: "\(title)", subtitle: "\(place.flag) \(place.countryName)", synonyms: ["\(place.countryName)"])
    }
}

struct PlaceQuery: EntityStringQuery {
    @MainActor
    private func all() async -> [Place] {
        if World.shared.places.isEmpty { await World.shared.refresh() }
        return World.shared.places
    }

    func entities(for ids: [String]) async throws -> [PlaceEntity] { ids.map { PlaceEntity(place: Place(id: $0)) } }

    @MainActor
    func entities(matching text: String) async throws -> [PlaceEntity] {
        _ = await all()
        return World.shared.places(for: text).map(PlaceEntity.init)
    }

    func suggestedEntities() async throws -> [PlaceEntity] { await all().map(PlaceEntity.init) }
}
