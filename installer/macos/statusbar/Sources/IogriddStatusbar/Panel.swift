// The small panel under the sign at the top of the screen: the quick switch. The window has the rest (Window.swift), and
// both show the same globe, words and switch. The words are those of the iPhone app.

import Cocoa
import SwiftUI

/// What the panel can do besides the switch.
struct PanelWays {
    var open: (Page?) -> Void = { _ in }
    var signIn: () -> Void = {}
    /// The little menu in the corner.
    var more: () -> Void = {}
}

/// What else there is to do on this Mac, a line each.
final class Note: ObservableObject {
    /// Where a line leads. `pages`: those that had the switches before this app had them.
    enum Way { case window, mac, pages, update, vpn }

    struct Line: Identifiable, Equatable {
        let words: String, way: Way
        var id: String { words }
    }

    @Published private(set) var lines: [Line] = []
    var press: (Way) -> Void = { _ in }

    func show(_ lines: [Line]) {
        if lines != self.lines { self.lines = lines }
    }

    /// `others`: what the whole ioGrid itself says that it does for others. It brings this app along with its own update, and
    /// then the VPN beside it can be one from before 0.1.25, which cannot say what is on.
    @MainActor
    static func lines(isIn: Bool, isOld: Bool, parts: Parts, others: [String], isChanged: Bool, update: String?) -> [Line] {
        let isBeside = parts.hasLooked && !parts.isSharing && !others.isEmpty
        var lines: [Line] = []
        if isBeside || !isIn && parts.isSharing { lines.append(Line(words: "This Mac works for others", way: isBeside ? .pages : .mac)) }
        if isChanged { lines.append(Line(words: "Something changed on this Mac", way: isBeside ? .pages : parts.shown.isEmpty ? .window : .mac)) }
        if let update { lines.append(Line(words: "Update to \(update)", way: .update)) }
        if isOld { lines.append(Line(words: "Update the VPN", way: .vpn)) }
        return lines
    }
}

struct Panel: View {
    @ObservedObject var vpn: VPN
    @ObservedObject var account: Account
    @ObservedObject var note: Note
    let ways: PanelWays
    /// For a picture.
    var stands = false
    @State var isChoosing = false
    @Environment(\.colorScheme) private var scheme

    private var look: Look { .of(scheme) }

    var body: some View {
        Group {
            if isChoosing {
                Places(vpn: vpn, look: look) { place in
                    isChoosing = false
                    if let place { go(to: place) }
                }
            } else {
                home
            }
        }
        .frame(width: 320)
        .background(look.night)
        .foregroundStyle(look.ink)
        .tint(look.sun)
    }

    private func go(to place: Place?) { Task { await account.go(to: place) } }

    /// The VPN has a key of its own, so it can run on while nobody is signed in to this app.
    var hasToSignIn: Bool {
        guard !account.isSignedIn, !vpn.isOld, vpn.status?.state != .on, vpn.status?.state != .connecting else { return false }
        return vpn.status?.signedIn != true || vpn.status?.reason == VPNTrouble.signedOut
    }

    private var home: some View {
        VStack(spacing: 0) {
            top
            VStack(spacing: 12) {
                if let trouble = vpn.trouble ?? account.trouble, !hasToSignIn, !vpn.isUsedUp {
                    TroubleCard(trouble: trouble, look: look, signIn: trouble == VPNTrouble(VPNTrouble.signIn) ? ways.signIn : nil)
                }
                if !hasToSignIn { PlaceCard(vpn: vpn, look: look) { isChoosing = true } }
                ForEach(note.lines) { line in link(line.words, look.sun) { note.press(line.way) } }
                if !hasToSignIn {
                    HStack {
                        if account.isSignedIn, let grid = account.grid {
                            Text("\(grid) GRID").monospacedDigit().accessibilityLabel("\(grid) GRID left")
                        }
                        Spacer()
                        link("Open ioGrid", look.sun) { ways.open(nil) }
                    }
                    .font(.system(size: 12, weight: .medium)).padding(.horizontal, 2)
                }
            }
            .padding(.horizontal, 16).padding(.bottom, 14)
        }
    }

    private func link(_ words: String, _ color: Color, _ press: @escaping () -> Void) -> some View {
        Button(action: press) { Text(words).font(.system(size: 12, weight: .medium)).foregroundStyle(color).contentShape(Rectangle()) }.buttonStyle(.plain)
    }

    private var top: some View {
        ZStack(alignment: .top) {
            GlobeGround(vpn: vpn, look: look, stands: stands) { if !hasToSignIn { go(to: $0) } }
            HStack {
                Text("ioGrid").font(.system(size: 12, weight: .semibold)).foregroundStyle(look.soft)
                if let version = vpn.status?.version, !version.isEmpty {
                    Text(version).font(.system(size: 11)).foregroundStyle(look.soft)
                }
                if vpn.isNew { Text("Updated").font(.system(size: 11, weight: .semibold)).foregroundStyle(look.sun) }
                Spacer()
                Button(action: ways.more) {
                    Image(systemName: "ellipsis").font(.system(size: 13, weight: .semibold)).foregroundStyle(look.soft)
                        .frame(width: 28, height: 22).contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel("More")
            }
            .padding(.leading, 16).padding(.trailing, 10).padding(.top, 10)
            VStack(spacing: 0) {
                Spacer()
                if hasToSignIn {
                    Button("Sign in") { ways.open(nil) }.buttonStyle(BigButton(look: look)).frame(width: 180)
                } else {
                    Head(vpn: vpn, look: look, size: 23, stands: stands) { go(to: nil) }
                }
            }
            .padding(.horizontal, 20).padding(.bottom, 18)
        }
        .frame(height: 300)
        .clipped()
    }
}

// MARK: - what the panel and the window share

/// The globe, and solid ground for words and switch.
struct GlobeGround: View {
    @ObservedObject var vpn: VPN
    let look: Look
    var stands = false
    let pick: (Place) -> Void

    var body: some View {
        let state = vpn.status?.state ?? .off
        ZStack {
            LinearGradient(colors: [look.dusk.opacity(0.55), look.night.opacity(0)], startPoint: .top, endPoint: .bottom)
            Globe(places: vpn.places, chosen: vpn.place, here: vpn.here, isOn: state == .on, isGoing: state == .connecting || vpn.isAsking, look: look, stands: stands, pick: pick)
            LinearGradient(stops: [.init(color: look.night.opacity(0), location: 0.26), .init(color: look.night.opacity(0.9), location: 0.56), .init(color: look.night, location: 0.72)],
                           startPoint: .top, endPoint: .bottom)
                .allowsHitTesting(false)
        }
    }
}

/// Where this Mac is, and the large switch.
struct Head: View {
    @ObservedObject var vpn: VPN
    let look: Look
    let size: Double
    var stands = false
    let go: () -> Void

    private var state: VPNStatus.State { vpn.status?.state ?? .off }

    var body: some View {
        VStack(spacing: 4) {
            Text(title)
                .font(.system(size: size, weight: .bold).width(.expanded))
                .multilineTextAlignment(.center).lineLimit(2).minimumScaleFactor(0.7)
                .accessibilityAddTraits(.isHeader)
            subtitle.font(.system(size: 13)).foregroundStyle(look.soft)
            Toggle("VPN", isOn: Binding(
                get: { state == .on || state == .connecting },
                set: { $0 ? go() : vpn.leave() }))
                .toggleStyle(LargeSwitch(look: look, isGoing: state == .connecting || vpn.isAsking))
                .disabled(vpn.status == nil || vpn.isAsking)
                .opacity(vpn.status == nil ? 0.5 : 1)
                .padding(.top, 12)
        }
    }

    private var title: String {
        let name = vpn.place?.name ?? ""
        if vpn.isUsedUp { return "Your GRID is used up" }
        switch vpn.status?.state {
        case nil: return vpn.trouble == nil ? "One moment" : "The VPN is off"
        case .off: return "Where to?"
        case .failed: return "The VPN is off"
        case .connecting where vpn.status?.isBare == true: return "Not protected now"
        case .connecting: return name.isEmpty ? "One moment" : "Going to \(name)"
        case .on: return "You are in \(name)"
        }
    }

    @ViewBuilder private var subtitle: some View {
        switch vpn.status?.state {
        case _ where vpn.isUsedUp: Text("The VPN is off")
        case nil, .off: EmptyView()
        case .failed: Text("This Mac is on its own connection")
        case .connecting where vpn.status?.isBare == true: Text("This Mac is on its own connection")
        // The way is being changed or repaired.
        case .connecting: Text(vpn.status?.since == nil ? "One moment" : "Until then nothing leaves your Mac")
        case .on:
            HStack(spacing: 6) {
                Image(systemName: "lock.fill").font(.system(size: 10)).foregroundStyle(look.lamp)
                Text("Protected")
                if let since = vpn.status?.since {
                    if stands { Text("12:04").monospacedDigit() } else { Text(since, style: .timer).monospacedDigit().fixedSize() }
                }
            }
        }
    }
}

/// What a card of the first page stands on.
struct Card: ViewModifier {
    let look: Look

    func body(content: Content) -> some View {
        content
            .padding(.horizontal, 14).frame(height: 54)
            .background(look.veil.opacity(0.07), in: RoundedRectangle(cornerRadius: 14))
            .overlay(RoundedRectangle(cornerRadius: 14).strokeBorder(look.veil.opacity(0.1)))
            .contentShape(RoundedRectangle(cornerRadius: 14))
    }
}

struct PlaceCard: View {
    @ObservedObject var vpn: VPN
    let look: Look
    let press: () -> Void

    var body: some View {
        Button(action: press) {
            HStack(spacing: 12) {
                if let place = vpn.place {
                    Text(place.flag).font(.system(size: 26))
                    VStack(alignment: .leading, spacing: 1) {
                        Text(place.name).font(.system(size: 14, weight: .semibold)).lineLimit(1)
                        Text(vpn.status?.place.isEmpty == false ? place.countryName : "Suggested").font(.system(size: 12)).foregroundStyle(look.soft).lineLimit(1)
                    }
                } else {
                    Image(systemName: "globe").font(.system(size: 20)).foregroundStyle(look.lamp)
                    Text("Choose a place").font(.system(size: 14, weight: .semibold))
                }
                Spacer(minLength: 0)
                Image(systemName: "chevron.right").font(.system(size: 12, weight: .semibold)).foregroundStyle(look.soft)
            }
            .modifier(Card(look: look))
        }
        .buttonStyle(.plain)
        .accessibilityHint("Choose another place")
    }
}

struct TroubleCard: View {
    let trouble: VPNTrouble
    let look: Look
    var signIn: (() -> Void)?

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 10) {
            Image(systemName: "exclamationmark.circle.fill").foregroundStyle(look.trouble)
            VStack(alignment: .leading, spacing: 2) {
                Text(trouble.title).font(.system(size: 13, weight: .semibold))
                if !trouble.advice.isEmpty { Text(trouble.advice).font(.system(size: 12)).foregroundStyle(look.soft) }
                if let signIn {
                    Button("Open its page", action: signIn).buttonStyle(.plain).font(.system(size: 13, weight: .semibold)).foregroundStyle(look.sun)
                        .padding(.top, 5)
                }
            }
            .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
        .padding(12)
        .background(look.trouble.opacity(0.1), in: RoundedRectangle(cornerRadius: 14))
        .accessibilityElement(children: signIn == nil ? .combine : .contain)
    }
}

/// The head of a page that comes in the place of the globe.
private struct PageTitle: View {
    let title: String
    let back: () -> Void

    var body: some View {
        HStack(spacing: 8) {
            Button(action: back) {
                Image(systemName: "chevron.left").font(.system(size: 13, weight: .semibold)).frame(width: 22, height: 22).contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .keyboardShortcut(.cancelAction)
            .accessibilityLabel("Back")
            Text(title).font(.system(size: 16, weight: .bold).width(.expanded))
        }
    }
}

/// The list of the places. It comes in the place of the globe, or beside it in the window.
struct Places: View {
    @ObservedObject var vpn: VPN
    let look: Look
    let hasBack: Bool
    /// nil: back.
    let pick: (Place?) -> Void
    @State private var search = ""
    @FocusState private var isTyping: Bool

    init(vpn: VPN, look: Look, hasBack: Bool = true, pick: @escaping (Place?) -> Void) {
        (self.look, self.hasBack, self.pick) = (look, hasBack, pick)
        self.vpn = vpn
    }

    var body: some View {
        let found = vpn.places(for: search)
        VStack(alignment: .leading, spacing: 10) {
            if hasBack { PageTitle(title: "Where to?") { pick(nil) } }
            HStack(spacing: 8) {
                Image(systemName: "magnifyingglass").foregroundStyle(look.soft)
                TextField("City or country", text: $search).textFieldStyle(.plain).focused($isTyping)
                    .onSubmit { if let first = found.first, !search.isEmpty { pick(first) } }
            }
            .font(.system(size: 13))
            .padding(.horizontal, 12).frame(height: 34)
            .background(look.veil.opacity(0.08), in: Capsule())
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 0) {
                    if search.isEmpty, let near = vpn.suggested {
                        heading("Suggested")
                        row(near, note: near.isHub ? "Nearest hub" : near.countryName)
                    }
                    heading(search.isEmpty ? "All \(vpn.places.count) places" : "Found")
                    ForEach(found) { row($0, note: $0.city.isEmpty ? "" : $0.countryName) }
                    if let trouble = VPNTrouble(vpn.placesRefused) {
                        Text(vpn.places.isEmpty ? "\(trouble.title). \(trouble.advice)" : "This is the list of the last time. \(trouble.title).")
                            .font(.system(size: 12)).foregroundStyle(look.soft).padding(.vertical, 8)
                    } else if vpn.places.isEmpty {
                        ProgressView().controlSize(.small).frame(maxWidth: .infinity).padding()
                    }
                }
            }
        }
        .padding(.horizontal, 14).padding(.top, 14)
        .frame(height: 440)
        .onAppear { isTyping = true; vpn.findPlaces() }
    }

    private func heading(_ text: String) -> some View {
        Text(text).font(.system(size: 11, weight: .semibold)).foregroundStyle(look.soft).padding(.top, 8).padding(.bottom, 4)
    }

    private func row(_ place: Place, note: String) -> some View {
        Button { pick(place) } label: {
            HStack(spacing: 10) {
                Text(place.flag).font(.system(size: 20))
                VStack(alignment: .leading, spacing: 0) {
                    Text(place.name).font(.system(size: 13, weight: .medium))
                    if !note.isEmpty { Text(note).font(.system(size: 11)).foregroundStyle(look.soft) }
                }
                Spacer()
                if place.id == vpn.status?.place { Image(systemName: "checkmark").font(.system(size: 12, weight: .semibold)).foregroundStyle(look.sun) }
            }
            .frame(height: 38).contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityElement(children: .combine)
    }
}

// MARK: - where it hangs

/// Shows the panel below the sign at the top of the screen, and closes it when somebody clicks elsewhere.
final class PanelHost: NSObject, NSPopoverDelegate {
    private let popover = NSPopover()
    private let make: () -> Panel
    /// With true when it opens.
    var turned: (Bool) -> Void = { _ in }

    init(make: @escaping () -> Panel) {
        self.make = make
        super.init()
        popover.behavior = .transient
        popover.delegate = self
    }

    func toggle(at button: NSView) { popover.isShown ? close() : open(at: button) }

    func close() { popover.performClose(nil) }

    func open(at button: NSView) {
        guard !popover.isShown else { return }
        turned(true)
        let content = NSHostingController(rootView: make())
        content.sizingOptions = [.preferredContentSize]
        popover.contentViewController = content
        // Else it takes that of the menu bar, which is dark over a dark wallpaper.
        popover.appearance = NSApp.effectiveAppearance
        // Else a click into another program would not close it, and nobody could type into the search.
        NSApp.activate(ignoringOtherApps: true)
        popover.show(relativeTo: button.bounds, of: button, preferredEdge: .minY)
        guard let view = popover.contentViewController?.view, let frame = view.superview else { return }
        view.window?.makeKey()
        // The arrow has the colour of the panel too.
        let ground = Ground(frame: frame.bounds)
        ground.autoresizingMask = [.width, .height]
        frame.addSubview(ground, positioned: .below, relativeTo: view)
    }

    func popoverDidClose(_ notification: Notification) {
        // Nothing turns or asks while nobody looks.
        popover.contentViewController = nil
        turned(false)
    }
}

private final class Ground: NSView {
    override func draw(_ dirtyRect: NSRect) {
        let isDark = effectiveAppearance.bestMatch(from: [.aqua, .darkAqua]) == .darkAqua
        // As the top of the panel, where the arrow is.
        NSColor(isDark ? Look.dark.night : Look.light.night).setFill()
        dirtyRect.fill()
        NSColor((isDark ? Look.dark.dusk : Look.light.dusk).opacity(0.55)).setFill()
        dirtyRect.fill(using: .sourceOver)
    }
}
