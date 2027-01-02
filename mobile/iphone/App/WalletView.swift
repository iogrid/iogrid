import SafariServices
import SwiftUI

/// GRID: what somebody has, where it came from, and how to buy more.
struct WalletView: View {
    @State private var wallet = Wallet.shared
    @State private var account = Account.shared
    @State private var isBuying = Pictures.scene == "buy"
    @State private var website: Website.Page?

    var body: some View {
        Panel(title: "Wallet") {
            if account.person == nil { door } else { inside }
        }
        .task(id: account.person?.id) { if !Pictures.isPlaying { await wallet.refresh() } }
        .sheet(isPresented: $isBuying) { BuyView().preferredColorScheme(.look).tint(.sun) }
        .sheet(item: $website) { Website(url: $0.url).ignoresSafeArea() }
        .animation(.smooth, value: account.person?.id)
        .sensoryFeedback(trigger: wallet.trouble) { (_: String?, now: String?) -> SensoryFeedback? in now == nil ? nil : .error }
        .sensoryFeedback(trigger: wallet.arrived) { (_: Amount?, now: Amount?) -> SensoryFeedback? in now == nil ? nil : .success }
    }

    // MARK: before

    @ViewBuilder
    private var door: some View {
        Section {
            Card {
                HStack(spacing: 10) {
                    Image(systemName: "circle.hexagongrid.fill")
                    Text("GRID")
                }
                .font(.display(28, relativeTo: .title)).accessibilityElement(children: .combine)
                Text("The token of ioGrid. You pay with it for what you use, and computers earn it for what they give.")
                    .font(.subheadline.weight(.medium)).opacity(0.8)
            }
        }
        Section { SignIn().padding(.vertical, 8) }
    }

    // MARK: after

    @ViewBuilder
    private var inside: some View {
        Section {
            Card {
                Label("GRID", systemImage: "circle.hexagongrid.fill").font(.headline)
                Text(wallet.balance?.available.text() ?? "0")
                    .font(.display(46)).monospacedDigit().lineLimit(1).minimumScaleFactor(0.4)
                    .contentTransition(.numericText())
                    .redacted(reason: wallet.balance == nil ? .placeholder : [])
                    .animation(.smooth, value: wallet.balance?.available)
                    .accessibilityLabel(Text("\(wallet.balance?.available.text() ?? "") GRID"))
                Button { isBuying = true } label: { Label("Buy with Ping", systemImage: "plus").frame(maxWidth: .infinity) }
                    .buttonStyle(.borderedProminent).buttonBorderShape(.capsule).tint(.night).foregroundStyle(Color.ink).controlSize(.large)
                    .disabled(wallet.shop?.sells != true || wallet.balance?.frozen == true)
            }
        } footer: {
            if let trouble = wallet.trouble { Text(trouble).foregroundStyle(Color.trouble) } else if let arrived = wallet.arrived {
                Label("\(arrived.text()) GRID have arrived", systemImage: "checkmark.circle.fill").foregroundStyle(Color.sun)
            } else if wallet.balance?.frozen == true {
                Text("Your GRID cannot be used right now. Write to us, and we tell you why.")
            } else if wallet.shop?.broken == true {
                Text("Ping does not answer right now. What you have paid is not lost.")
            }
        }
        if let lines = wallet.balance?.lines, !lines.isEmpty {
            Section("What happened") { ForEach(lines.prefix(30)) { Row(line: $0) } }
        } else if wallet.balance != nil {
            Section { Text("Nothing has happened here yet.").foregroundStyle(Color.soft) }
        }
        Section {
            Button { website = .earned } label: { Label("What my computers earn", systemImage: "desktopcomputer").labelStyle(Tinted()) }
        }
        SignOut()
    }
}

/// A plate in the light of the sun.
private struct Card<Content: View>: View {
    @ViewBuilder let content: Content

    var body: some View {
        VStack(alignment: .leading, spacing: 14) { content }
            .foregroundStyle(Color.onSun)
            .frame(maxWidth: .infinity, alignment: .leading).padding(20)
            .background(LinearGradient(colors: [.sunLight, .sun], startPoint: .topLeading, endPoint: .bottomTrailing))
            .listRowInsets(.init())
    }
}

private struct Row: View {
    let line: Balance.Line

    var body: some View {
        HStack(spacing: 14) {
            Image(systemName: line.icon).font(.subheadline.weight(.semibold)).foregroundStyle(line.amount.nano > 0 ? Color.sun : .soft)
                .frame(width: 34, height: 34).background(Color.veil.opacity(0.07), in: .circle)
            VStack(alignment: .leading, spacing: 2) {
                Text(line.title).foregroundStyle(Color.ink)
                if let date = line.date { Text(date, format: .relative(presentation: .named)).font(.footnote).foregroundStyle(Color.soft) }
            }
            Spacer()
            Text((line.amount.nano > 0 ? "+" : "") + line.amount.text())
                .monospacedDigit().fontWeight(.semibold).foregroundStyle(line.amount.nano > 0 ? Color.sun : .ink)
        }
        .accessibilityElement(children: .combine)
    }
}

// MARK: - Buying

/// How much, what it costs, and one button that leads to Ping.
struct BuyView: View {
    @State private var wallet = Wallet.shared
    @State private var units = 100
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        VStack(alignment: .leading, spacing: 22) {
            HStack {
                Text("Buy GRID").font(.display(28, relativeTo: .title))
                Spacer()
                Button("Close", systemImage: "xmark") { dismiss() }.labelStyle(.iconOnly).tint(.ink).frame(width: 44, height: 44).bead()
            }
            if let shop = wallet.shop {
                LazyVGrid(columns: [GridItem(), GridItem()], spacing: 12) {
                    ForEach(shop.amounts, id: \.self) { amount in choice(amount, shop.price(of: amount)) }
                }
                Button { Task { await wallet.buy(units) } } label: {
                    if wallet.isBusy { ProgressView().tint(.onSun) } else { Text("Pay \(shop.price(of: units)) with Ping") }
                }
                .buttonStyle(MainButton()).disabled(wallet.isBusy)
                Group {
                    if let trouble = wallet.trouble { Text(trouble).foregroundStyle(Color.trouble) } else if shop.test {
                        Text("A test: you are not charged.")
                    } else {
                        Text("You pay on the page of Ping. ioGrid never sees your card.")
                    }
                }
                .font(.footnote).foregroundStyle(Color.soft).frame(maxWidth: .infinity).multilineTextAlignment(.center)
            }
        }
        .padding(24)
        .frame(maxHeight: .infinity, alignment: .top)
        .presentationDetents([.medium, .large])
        .presentationBackground(.ultraThinMaterial)
        .sensoryFeedback(.selection, trigger: units)
        .sheet(item: $wallet.paying) { if let page = $0.pay_at { Website(url: page).ignoresSafeArea() } }
        .onChange(of: wallet.arrived) { _, now in if now != nil { dismiss() } }
        .onAppear { if let amounts = wallet.shop?.amounts, !amounts.contains(units), let first = amounts.last { units = first } }
    }

    private func choice(_ amount: Int, _ price: String) -> some View {
        let isChosen = amount == units
        return Button { units = amount } label: {
            VStack(alignment: .leading, spacing: 4) {
                Text(amount, format: .number).font(.title.weight(.bold)).monospacedDigit().foregroundStyle(isChosen ? Color.sun : .ink)
                Text(price).font(.subheadline).foregroundStyle(Color.soft)
            }
            .frame(maxWidth: .infinity, alignment: .leading).padding(16)
            .background(Color.veil.opacity(isChosen ? 0.12 : 0.05), in: .rect(cornerRadius: 20))
            .overlay(RoundedRectangle(cornerRadius: 20).strokeBorder(isChosen ? Color.sun : Color.veil.opacity(0.1), lineWidth: isChosen ? 2 : 1))
        }
        .buttonStyle(.plain)
        .accessibilityLabel("\(amount) GRID, \(price)")
        .accessibilityAddTraits(isChosen ? .isSelected : [])
    }
}

/// A page of the internet inside the app, with a sign-in that stays.
struct Website: UIViewControllerRepresentable {
    enum Page: String, Identifiable {
        case earned = "balance/earned"
        var id: String { rawValue }
        var url: URL { URL(string: "https://iogrid.org/" + rawValue)! }
    }

    let url: URL

    func makeUIViewController(context: Context) -> SFSafariViewController {
        let page = SFSafariViewController(url: url)
        page.preferredControlTintColor = UIColor(Color.sun)
        page.preferredBarTintColor = UIColor(Color.night)
        page.dismissButtonStyle = .close
        return page
    }

    func updateUIViewController(_: SFSafariViewController, context: Context) {}
}
