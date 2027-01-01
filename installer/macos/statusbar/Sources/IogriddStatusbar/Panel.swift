// The small panel under the sign at the top of the screen: the VPN, and on a Mac that has the whole ioGrid what the
// menu has always shown below it. The words are those of the iPhone app.

import Cocoa
import SwiftUI

/// What today's menu shows, for the panel. The menu stays where it is made (main.swift); these are its lines.
final class Today: ObservableObject {
    struct Line: Identifiable {
        let id: Int
        let item: NSMenuItem
        let title: String
        let isOn: Bool
    }

    @Published private(set) var lines: [Line] = []

    func show(_ menu: NSMenu) {
        lines = menu.items.enumerated().compactMap { i, item in
            item.isHidden || item.isSeparatorItem ? nil : Line(id: i, item: item, title: item.title, isOn: item.isEnabled)
        }
    }
}

/// What the panel can do besides the switch.
struct PanelWays {
    var earn: () -> Void = {}
    var press: (NSMenuItem) -> Void = { _ in }
    /// The little menu in the corner.
    var more: () -> Void = {}
}

struct Panel: View {
    @ObservedObject var vpn: VPN
    @ObservedObject var today: Today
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
                    if let place { vpn.go(to: place) }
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

    private var home: some View {
        VStack(spacing: 0) {
            top
            VStack(spacing: 12) {
                if let trouble = vpn.trouble { Trouble(trouble: trouble, look: look) }
                choice
                Amount(status: vpn.status, look: look)
            }
            .padding(.horizontal, 16)
            Button(action: ways.earn) {
                Text("Earn with this computer").font(.footnote).foregroundStyle(look.soft)
                    .frame(maxWidth: .infinity).contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .padding(.vertical, 14)
            if !today.lines.isEmpty { below }
        }
    }

    // MARK: the globe with the switch

    private var state: VPNStatus.State { vpn.status?.state ?? .off }
    private var isGoing: Bool { state == .connecting || vpn.isAsking }
    private var hasAnswer: Bool { vpn.status != nil }

    private var top: some View {
        ZStack(alignment: .top) {
            LinearGradient(colors: [look.dusk.opacity(0.55), look.night.opacity(0)], startPoint: .top, endPoint: .bottom)
            Globe(places: vpn.places, chosen: vpn.place, here: vpn.here, isOn: state == .on, isGoing: isGoing, look: look, stands: stands) { vpn.go(to: $0) }
            // Words and switch stand on solid ground.
            LinearGradient(stops: [.init(color: look.night.opacity(0), location: 0.26), .init(color: look.night.opacity(0.9), location: 0.56), .init(color: look.night, location: 0.72)],
                           startPoint: .top, endPoint: .bottom)
                .allowsHitTesting(false)
            HStack {
                Text("ioGrid VPN").font(.system(size: 12, weight: .semibold)).foregroundStyle(look.soft)
                Spacer()
                Button(action: ways.more) {
                    Image(systemName: "ellipsis").font(.system(size: 13, weight: .semibold)).foregroundStyle(look.soft)
                        .frame(width: 28, height: 22).contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel("More")
            }
            .padding(.leading, 16).padding(.trailing, 10).padding(.top, 10)
            VStack(spacing: 4) {
                Spacer()
                Text(title)
                    .font(.system(size: 23, weight: .bold).width(.expanded))
                    .multilineTextAlignment(.center).lineLimit(2).minimumScaleFactor(0.7)
                    .accessibilityAddTraits(.isHeader)
                subtitle.font(.system(size: 13)).foregroundStyle(look.soft)
                Toggle("VPN", isOn: Binding(
                    get: { state == .on || state == .connecting },
                    set: { $0 ? vpn.go() : vpn.leave() }))
                    .toggleStyle(LargeSwitch(look: look, isGoing: isGoing))
                    .disabled(!hasAnswer || vpn.isAsking)
                    .opacity(hasAnswer ? 1 : 0.5)
                    .padding(.top, 12)
            }
            .padding(.horizontal, 20).padding(.bottom, 18)
        }
        .frame(height: 300)
        .clipped()
    }

    private var title: String {
        let name = vpn.place?.name ?? ""
        switch vpn.status?.state {
        case nil: return vpn.trouble == nil ? "One moment" : "The VPN is off"
        case .off: return "Where to?"
        case .failed: return "The VPN is off"
        case .connecting: return name.isEmpty ? "One moment" : "Going to \(name)"
        case .on: return "You are in \(name)"
        }
    }

    @ViewBuilder private var subtitle: some View {
        switch vpn.status?.state {
        case nil: Text(" ")
        case .off: Text("Click a light and browse from there")
        case .failed: Text("This Mac is on its own connection")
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

    // MARK: below it

    private var choice: some View {
        Button { isChoosing = true } label: {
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
            .padding(.horizontal, 14).frame(height: 54)
            .background(look.veil.opacity(0.07), in: RoundedRectangle(cornerRadius: 14))
            .overlay(RoundedRectangle(cornerRadius: 14).strokeBorder(look.veil.opacity(0.1)))
            .contentShape(RoundedRectangle(cornerRadius: 14))
        }
        .buttonStyle(.plain)
        .accessibilityHint("Choose another place")
    }

    private var below: some View {
        VStack(alignment: .leading, spacing: 0) {
            Rectangle().fill(look.veil.opacity(0.1)).frame(height: 1).padding(.bottom, 6)
            ForEach(today.lines) { line in
                if line.isOn {
                    LineButton(title: line.title, look: look) { ways.press(line.item) }
                } else {
                    Text(line.title).font(.system(size: 12)).foregroundStyle(look.soft)
                        .fixedSize(horizontal: false, vertical: true)
                        .padding(.horizontal, 16).padding(.vertical, 4)
                }
            }
        }
        .padding(.bottom, 8)
    }
}

/// A line of the menu, lit while the pointer is on it.
private struct LineButton: View {
    let title: String
    let look: Look
    let press: () -> Void
    @State private var isLit = false

    var body: some View {
        Button(action: press) {
            Text(title).font(.system(size: 13)).lineLimit(2)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 10).padding(.vertical, 4)
                .background(look.veil.opacity(isLit ? 0.1 : 0), in: RoundedRectangle(cornerRadius: 6))
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .onHover { isLit = $0 }
        .padding(.horizontal, 6)
    }
}

private struct Trouble: View {
    let trouble: VPNTrouble
    let look: Look

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 10) {
            Image(systemName: "exclamationmark.circle.fill").foregroundStyle(look.trouble)
            VStack(alignment: .leading, spacing: 2) {
                Text(trouble.title).font(.system(size: 13, weight: .semibold))
                Text(trouble.advice).font(.system(size: 12)).foregroundStyle(look.soft)
            }
            .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
        .padding(12)
        .background(look.trouble.opacity(0.1), in: RoundedRectangle(cornerRadius: 14))
        .accessibilityElement(children: .combine)
    }
}

/// What is left of the free amount, or until when it is paid.
private struct Amount: View {
    let status: VPNStatus?
    let look: Look

    var body: some View {
        if let day = status?.lastDay() {
            line("No limit", "Paid until \(day)")
        } else if let status, status.free > 0 {
            VStack(spacing: 7) {
                line("Free this month", "\(sizeText(status.left)) of \(sizeText(status.free)) left")
                GeometryReader { room in
                    ZStack(alignment: .leading) {
                        Capsule().fill(look.veil.opacity(0.12))
                        Capsule().fill(LinearGradient(colors: [look.lamp, look.lampLight], startPoint: .leading, endPoint: .trailing))
                            .frame(width: status.left == 0 ? 0 : max(5, room.size.width * status.share))
                    }
                }
                .frame(height: 5)
            }
        } else {
            line("2 GB free every month", "")
        }
    }

    private func line(_ what: String, _ much: String) -> some View {
        HStack {
            Text(what).foregroundStyle(look.soft)
            Spacer()
            Text(much).monospacedDigit()
        }
        .font(.system(size: 12))
        .padding(.horizontal, 2)
        .accessibilityElement(children: .combine)
    }
}

private struct Places: View {
    @ObservedObject var vpn: VPN
    let look: Look
    /// nil: back.
    let pick: (Place?) -> Void
    @State private var search = ""
    @FocusState private var isTyping: Bool

    var body: some View {
        let found = vpn.places(for: search)
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 8) {
                Button { pick(nil) } label: {
                    Image(systemName: "chevron.left").font(.system(size: 13, weight: .semibold)).frame(width: 22, height: 22).contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .keyboardShortcut(.cancelAction)
                .accessibilityLabel("Back")
                Text("Where to?").font(.system(size: 16, weight: .bold).width(.expanded))
            }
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
