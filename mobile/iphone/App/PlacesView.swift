import SwiftUI

/// Every place, to go there with one tap.
struct PlacesView: View {
    let pick: (Place) -> Void

    @State private var world = World.shared
    @State private var choices = Choices.shared
    @State private var vpn = VPN.shared
    @State private var search = Pictures.scene == "found" ? Pictures.place.name : ""
    @State private var isByWay = false
    @Environment(\.dismiss) private var dismiss

    private var found: [Place] {
        let all = world.places(for: search)
        return isByWay ? all.sorted { (world.distance(to: $0) ?? .infinity) < (world.distance(to: $1) ?? .infinity) } : all
    }

    var body: some View {
        NavigationStack {
            List {
                if search.isEmpty {
                    if let near = world.suggested { Section("Suggested") { row(near, note: "Nearest hub") } }
                    let stars = choices.favourites.compactMap(world.place)
                    if !stars.isEmpty { Section("Favourites") { ForEach(stars) { row($0) } } }
                    let last = choices.recent.compactMap(world.place).filter { !choices.isFavourite($0) }.prefix(3)
                    if !last.isEmpty { Section("Recent") { ForEach(last) { row($0) } } }
                }
                Section {
                    ForEach(found) { row($0) }
                } header: {
                    HStack {
                        Text(search.isEmpty ? "All \(world.places.count) places" : "Found")
                        Spacer()
                        Button(isByWay ? "Nearest first" : "By name", systemImage: "arrow.up.arrow.down") { withAnimation { isByWay.toggle() } }
                            .font(.footnote.weight(.semibold)).textCase(nil)
                    }
                } footer: {
                    if world.isLate {
                        Text("This is the list of the last time. ioGrid does not answer right now.")
                    } else if world.places.contains(where: \.isHome) {
                        Text("Home: somebody there shares their internet connection. Websites see the address of that home. The home sees which servers you reach, but not your address.")
                    }
                }
            }
            .overlay { if found.isEmpty, !search.isEmpty { ContentUnavailableView.search(text: search) } }
            .scrollContentBackground(.hidden)
            .background(Color.night.opacity(0.6))
            .searchable(text: $search, placement: .navigationBarDrawer(displayMode: .always), prompt: "City or country")
            .refreshable { await world.refresh() }
            .navigationTitle("Where to?")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .topBarTrailing) { Button("Close", systemImage: "xmark") { dismiss() }.tint(.ink) } }
        }
        .presentationDetents([.large])
        .presentationBackground(.ultraThinMaterial)
    }

    private func row(_ place: Place, note: LocalizedStringKey? = nil) -> some View {
        HStack(spacing: 14) {
            Button { pick(place) } label: {
                HStack(spacing: 14) {
                    Text(place.flag).font(.title)
                    VStack(alignment: .leading, spacing: 1) {
                        Text(place.name).font(.body.weight(.medium)).foregroundStyle(Color.ink)
                        if let note { Text(note).font(.footnote).foregroundStyle(Color.soft) } else if !place.city.isEmpty {
                            Text(place.countryName).font(.footnote).foregroundStyle(Color.soft)
                        }
                    }
                    Spacer()
                    if vpn.isOn, vpn.place == place {
                        Label("Here", systemImage: "lock.fill").font(.footnote.weight(.semibold)).foregroundStyle(Color.sun)
                    } else if !place.isHome, let way = world.distance(to: place) {
                        Text(wayText(way)).font(.footnote.monospacedDigit()).foregroundStyle(Color.soft)
                    }
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            Button { choices.toggle(place) } label: {
                Image(systemName: choices.isFavourite(place) ? "star.fill" : "star")
                    .foregroundStyle(choices.isFavourite(place) ? Color.sun : Color.soft)
                    .frame(width: 36, height: 44).contentShape(Rectangle())
                    .symbolEffect(.bounce, value: choices.isFavourite(place))
            }
            .buttonStyle(.plain)
            .accessibilityLabel(choices.isFavourite(place) ? "Remove from favourites" : "Add to favourites")
        }
        .listRowBackground(Color.veil.opacity(0.06))
        .sensoryFeedback(.selection, trigger: choices.isFavourite(place))
    }
}
