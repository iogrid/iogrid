import SwiftUI

/// The look of every sheet with settings.
struct Panel<Content: View>: View {
    let title: LocalizedStringKey
    @ViewBuilder let content: Content
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            Form { content.listRowBackground(Color.veil.opacity(0.06)) }
                .contentMargins(.top, 8, for: .scrollContent)
                .listSectionSpacing(.compact)
                .scrollContentBackground(.hidden)
                .background(Color.night.opacity(0.6))
                .navigationTitle(title)
                .navigationBarTitleDisplayMode(.inline)
                .toolbar { ToolbarItem(placement: .topBarTrailing) { Button("Close", systemImage: "xmark") { dismiss() }.tint(.ink) } }
        }
        .presentationBackground(.ultraThinMaterial)
    }
}

/// The sign in the colour of the sun, in a column of its own.
struct Tinted: LabelStyle {
    func makeBody(configuration: Configuration) -> some View {
        HStack(spacing: 14) {
            configuration.icon.foregroundStyle(Color.sun).frame(width: 28)
            configuration.title.foregroundStyle(Color.ink)
        }
    }
}

// MARK: - Protection

struct ProtectionView: View {
    @State private var choices = Choices.shared
    @State private var vpn = VPN.shared
    @State private var wifi = ""
    @State private var isCopied = false
    @State private var number = (try? Identity.mine())?.shown ?? ""

    /// What the tunnel has to hear of.
    private struct Told: Equatable { let shield: Shield, isDouble: Bool, isDisguised: Bool, always: Choices.Always, trusted: [String] }
    private var state: Told { Told(shield: choices.shield, isDouble: choices.isDouble, isDisguised: choices.isDisguised, always: choices.always, trusted: choices.trusted) }

    var body: some View {
        Panel(title: "Protection") {
            Section {
                Picker(selection: $choices.shield) {
                    Text("Nothing").tag(Shield.off)
                    Text("Ads and trackers").tag(Shield.ads)
                    Text("Dangerous websites").tag(Shield.threats)
                    Text("Ads, trackers and adult content").tag(Shield.family)
                } label: { Label("Block", systemImage: "hand.raised.fill") }
                    .pickerStyle(.navigationLink)
            } footer: {
                switch choices.shield {
                case .off: Text("In every app, not only in the browser.")
                case .ads, .family: Text("In every app. The names of websites are looked up by AdGuard, through the VPN, so it does not learn who you are.")
                case .threats: Text("In every app. The names of websites are looked up by Quad9, through the VPN, so it does not learn who you are.")
                }
            }
            Section {
                Toggle(isOn: $choices.isDouble) { Label("Extra privacy", systemImage: "point.topleft.down.to.point.bottomright.curvepath.fill") }
                    .tint(.sun)
            } footer: {
                Text("Your VPN is already encrypted. This adds a second stop. In at a computer near you, out where you choose. So no computer on the way knows both you and where you go. It is a little slower, and what goes through counts twice.")
            }
            Section {
                Toggle(isOn: $choices.isDisguised) { Label("Always in disguise", systemImage: "theatermasks.fill") }
                    .tint(.sun)
            } footer: {
                Text("Some hotels, offices and countries stop every VPN. ioGrid then changes its connection by itself, so that it does not look like one. Switch this on to have it so from the start.")
            }
            Section {
                Picker(selection: $choices.always) {
                    Text("Only when I tap").tag(Choices.Always.off)
                    Text("On every other Wi-Fi").tag(Choices.Always.wifi)
                    Text("Everywhere").tag(Choices.Always.everywhere)
                } label: { Label("Switch on by itself", systemImage: "bolt.fill") }
                    .pickerStyle(.navigationLink)
                if choices.always != .off {
                    ForEach(choices.trusted, id: \.self) { Label($0, systemImage: "house.fill") }
                        .onDelete { choices.trusted.remove(atOffsets: $0) }
                    TextField("Name of a Wi-Fi you trust", text: $wifi)
                        .textInputAutocapitalization(.never).autocorrectionDisabled().submitLabel(.done)
                        .onSubmit {
                            let name = wifi.trimmingCharacters(in: .whitespaces)
                            if !name.isEmpty, !choices.trusted.contains(name) { choices.trusted.append(name) }
                            wifi = ""
                        }
                }
            } footer: {
                if choices.always != .off { Text("It counts from the next time you connect. On a Wi-Fi you trust it stays as it is.") }
            }
            Section {
                Label("“Hey Siri, connect ioGrid”", systemImage: "waveform")
                Link(destination: URL(string: "shortcuts://")!) { Label("Open Shortcuts", systemImage: "square.2.layers.3d.fill") }
            } footer: { Text("Say it, put it on the Action button, or let it happen by itself when you arrive somewhere.") }
            Section {
                NavigationLink { LooksView() } label: {
                    LabeledContent { Text(Look.now.name) } label: { Label("Appearance", systemImage: "paintpalette.fill") }
                }
            }
            Section("Your privacy") {
                fact("lock.shield.fill", "When a computer goes away while the VPN is on, your internet waits until ioGrid has found another one.")
                fact("eye.slash.fill", "What you open stays closed to your internet provider. It knows only that you use a VPN.")
                fact("desktopcomputer", "What you read and write on websites with a lock stays closed to the computer you go out through. It knows only which servers you reach, as your provider does without a VPN.")
                fact("person.fill.questionmark", "ioGrid knows a number and no name. It counts how much goes through, not what. A month later it no longer knows which computer you used.")
            }
            Section {
                Button {
                    UIPasteboard.general.string = number
                    isCopied = true
                } label: {
                    LabeledContent("Your number") { Text(isCopied ? String(localized: "Copied") : number).monospacedDigit() }
                }
                .foregroundStyle(Color.ink)
                LabeledContent("Version", value: Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String ?? "")
            } footer: { Text("Support asks for this number. The VPN does not know your name.") }
        }
        .onChange(of: state) { Task { await vpn.adopt() } }
    }

    private func fact(_ icon: String, _ text: LocalizedStringKey) -> some View {
        Label { Text(text).font(.subheadline).foregroundStyle(Color.soft) } icon: { Image(systemName: icon).foregroundStyle(Color.sun) }
    }
}

// MARK: - Proof

/// Does it really work? Everything here is measured now, through the tunnel.
struct ProofView: View {
    @State private var vpn = VPN.shared

    var body: some View {
        Panel(title: "Your connection") {
            Section {
                if let seen = vpn.seen {
                    let country = Place(id: seen.country.lowercased() + "-")
                    VStack(spacing: 8) {
                        Text(country.flag).font(.system(size: 64))
                        Text(country.countryName).font(.display(28, relativeTo: .title))
                        Text(seen.address).font(.body.monospaced()).foregroundStyle(Color.soft).textSelection(.enabled)
                    }
                    .frame(maxWidth: .infinity).padding(.vertical, 12)
                } else {
                    HStack { Spacer(); ProgressView(); Spacer() }.padding(.vertical, 40)
                }
            }
            Section {
                check(vpn.isOn, "Everything goes through the VPN")
                check(vpn.seen != nil && vpn.seen?.country == vpn.place?.country, "Websites see \(vpn.place?.countryName ?? "")")
                if vpn.isOn, let place = vpn.place {
                    if let entry = vpn.entry { check(true, "In at \(entry.name): the computer in \(place.name) does not see your address") }
                    if place.isHome { check(true, "In through ioGrid: the home does not see your address") }
                    if vpn.isDisguised { check(true, "In disguise: to your network it does not look like a VPN") }
                    if vpn.hasSecondKey { check(true, "Safe from future quantum computers too, as far as \(place.name)") }
                }
                if let delay = vpn.seen?.delay { LabeledContent("To the internet and back", value: "\(delay) ms") }
            } footer: { Text("Asked just now at 1.1.1.1, through the VPN.") }
            Section("Since \(vpn.since?.formatted(date: .omitted, time: .shortened) ?? "")") {
                LabeledContent("Received", value: sizeText(vpn.received))
                LabeledContent("Sent", value: sizeText(vpn.sent))
            }
            Section { Button { vpn.prove() } label: { Label("Look again", systemImage: "arrow.clockwise").labelStyle(Tinted()) } }
        }
        .presentationDetents([.large])
    }

    private func check(_ isGood: Bool, _ text: LocalizedStringKey) -> some View {
        Label { Text(text) } icon: {
            Image(systemName: isGood ? "checkmark.circle.fill" : "circle.dotted").foregroundStyle(isGood ? Color.sun : Color.soft)
        }
    }
}

// MARK: - Welcome

struct Welcome: View {
    @State private var choices = Choices.shared

    var body: some View {
        VStack(alignment: .leading, spacing: 18) {
            Spacer()
            Text("Be anywhere.").font(.display(44)).accessibilityAddTraits(.isHeader)
            Text("Every light is a computer of the ioGrid network. Tap one and browse from there.")
                .font(.title3).foregroundStyle(Color.soft)
            VStack(alignment: .leading, spacing: 14) {
                Label("No sign-up, no name, no e-mail", systemImage: "person.fill.questionmark")
                Label("2 GB free every month", systemImage: "gift.fill")
                Label("ioGrid keeps no list of what you open", systemImage: "eye.slash.fill")
            }
            .font(.body.weight(.medium)).labelStyle(Tinted())
            Button("Start") { withAnimation(.smooth(duration: 0.6)) { choices.welcomed = true } }.buttonStyle(MainButton()).padding(.top, 8)
            Text("When you connect for the first time, iPhone asks whether ioGrid may add a VPN. Choose Allow.")
                .font(.footnote).foregroundStyle(Color.soft).frame(maxWidth: .infinity).multilineTextAlignment(.center)
        }
        .padding(24)
        .background(LinearGradient(stops: [.init(color: .clear, location: 0.3), .init(color: .night.opacity(0.92), location: 0.52), .init(color: .night, location: 0.62)], startPoint: .top, endPoint: .bottom).ignoresSafeArea())
    }
}

/// The sets of colours. A tap shows the whole app in them.
struct LooksView: View {
    var body: some View {
        List {
            ForEach(Look.all.indices, id: \.self) { i in
                Button { Look.choose(i) } label: {
                    HStack(spacing: 14) {
                        HStack(spacing: -8) {
                            ForEach(Array([Look.all[i].night, Look.all[i].ice, Look.all[i].sun].enumerated()), id: \.offset) {
                                Circle().fill($0.element).strokeBorder(Color.veil.opacity(0.3)).frame(width: 28, height: 28)
                            }
                        }
                        .accessibilityHidden(true)
                        Text(Look.all[i].name).foregroundStyle(Color.ink)
                        Spacer()
                        if i == Look.index { Image(systemName: "checkmark").foregroundStyle(Color.sun) }
                    }
                }
                .accessibilityAddTraits(i == Look.index ? .isSelected : [])
                .listRowBackground(Color.veil.opacity(0.06))
            }
        }
        .scrollContentBackground(.hidden)
        .background(Color.night.opacity(0.6))
        .navigationTitle("Appearance")
    }
}
