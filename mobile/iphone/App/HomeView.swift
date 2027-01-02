import SwiftUI

struct HomeView: View {
    @State private var vpn = VPN.shared
    @State private var world = World.shared
    @State private var choices = Choices.shared
    @State private var account = Account.shared
    @State private var sheet: Sheet?
    /// The height between the words above and the buttons below, for the globe.
    @State private var free = 0.0...600.0
    @Environment(\.scenePhase) private var life

    enum Sheet: String, Identifiable { case places, protection, wallet, proof; var id: String { rawValue } }

    /// The place on the plate: where the VPN goes out, or where it would.
    private var place: Place? {
        if vpn.phase != .off, let place = vpn.place { return place }
        return world.place(choices.place) ?? world.suggested
    }

    /// Nobody has signed in. The globe and its places are there all the same.
    private var isAsking: Bool { !account.isIn && account.isKnown && vpn.isKnown && vpn.phase == .off }

    var body: some View {
        screen
            .preferredColorScheme(.look)
            .tint(.sun)
            .preferredColorScheme(.look)
            .sheet(item: $sheet) { page($0).preferredColorScheme(.look).tint(.sun) }
            .task(id: life) {
                guard life == .active else { return vpn.watch(false) }
                if !Pictures.isPlaying {
                    await vpn.look()
                    vpn.watch(true)
                }
                async let places: Void = world.refresh()
                await account.refresh()
                await places
            }
            // A VPN that was on only falls silent when somebody has ended its key on another device.
            .task(id: vpn.problem) { if vpn.problem == .silent { await account.refresh() } }
            .onChange(of: account.isIn) { if !$1 { sheet = nil } }
            .sensoryFeedback(trigger: vpn.phase) { (_: Phase, now: Phase) -> SensoryFeedback? in
                switch now {
                case .on: .success
                case .connecting, .moving, .leaving: .impact(weight: .medium)
                case .off: nil
                }
            }
            .sensoryFeedback(trigger: vpn.problem) { (_: Problem?, now: Problem?) -> SensoryFeedback? in now == nil ? nil : .error }
            .onAppear { Pictures.play(vpn, world) { sheet = $0 } }
    }

    private var screen: some View {
        ZStack {
            LinearGradient(colors: [.night, Color.dusk.opacity(vpn.isOn ? 0.75 : 0.45), .night], startPoint: .top, endPoint: .bottom)
                .animation(.easeInOut(duration: 1.2), value: vpn.isOn)
                .ignoresSafeArea()
            Globe(places: world.places, chosen: place, over: through, here: world.here, phase: vpn.phase, flow: vpn.speed.down + vpn.speed.up, free: free, isIdle: isAsking && choices.place == nil, pick: go)
                .ignoresSafeArea()
            VStack(spacing: 0) {
                top
                headline.padding(.top, 14)
                Color.clear.contentShape(.rect).allowsHitTesting(false)
                    .onGeometryChange(for: ClosedRange<Double>.self) {
                        let frame = $0.frame(in: .global)
                        return Double(frame.minY + 10)...Double(max(frame.minY + 11, frame.maxY))
                    } action: { free = $0 }
                if isAsking {
                    SignIn().padding(20).plate().padding(.horizontal, 12).transition(.opacity)
                } else {
                    chips.padding(.bottom, 12)
                    plate
                }
            }
            .padding(.bottom, 6)
            .animation(.smooth(duration: 0.6), value: isAsking)
        }
    }

    @ViewBuilder
    private func page(_ sheet: Sheet) -> some View {
        switch sheet {
        case .places: PlacesView(pick: go)
        case .protection: ProtectionView()
        case .wallet: WalletView()
        case .proof: ProofView()
        }
    }

    private func go(to place: Place) {
        sheet = nil
        // Without a sign-in there is nothing to switch on yet.
        if isAsking { choices.place = place.id } else { Task { await vpn.go(to: place) } }
    }

    // MARK: above

    private var top: some View {
        HStack {
            if account.isIn {
                Button { sheet = .wallet } label: {
                    Label(left, systemImage: "circle.hexagongrid.fill")
                        .font(.subheadline.weight(.semibold)).monospacedDigit().contentTransition(.numericText()).padding(.horizontal, 14).frame(height: 44)
                }
                .bead()
                .animation(.smooth, value: left)
                .accessibilityLabel("Wallet")
                .accessibilityValue(left)
            }
            Spacer()
            Button { sheet = .protection } label: {
                Image(systemName: choices.shield == .off && choices.always == .off ? "shield" : "shield.lefthalf.filled")
                    .font(.body.weight(.semibold)).frame(width: 44, height: 44)
            }
            .bead()
            .accessibilityLabel("Protection")
        }
        .foregroundStyle(Color.ink)
        .padding(.horizontal, 18)
    }

    /// "1.6 GRID". Of much nobody counts the hundredths.
    private var left: String {
        guard let much = account.left?.available else { return "GRID" }
        return "\(much.text(digits: much.nano < 100_000_000_000 ? 2 : 0)) GRID"
    }

    private var headline: some View {
        VStack(spacing: 6) {
            Text(isAsking ? "Be anywhere." : title)
                .font(.display(34)).multilineTextAlignment(.center).minimumScaleFactor(0.6).lineLimit(2)
                .contentTransition(.opacity)
                .accessibilityAddTraits(.isHeader)
            if isAsking { choice } else { subtitle.font(.subheadline.weight(.medium)).foregroundStyle(Color.soft) }
        }
        .padding(.horizontal, 24)
        .shadow(color: .night.opacity(0.8), radius: 12)
        .animation(.smooth(duration: 0.4), value: vpn.phase)
        .animation(.smooth(duration: 0.4), value: vpn.place)
    }

    @ViewBuilder
    private var choice: some View {
        if let place {
            Button { sheet = .places } label: {
                HStack(spacing: 8) {
                    Text(place.flag)
                    Text(place.name).lineLimit(1)
                    Image(systemName: "chevron.up").imageScale(.small).foregroundStyle(Color.soft)
                }
                .font(.subheadline.weight(.semibold)).foregroundStyle(Color.ink).padding(.horizontal, 14).frame(height: 44)
            }
            .bead()
            .accessibilityHint("Choose another place")
        }
    }

    private var title: LocalizedStringKey {
        switch vpn.phase {
        case .off: vpn.isKnown ? "Where to?" : " "
        case .connecting: "Going to \(vpn.place?.spoken ?? "")"
        case .on: "You are in \(vpn.place?.spoken ?? "")"
        case .moving: vpn.hasAsked ? "Moving to \(vpn.place?.spoken ?? "")" : "Looking for another way"
        case .leaving: "Coming home"
        }
    }

    @ViewBuilder
    private var subtitle: some View {
        switch vpn.phase {
        case .off: Text(vpn.isKnown ? "Tap a light and browse from there" : " ")
        case .connecting: Text("One moment")
        case .moving: Text(vpn.hasAsked ? "You stay protected on the way" : "Until then nothing leaves your iPhone")
        case .leaving: Text("One moment")
        case .on:
            HStack(spacing: 6) {
                Image(systemName: "lock.fill").foregroundStyle(Color.sun).imageScale(.small)
                Text("Protected")
                if let since = vpn.since { Text(since, style: .timer).monospacedDigit() }
            }
            .accessibilityElement(children: .combine)
        }
    }

    // MARK: below

    /// One tap to the places one needs: the nearest crossing, the favourites, the last ones.
    private var quick: [Place] {
        let ids = choices.favourites + choices.recent
        var all = ids.compactMap(world.place)
        if let near = world.suggested { all.append(near) }
        all += world.places.filter(\.isHub)
        return all.reduce(into: []) { if !$0.contains($1) { $0.append($1) } }.prefix(12).map { $0 }
    }

    private var chips: some View {
        ScrollView(.horizontal) {
            HStack(spacing: 8) {
                ForEach(quick) { place in
                    Button { go(to: place) } label: {
                        HStack(spacing: 7) {
                            Text(place.flag)
                            Text(place.name).font(.subheadline.weight(.medium))
                            if choices.isFavourite(place) { Image(systemName: "star.fill").font(.caption2).foregroundStyle(Color.sun) }
                        }
                        .padding(.horizontal, 14).frame(height: 44)
                    }
                    .foregroundStyle(Color.ink)
                    .bead(tint: vpn.isOn && place == vpn.place ? .sun.opacity(0.35) : nil)
                    .accessibilityHint("Go there now")
                }
            }
            .padding(.horizontal, 18)
        }
        .scrollIndicators(.hidden)
        .scrollClipDisabled()
    }

    private var plate: some View {
        VStack(spacing: 14) {
            if let problem { trouble(problem) }
            if let place { row(place) } else if world.isLate { Text(Problem.serviceDown.title).foregroundStyle(Color.soft).padding() } else { ProgressView().padding() }
            if vpn.phase == .on { live }
            button
        }
        .padding(16)
        .plate()
        .padding(.horizontal, 12)
        .animation(.spring(duration: 0.5, bounce: 0.15), value: vpn.phase)
        .animation(.spring(duration: 0.4), value: problem)
    }

    private func row(_ place: Place) -> some View {
        Button { sheet = .places } label: {
            HStack(spacing: 14) {
                Text(place.flag).font(.system(size: 38))
                VStack(alignment: .leading, spacing: 2) {
                    Text(place.name).font(.title3.weight(.semibold)).foregroundStyle(Color.ink)
                    Text(detail(place)).font(.subheadline).foregroundStyle(Color.soft).lineLimit(1)
                }
                Spacer()
                Image(systemName: "chevron.up").font(.body.weight(.semibold)).foregroundStyle(Color.soft)
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityHint("Choose another place")
        .accessibilityIdentifier("place")
    }

    /// The first of two computers: the one that is there, or the one that would be taken.
    private var through: Place? {
        guard vpn.phase == .off else { return vpn.entry }
        return place.flatMap { choices.isDouble(to: $0) ? world.entries(to: $0).first : nil }
    }

    private func detail(_ place: Place) -> String {
        var parts = place.city.isEmpty ? [] : [place.countryName]
        if let through { parts.append(String(localized: "through \(through.name)")) } else if !place.isHome, let way = world.distance(to: place) { parts.append(wayText(way)) }
        return parts.joined(separator: " · ")
    }

    private var live: some View {
        Button { sheet = .proof } label: {
            VStack(spacing: 10) {
                HStack(alignment: .firstTextBaseline) {
                    figure("arrow.down", vpn.speed.down, .sun)
                    Spacer()
                    figure("arrow.up", vpn.speed.up, .ice)
                    Spacer()
                    if let delay = vpn.seen?.delay {
                        Label("\(delay) ms", systemImage: "timer").labelStyle(.titleAndIcon).foregroundStyle(Color.soft)
                    }
                }
                .font(.footnote.weight(.semibold).monospacedDigit())
                SpeedLines(history: vpn.history).frame(height: 38)
                HStack(spacing: 6) {
                    if let seen = vpn.seen {
                        Image(systemName: "checkmark.seal.fill").foregroundStyle(Color.sun)
                        Text("Websites see \(Place(id: seen.country.lowercased() + "-").countryName)")
                        Text(seen.address).foregroundStyle(Color.soft).lineLimit(1).truncationMode(.middle)
                    } else {
                        ProgressView().controlSize(.mini)
                        Text("Checking your connection").foregroundStyle(Color.soft)
                    }
                    Spacer()
                    Image(systemName: "chevron.forward").foregroundStyle(Color.soft)
                }
                .font(.footnote.weight(.medium))
                .foregroundStyle(Color.ink)
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .transition(.opacity.combined(with: .move(edge: .bottom)))
    }

    private func figure(_ icon: String, _ value: Double, _ color: Color) -> some View {
        HStack(spacing: 5) {
            Image(systemName: icon).foregroundStyle(color)
            Text(speedText(value)).foregroundStyle(Color.ink).contentTransition(.numericText()).animation(.default, value: value)
        }
        .accessibilityElement(children: .combine)
        .accessibilityLabel(icon == "arrow.down" ? "Download" : "Upload")
        .accessibilityValue(speedText(value))
    }

    @ViewBuilder
    private var button: some View {
        switch vpn.phase {
        case .off:
            if account.isUsedUp {
                Button("Get more") { sheet = .wallet }.buttonStyle(MainButton()).accessibilityIdentifier("more")
            } else {
                Button("Connect") { if let place { go(to: place) } }
                    .buttonStyle(MainButton()).disabled(place == nil).accessibilityIdentifier("connect")
            }
        case .connecting:
            Button("Cancel") { Task { await vpn.leave() } }.buttonStyle(MainButton(isQuiet: true))
        case .on, .moving:
            Button("Disconnect") { Task { await vpn.leave() } }.buttonStyle(MainButton(isQuiet: true)).accessibilityIdentifier("disconnect")
        case .leaving:
            Button {} label: { ProgressView() }.buttonStyle(MainButton(isQuiet: true)).disabled(true)
        }
    }

    /// What our server says of the account. It stays until it is no longer so.
    private var lasting: Problem? { vpn.phase != .off ? nil : account.isFrozen ? .frozen : account.isUsedUp ? .usedUp : nil }

    private var problem: Problem? {
        // There is GRID again.
        lasting ?? (vpn.problem == .usedUp && !account.isGiftWaiting ? nil : vpn.problem)
    }

    private func trouble(_ problem: Problem) -> some View {
        HStack(alignment: .top, spacing: 12) {
            Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(Color.trouble)
            VStack(alignment: .leading, spacing: 3) {
                Text(problem == .usedUp && account.isGiftWaiting ? String(localized: "More is on the way") : problem.title).font(.subheadline.weight(.semibold))
                if !problem.advice.isEmpty { Text(problem.advice).font(.footnote).foregroundStyle(Color.soft) }
                if problem.elsewhere, let next = world.suggested(besides: vpn.place) {
                    Button { go(to: next) } label: { Text("Go to \(next.name) instead").multilineTextAlignment(.leading) }
                        .font(.footnote.weight(.semibold)).padding(.top, 4)
                }
            }
            Spacer(minLength: 0)
            if lasting == nil {
                Button { vpn.problem = nil } label: { Image(systemName: "xmark").font(.footnote.weight(.bold)).foregroundStyle(Color.soft).frame(width: 30, height: 30) }
                    .accessibilityLabel("Close")
            }
        }
        .padding(12)
        .background(Color.trouble.opacity(0.12), in: .rect(cornerRadius: 18))
        .transition(.scale(scale: 0.95).combined(with: .opacity))
    }
}

/// The last minute: what came in, and what went out.
struct SpeedLines: View {
    let history: [VPN.Speed]

    var body: some View {
        Canvas { context, size in
            let top = max(60_000, history.map { max($0.down, $0.up) }.max() ?? 0) * 1.1
            for (value, color) in [(\VPN.Speed.down, Color.sun), (\VPN.Speed.up, Color.ice)] {
                let step = size.width / 59
                let points = history.enumerated().map { i, speed in
                    CGPoint(x: size.width - Double(history.count - 1 - i) * step, y: size.height - 1 - (size.height - 2) * speed[keyPath: value] / top)
                }
                guard let first = points.first, let last = points.last else { continue }
                var line = Path()
                line.move(to: first)
                for (a, b) in zip(points, points.dropFirst()) {
                    let middle = (a.x + b.x) / 2
                    line.addCurve(to: b, control1: CGPoint(x: middle, y: a.y), control2: CGPoint(x: middle, y: b.y))
                }
                var field = line
                field.addLine(to: CGPoint(x: last.x, y: size.height))
                field.addLine(to: CGPoint(x: first.x, y: size.height))
                context.fill(field, with: .linearGradient(Gradient(colors: [color.opacity(0.28), .clear]), startPoint: .zero, endPoint: CGPoint(x: 0, y: size.height)))
                context.stroke(line, with: .color(color), style: StrokeStyle(lineWidth: 1.8, lineCap: .round, lineJoin: .round))
            }
        }
        .accessibilityHidden(true)
    }
}
