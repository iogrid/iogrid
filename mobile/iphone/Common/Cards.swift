import AppIntents
import SwiftUI

/// The card of the widget. The app shows it too, where it explains the widget.
struct WorldCard: View {
    let moment: (sight: Sight, seen: Seen?, place: Place?, places: [Place])
    let isWide: Bool

    private var isOn: Bool { moment.sight == .on }

    var body: some View {
        HStack(spacing: 0) {
            VStack(alignment: .leading, spacing: 4) {
                Label(moment.sight.word, systemImage: moment.sight.sign)
                    .font(.caption.weight(.semibold)).foregroundStyle(isOn ? Color.sun : Color.soft)
                Spacer(minLength: 0)
                if moment.sight == .unsure {
                    Text("Open the app to see where you are").font(.headline).foregroundStyle(Color.ink).minimumScaleFactor(0.7)
                } else if let place = moment.place {
                    Text(place.flag).font(.title)
                    Text(place.countryName).font(.headline.width(.expanded)).foregroundStyle(Color.ink).minimumScaleFactor(0.7).lineLimit(2)
                } else {
                    Text("No internet").font(.headline).foregroundStyle(Color.ink)
                }
                if moment.sight != .unsure {
                    Toggle(isOn: isOn, intent: SwitchIntent()) {
                        Text(isOn ? "Disconnect" : "Connect").font(.footnote.weight(.bold)).frame(maxWidth: .infinity)
                            .padding(.vertical, 8)
                            .foregroundStyle(isOn ? Color.ink : Color.onSun)
                            .background(isOn ? AnyShapeStyle(Color.veil.opacity(0.14)) : AnyShapeStyle(Color.sun), in: .capsule)
                    }
                    .toggleStyle(Bare()).padding(.top, 4)
                }
            }
            .padding(14).frame(maxWidth: .infinity, alignment: .leading)
            if isWide {
                VStack(spacing: 6) {
                    ForEach(moment.places.prefix(3)) { place in
                        Button(intent: GoIntent(to: place)) {
                            HStack(spacing: 8) {
                                Text(place.flag)
                                Text(place.name).font(.subheadline.weight(.medium)).lineLimit(1).minimumScaleFactor(0.8)
                                Spacer(minLength: 0)
                            }
                            .foregroundStyle(Color.ink).padding(.horizontal, 12).frame(maxHeight: .infinity)
                            .background(Color.veil.opacity(0.1), in: .rect(cornerRadius: 14))
                        }
                        .buttonStyle(.plain)
                    }
                }
                .padding(12).frame(maxWidth: .infinity)
            }
        }
        .background {
            Canvas { context, size in
                let globe = GlobeScene()
                let point = moment.place.flatMap { $0.point ?? World.countries[$0.country] } ?? Point(latitude: 30, longitude: 20)
                globe.stand(over: point, light: isOn ? moment.place : nil)
                globe.draw(in: context, center: CGPoint(x: isWide ? size.width * 0.42 : size.width * 0.82, y: size.height * 0.42), radius: size.height * 0.52)
            }
            .opacity(0.9)
        }
        .background(LinearGradient(colors: [Color.dusk.opacity(0.8), .night], startPoint: .topTrailing, endPoint: .bottomLeading))
    }

    private struct Bare: ToggleStyle {
        func makeBody(configuration: Configuration) -> some View { configuration.label }
    }
}

/// The way to a place, on the Lock Screen and in the open island.
struct TripView: View {
    let state: Trip.ContentState
    let isStale: Bool

    var body: some View {
        let place = Place(id: state.place)
        HStack(spacing: 14) {
            Text(place.flag).font(.system(size: 36))
            VStack(alignment: .leading, spacing: 2) {
                Text(isStale ? "ioGrid" : state.trouble ?? (state.isThere ? String(localized: "You are in \(place.spoken)") : String(localized: "Going to \(place.spoken)")))
                    .font(.headline).foregroundStyle(Color.ink)
                Text(isStale ? "Open the app to see where you are" : state.isThere ? "Protected" : state.trouble == nil ? "One moment" : "The VPN is off")
                    .font(.subheadline).foregroundStyle(Color.soft)
            }
            Spacer(minLength: 0)
            TripSign(state: state, isStale: isStale).font(.title2)
        }
    }
}

struct TripSign: View {
    let state: Trip.ContentState
    let isStale: Bool

    var body: some View {
        if isStale {
            Image(systemName: "globe").foregroundStyle(Color.soft)
        } else if state.trouble != nil {
            Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(Color.trouble)
        } else if state.isThere {
            Image(systemName: "lock.fill").foregroundStyle(Color.sun)
        } else {
            ProgressView().tint(.sun)
        }
    }
}
