// The pages of the window. Without a sign-in there is its page, and "This Mac" as long as this Mac works for others.

import SwiftUI

enum Page: String, CaseIterable, Identifiable {
    case vpn, mac, account

    var id: String { rawValue }

    var title: String {
        switch self {
        case .vpn: return "VPN"
        case .mac: return "This Mac"
        case .account: return "Account"
        }
    }

    /// Of SF Symbols.
    var picture: String {
        switch self {
        case .vpn: return "globe.europe.africa.fill"
        case .mac: return "laptopcomputer"
        case .account: return "person.crop.circle"
        }
    }
}

/// Which page the window shows.
final class Router: ObservableObject {
    @Published var page = Page.vpn
}

struct Sidebar: View {
    @ObservedObject var router: Router
    @ObservedObject var parts: Parts
    var isIn = true

    var body: some View {
        List(selection: Binding<Page?>(get: { router.page }, set: { if let page = $0 { router.page = page } })) {
            if isIn {
                // A Mac that can do nothing else has no such page.
                ForEach(Page.allCases.filter { $0 != .mac || !parts.shown.isEmpty }) { page in Label(page.title, systemImage: page.picture).tag(page) }
            } else {
                Label("Sign in", systemImage: Page.account.picture).tag(Page.vpn)
                Label(Page.mac.title, systemImage: Page.mac.picture).tag(Page.mac)
            }
        }
        .listStyle(.sidebar)
        .modifier(UnderTitle())
    }
}

struct PageView: View {
    @ObservedObject var router: Router
    let vpn: VPN
    let account: Account
    let parts: Parts
    let ways: PanelWays
    var isIn = true
    var stands = false
    @Environment(\.colorScheme) private var scheme

    private var look: Look { .of(scheme) }

    var body: some View {
        Group {
            switch router.page {
            case .vpn where !isIn: SignIn(account: account)
            case .vpn: FirstPage(vpn: vpn, account: account, parts: parts, look: look, ways: ways, stands: stands)
            case .mac: MacPage(parts: parts, account: account, look: look, isIn: isIn)
            case .account: AccountPage(account: account, parts: parts, look: look)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(look.night.ignoresSafeArea())
        .foregroundStyle(look.ink)
        .tint(look.sun)
    }
}

// MARK: - the VPN

struct FirstPage: View {
    @ObservedObject var vpn: VPN
    @ObservedObject var account: Account
    @ObservedObject var parts: Parts
    let look: Look
    let ways: PanelWays
    var stands = false
    @State private var isChoosing = false

    var body: some View {
        ZStack(alignment: .bottom) {
            GlobeGround(vpn: vpn, look: look, stands: stands, pick: go)
            VStack(spacing: 0) {
                Head(vpn: vpn, look: look, size: 30, stands: stands) { go(nil) }
                if let trouble = vpn.trouble ?? account.trouble, !vpn.isUsedUp {
                    TroubleCard(trouble: trouble, look: look, signIn: trouble == VPNTrouble(VPNTrouble.signIn) ? ways.signIn : nil)
                        .padding(.top, 20)
                }
                HStack(spacing: 12) {
                    PlaceCard(vpn: vpn, look: look) { isChoosing = true }
                        .popover(isPresented: $isChoosing, arrowEdge: .top) {
                            Places(vpn: vpn, look: look, hasBack: false) { place in
                                isChoosing = false
                                if let place { go(place) }
                            }
                            .frame(width: 300).foregroundStyle(look.ink).tint(look.sun)
                        }
                    grid
                }
                .padding(.top, 20)
            }
            .frame(width: 420)
            .padding(.bottom, 30)
        }
        .ignoresSafeArea()
    }

    private func go(_ place: Place?) { Task { await account.go(to: place) } }

    /// Something that this Mac can do today brings GRID.
    private var canGetMore: Bool { account.isUsedUp && parts.shown.contains(where: \.isPaid) }

    @ViewBuilder private var grid: some View {
        if canGetMore {
            Button { ways.open(.mac) } label: { gridCard }.buttonStyle(.plain)
        } else {
            gridCard.accessibilityElement(children: .combine)
        }
    }

    private var gridCard: some View {
        HStack(spacing: 12) {
            Image(systemName: "circle.hexagongrid.fill").font(.system(size: 20)).foregroundStyle(look.lamp).accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 1) {
                Text(account.grid.map { "\($0) GRID" } ?? "GRID").font(.system(size: 14, weight: .semibold)).monospacedDigit().lineLimit(1)
                Text(account.isGiftWaiting ? "More is on the way" : canGetMore ? "Get more" : account.grid == nil ? " " : "left")
                    .font(.system(size: 12)).foregroundStyle(canGetMore ? look.sun : look.soft)
            }
            Spacer(minLength: 0)
            if canGetMore { Image(systemName: "chevron.right").font(.system(size: 11, weight: .semibold)).foregroundStyle(look.soft).accessibilityHidden(true) }
        }
        .modifier(Card(look: look))
    }
}

// MARK: - the account

struct AccountPage: View {
    @ObservedObject var account: Account
    let parts: Parts
    let look: Look
    @State private var leaving: Account.Device?
    /// Why this Mac is still signed in.
    @State private var stays = ""

    /// This Mac stands first, also when nobody can read the list.
    private var mine: Account.Device { account.devices.first { $0.id == account.own } ?? Account.Device(id: account.own, name: account.name) }
    private var others: [Account.Device] { account.devices.filter { $0.id != account.own } }

    var body: some View {
        Form {
            Section {
                HStack(spacing: 12) {
                    Image(systemName: "person.crop.circle.fill").font(.system(size: 32)).foregroundStyle(look.lamp).accessibilityHidden(true)
                    if case .signedIn(let email) = account.step { Text(email).font(.system(size: 15, weight: .semibold)).lineLimit(1).truncationMode(.middle).textSelection(.enabled) }
                }
                .padding(.vertical, 4)
            }
            Section {
                row(mine, "This Mac")
                ForEach(others) { row($0, VPNStatus.date($0.created_at).map { "Since \($0.formatted(.dateTime.day().month(.wide).locale(Locale(identifier: "en_GB"))))" } ?? "") }
            } header: {
                Text("Devices")
            } footer: {
                let wrong = stays.isEmpty ? account.wrong : stays
                if !wrong.isEmpty { Text(wrong).foregroundStyle(look.trouble).frame(maxWidth: .infinity, alignment: .leading) }
            }
        }
        .formStyle(.grouped)
        .scrollContentBackground(.hidden)
        .modifier(UnderTitle())
        .disabled(account.isAsking)
        .confirmationDialog("Sign out “\(leaving?.name ?? "")”?", isPresented: Binding(get: { leaving != nil }, set: { if !$0 { leaving = nil } }), presenting: leaving) { device in
            Button("Sign out") {
                Task {
                    guard device.id == account.own else { return await account.signOut(device) }
                    let isOff = await parts.switchAllOff()
                    stays = isOff ? "" : parts.isSharing ? "This Mac still shares. Try again." : "ioGrid does not answer. Try again in a minute."
                    if isOff { await account.signOut() }
                }
            }
        } message: { device in
            Text(device.id == account.own && parts.isSharing ? "Its VPN goes off, and it shares nothing any more." : "Its VPN goes off.")
        }
    }

    private func row(_ device: Account.Device, _ about: String) -> some View {
        HStack {
            VStack(alignment: .leading, spacing: 1) {
                Text(device.name).lineLimit(1)
                if !about.isEmpty { Text(about).font(.system(size: 11)).foregroundStyle(look.soft) }
            }
            Spacer()
            Button("Sign out") { leaving = device }.accessibilityLabel("Sign out \(device.name)")
        }
    }
}
