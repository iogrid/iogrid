// The pages of the window, for whoever is signed in.

import SwiftUI

enum Page: String, CaseIterable, Identifiable {
    case vpn, account

    var id: String { rawValue }

    var title: String {
        switch self {
        case .vpn: return "VPN"
        case .account: return "Account"
        }
    }

    /// Of SF Symbols.
    var picture: String {
        switch self {
        case .vpn: return "globe.europe.africa.fill"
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

    var body: some View {
        List(selection: Binding<Page?>(get: { router.page }, set: { if let page = $0 { router.page = page } })) {
            ForEach(Page.allCases) { page in Label(page.title, systemImage: page.picture).tag(page) }
        }
        .listStyle(.sidebar)
    }
}

struct PageView: View {
    @ObservedObject var router: Router
    let vpn: VPN
    let account: Account
    let ways: PanelWays
    var stands = false
    @Environment(\.colorScheme) private var scheme

    private var look: Look { .of(scheme) }

    var body: some View {
        Group {
            switch router.page {
            case .vpn: FirstPage(vpn: vpn, account: account, look: look, ways: ways, stands: stands)
            case .account: AccountPage(account: account, look: look)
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
    let look: Look
    let ways: PanelWays
    var stands = false
    @State private var isChoosing = false

    var body: some View {
        ZStack(alignment: .bottom) {
            GlobeGround(vpn: vpn, look: look, stands: stands, pick: go)
            VStack(spacing: 0) {
                Head(vpn: vpn, look: look, size: 30, stands: stands) { go(nil) }
                if let trouble = vpn.trouble ?? account.trouble {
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

    private var grid: some View {
        HStack(spacing: 12) {
            Image(systemName: "circle.hexagongrid.fill").font(.system(size: 20)).foregroundStyle(look.lamp).accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 1) {
                Text(account.grid.map { "\($0) GRID" } ?? "GRID").font(.system(size: 14, weight: .semibold)).monospacedDigit().lineLimit(1)
                Text(account.isGiftWaiting ? "More is on the way" : account.grid == nil ? " " : "left").font(.system(size: 12)).foregroundStyle(look.soft)
            }
            Spacer(minLength: 0)
        }
        .modifier(Card(look: look))
        .accessibilityElement(children: .combine)
    }
}

// MARK: - the account

struct AccountPage: View {
    @ObservedObject var account: Account
    let look: Look
    @State private var leaving: Account.Device?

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
                if !account.wrong.isEmpty { Text(account.wrong).foregroundStyle(look.trouble).frame(maxWidth: .infinity, alignment: .leading) }
            }
        }
        .formStyle(.grouped)
        .scrollContentBackground(.hidden)
        .disabled(account.isAsking)
        .confirmationDialog("Sign out “\(leaving?.name ?? "")”?", isPresented: Binding(get: { leaving != nil }, set: { if !$0 { leaving = nil } }), presenting: leaving) { device in
            Button("Sign out") {
                Task { if device.id == account.own { await account.signOut() } else { await account.signOut(device) } }
            }
        } message: { _ in
            Text("Its VPN goes off.")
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
