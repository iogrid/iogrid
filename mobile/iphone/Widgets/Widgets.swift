import ActivityKit
import AppIntents
import SwiftUI
import WidgetKit

@main
struct AllWidgets: WidgetBundle {
    var body: some Widget {
        WorldWidget()
        TripActivity()
        SwitchControl()
    }
}

// MARK: - Home Screen and Lock Screen

struct ChoosePlaces: WidgetConfigurationIntent {
    static let title: LocalizedStringResource = "Places"
    static let description = IntentDescription("The places on the buttons.")

    @Parameter(title: "Places", description: "Empty: the nearest large ones.", size: [.systemMedium: 3])
    var places: [PlaceEntity]?
}

/// What the widget says: whether the VPN is on, and what a website sees at this moment. It asks for itself, so it is
/// right also when the app sleeps.
struct Moment: TimelineEntry {
    var date = Date.now
    var isOn: Bool
    var seen: Seen?
    var places: [Place]

    /// The country that websites see, as a place on the globe.
    var place: Place? {
        guard let country = seen?.country else { return nil }
        let there = Place.known.keys.sorted().map(Place.init(id:)).filter { $0.country == country }
        return there.first { Place.hubs.contains($0.id) } ?? there.first ?? Place(id: country.lowercased() + "-")
    }
}

struct Moments: AppIntentTimelineProvider {
    func placeholder(in context: Context) -> Moment { Self.sample }

    func snapshot(for choice: ChoosePlaces, in context: Context) async -> Moment {
        context.isPreview ? Self.sample : await now(choice)
    }

    func timeline(for choice: ChoosePlaces, in context: Context) async -> Timeline<Moment> {
        Timeline(entries: [await now(choice)], policy: .after(.now.addingTimeInterval(20 * 60)))
    }

    private func now(_ choice: ChoosePlaces) async -> Moment {
        let isOn = Remote.isOn
        return Moment(isOn: isOn, seen: await Seen.look(), places: await places(choice))
    }

    @MainActor
    private func places(_ choice: ChoosePlaces) -> [Place] {
        if let chosen = choice.places, !chosen.isEmpty { return chosen.map(\.place) }
        let here = World.shared.here ?? Point(latitude: 50, longitude: 10)
        return Place.hubs.map(Place.init(id:)).sorted { a, b in
            (a.point.map(here.distance) ?? .infinity) < (b.point.map(here.distance) ?? .infinity)
        }.prefix(3).map { $0 }
    }

    static let sample = Moment(
        isOn: true, seen: Seen(address: "203.0.113.24", country: "CH", delay: 46),
        places: ["ch-zurich", "fr-paris", "us-california"].map(Place.init(id:)))
}

struct WorldWidget: Widget {
    var body: some WidgetConfiguration {
        AppIntentConfiguration(kind: "io.iogrid.app.world", intent: ChoosePlaces.self, provider: Moments()) { WorldView(moment: $0) }
            .configurationDisplayName("Where you are")
            .description("What websites see, and other places with one tap.")
            .supportedFamilies([.systemSmall, .systemMedium, .accessoryCircular, .accessoryRectangular, .accessoryInline])
            .contentMarginsDisabled()
    }
}

struct WorldView: View {
    let moment: Moment
    @Environment(\.widgetFamily) private var family

    var body: some View {
        switch family {
        case .accessoryInline: Label(short, systemImage: moment.isOn ? "lock.fill" : "lock.open")
        case .accessoryCircular:
            Toggle(isOn: moment.isOn, intent: SwitchIntent()) { Image(systemName: moment.isOn ? "lock.fill" : "lock.open").font(.title2) }
                .toggleStyle(.button).containerBackground(.clear, for: .widget)
        case .accessoryRectangular:
            VStack(alignment: .leading) {
                Label(moment.isOn ? "Protected" : "Visible", systemImage: moment.isOn ? "lock.fill" : "lock.open").font(.headline)
                Text(short)
            }
            .frame(maxWidth: .infinity, alignment: .leading).containerBackground(.clear, for: .widget)
        default: WorldCard(moment: (moment.isOn, moment.seen, moment.place, moment.places), isWide: family == .systemMedium).containerBackground(Color.night, for: .widget)
        }
    }

    private var short: String { moment.place.map { "\($0.flag) \($0.countryName)" } ?? "ioGrid" }
}

// MARK: - Control Center, Lock Screen and Action button

struct SwitchControl: ControlWidget {
    struct Now: ControlValueProvider {
        let previewValue = true
        func currentValue() async throws -> Bool { Remote.isOn }
    }

    var body: some ControlWidgetConfiguration {
        StaticControlConfiguration(kind: "io.iogrid.app.switch", provider: Now()) { isOn in
            ControlWidgetToggle("ioGrid", isOn: isOn, action: SwitchIntent()) { isOn in
                Label(isOn ? "Protected" : "Off", systemImage: isOn ? "lock.fill" : "lock.open")
            }
            .tint(.sun)
        }
        .displayName("ioGrid VPN")
        .description("Switches the VPN on and off.")
    }
}

// MARK: - Dynamic Island

struct TripActivity: Widget {
    var body: some WidgetConfiguration {
        ActivityConfiguration(for: Trip.self) { context in
            TripView(state: context.state, isStale: context.isStale).padding(18).activityBackgroundTint(.night).activitySystemActionForegroundColor(.sun)
        } dynamicIsland: { context in
            let (state, isStale) = (context.state, context.isStale)
            return DynamicIsland {
                DynamicIslandExpandedRegion(.center) { TripView(state: state, isStale: isStale) }
            } compactLeading: {
                Text(Place(id: state.place).flag)
            } compactTrailing: {
                TripSign(state: state, isStale: isStale)
            } minimal: {
                TripSign(state: state, isStale: isStale)
            }
            .keylineTint(.sun)
        }
    }
}
