import SwiftUI

@main
struct IoGridApp: App {
    @AppStorage("look") private var look = 0

    init() { Remote.turn = { try await VPN.shared.turn(on: $0, to: $1) } }

    var body: some SwiftUI.Scene {
        WindowGroup {
            #if targetEnvironment(simulator)
            if Pictures.scene == "widgets" { Pictures.Widgets() } else { HomeView().id(look) }
            #else
            HomeView().id(look)
            #endif
        }
    }
}

/// Pictures of the app: the simulator starts it with "-scene <name>" and has no VPN of its own. On an iPhone this does
/// nothing.
enum Pictures {
    #if targetEnvironment(simulator)
    struct Widgets: View {
        var body: some View {
            let zurich = Place(id: "ch-zurich"), places = ["fr-paris", "us-california", "jp-tokyo"].map(Place.init(id:))
            VStack(spacing: 24) {
                HStack(spacing: 24) {
                    card(WorldCard(moment: (true, nil, zurich, []), isWide: false), 158)
                    card(WorldCard(moment: (false, nil, Place(id: "om-"), []), isWide: false), 158)
                }
                card(WorldCard(moment: (true, nil, zurich, places), isWide: true), 340)
                card(TripView(state: .init(place: "ch-zurich"), isStale: false).padding(18), 340, 84)
                card(TripView(state: .init(place: "ch-zurich", isThere: true), isStale: false).padding(18), 340, 84)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(LinearGradient(colors: [.indigo, .teal], startPoint: .top, endPoint: .bottom))
            .preferredColorScheme(.look)
        }

        private func card(_ view: some View, _ width: CGFloat, _ height: CGFloat = 158) -> some View {
            view.frame(width: width, height: height).background(Color.night).clipShape(.rect(cornerRadius: 26))
        }
    }
    #endif

    static var scene: String? {
        #if targetEnvironment(simulator)
        UserDefaults.standard.string(forKey: "scene")
        #else
        nil
        #endif
    }

    static var isPlaying: Bool { scene != nil }

    static var place: Place { Place(id: UserDefaults.standard.string(forKey: "at") ?? "ch-zurich") }

    @MainActor
    static func play(_ vpn: VPN, _ world: World, open: (HomeView.Sheet) -> Void) {
        #if targetEnvironment(simulator)
        guard let name = scene else { return }
        Choices.shared.welcomed = name != "welcome"
        let place = place
        Choices.shared.isDouble = name.hasPrefix("two")
        Choices.shared.isDisguised = name == "disguise"
        switch name {
        case "connecting": vpn.play(.connecting, at: place)
        case "on": vpn.play(.on, at: place)
        case "moving": vpn.play(.moving, at: place)
        case "problem": vpn.play(.off, at: place, problem: .noAnswer)
        case "places", "found": open(.places)
        case "protection": open(.protection)
        case "wallet", "buy", "month", "month-ask", "month-code", "month-one", "month-new", "month-enter", "month-full":
            let all = ["iphone", "mac", "windows", "iphone", "android"]
            Wallet.shared.play(email: "you@example.org")
            Pass.shared.play(isPaid: ["month", "month-code", "month-one", "month-new"].contains(name),
                             devices: ["month": all, "month-code": Array(all.prefix(3)), "month-full": all, "month-one": ["iphone"], "month-new": ["iphone"]][name] ?? [])
            open(.wallet)
        case "month-own", "month-return":
            Wallet.shared.play(email: "you@example.org")
            Pass.shared.play(isPaid: false, isTakenOff: true)
            open(.wallet)
        case "signin":
            Pass.shared.play(isPaid: false)
            open(.wallet)
        case "used-up": vpn.play(.off, at: place, problem: .shareUsed)
        case "stopped":
            vpn.play(.off, at: place, problem: .stopped)
            Pass.shared.play(isPaid: false, stopped: "Spam was sent from this connection.")
        case "code":
            Wallet.shared.play(email: nil, asked: "you@example.org")
            open(.wallet)
        case "two", "two-proof", "two-on":
            vpn.play(.on, at: place)
            if name == "two" { open(.protection) } else if name == "two-proof" { open(.proof) }
        case "proof", "disguise":
            vpn.play(.on, at: place)
            open(.proof)
        default: break
        }
        #endif
    }
}
