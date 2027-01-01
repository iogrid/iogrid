import SafariServices
import SwiftUI

/// GRID: what somebody has, where it came from, and how to buy more. Only this page asks who somebody is.
struct WalletView: View {
    @State private var wallet = Wallet.shared
    @State private var pass = Pass.shared
    @State private var isBuying = Pictures.scene == "buy"
    @State private var isAsking = Pictures.scene == "month-ask"
    @State private var isShowing = ["month-code", "month-one", "month-new"].contains(Pictures.scene)
    @State private var isEntering = ["month-enter", "month-full"].contains(Pictures.scene)
    @State private var isReturning = Pictures.scene == "month-return"
    @State private var website: Website.Page?

    var body: some View {
        Panel(title: "Wallet") {
            if wallet.email == nil { door } else { inside }
        }
        .task {
            guard !Pictures.isPlaying else { return }
            await pass.refresh()
            await wallet.refresh()
        }
        .sheet(isPresented: $isBuying) { BuyView().preferredColorScheme(.look).tint(.sun) }
        .sheet(isPresented: $isShowing) { MonthCodeView().preferredColorScheme(.look).tint(.sun) }
        .sheet(isPresented: $isEntering) { MonthEntryView().preferredColorScheme(.look).tint(.sun) }
        .sheet(isPresented: $isReturning) { MonthEntryView(own: pass.own).preferredColorScheme(.look).tint(.sun) }
        .sheet(item: $website) { Website(url: $0.url).ignoresSafeArea() }
        .animation(.smooth, value: wallet.email)
        .animation(.smooth, value: wallet.asked)
        .animation(.smooth, value: pass.plan)
        .sensoryFeedback(trigger: wallet.trouble) { (_: String?, now: String?) -> SensoryFeedback? in now == nil ? nil : .error }
        .sensoryFeedback(trigger: pass.plan?.paid_until) { (_: String?, now: String?) -> SensoryFeedback? in now == nil ? nil : .success }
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
        if wallet.isByWebsite {
            Section { Button("Open my balance") { website = .balance } } footer: { Text("Sign in once with your e-mail address.") }
        } else if let address = wallet.asked {
            CodeEntry(address: address)
        } else {
            AddressEntry()
        }
        if wallet.asked == nil {
            Section("When you are signed in") {
                Label("Buy GRID with Ping, by card", systemImage: "creditcard").labelStyle(Tinted())
                Label("See what you have and what you paid", systemImage: "list.bullet").labelStyle(Tinted())
            }
        }
        vpn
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
        vpn
        if let lines = wallet.balance?.lines, !lines.isEmpty {
            Section("What happened") { ForEach(lines.prefix(30)) { Row(line: $0) } }
        } else if wallet.balance != nil {
            Section { Text("Nothing has happened here yet.").foregroundStyle(Color.soft) }
        }
        Section {
            Button { website = .earned } label: { Label("What my computers earn", systemImage: "desktopcomputer").labelStyle(Tinted()) }
        }
        Section {
            Button("Sign out", role: .destructive) { wallet.signOut() }.tint(.trouble)
        } footer: { Text("Signed in as \(wallet.email ?? "").") }
    }
}

/// What the VPN of this iPhone has left, and the month without a limit.
extension WalletView {
    @ViewBuilder
    private var vpn: some View {
        if let plan = pass.plan {
            Section {
                if let stop = plan.stopped {
                    VStack(alignment: .leading, spacing: 3) {
                        Text(Problem.stopped.title).fontWeight(.semibold).foregroundStyle(Color.ink)
                        Text(verbatim: stop.reason).font(.footnote).foregroundStyle(Color.ink)
                        Text(Problem.stopped.advice).font(.footnote).foregroundStyle(Color.soft)
                    }
                    .accessibilityElement(children: .combine)
                }
                if let day = plan.lastDay {
                    HStack(spacing: 14) {
                        Image(systemName: "infinity").font(.title3.weight(.bold)).foregroundStyle(Color.sun).frame(width: 34)
                        VStack(alignment: .leading, spacing: 2) {
                            Text("No limit").fontWeight(.semibold).foregroundStyle(Color.ink)
                            Text("Until \(day)").font(.footnote).foregroundStyle(Color.soft)
                        }
                    }
                    .accessibilityElement(children: .combine)
                } else {
                    VStack(alignment: .leading, spacing: 10) {
                        HStack {
                            Text("Free this month").foregroundStyle(Color.ink)
                            Spacer()
                            Text("\(sizeText(plan.left)) of \(sizeText(plan.free_bytes)) left").font(.subheadline).monospacedDigit().foregroundStyle(Color.soft).multilineTextAlignment(.trailing)
                        }
                        ProgressView(value: plan.share).tint(plan.share < 0.1 ? Color.trouble : .sun).accessibilityHidden(true)
                    }
                    .padding(.vertical, 4)
                }
                if pass.code != nil {
                    Button { isShowing = true } label: { Label("Use this month on another device", systemImage: "qrcode").labelStyle(Tinted()) }
                } else if plan.stopped == nil {
                    Button { isEntering = true } label: { Label("I have a month on another device", systemImage: "qrcode.viewfinder").labelStyle(Tinted()) }
                }
                if pass.own != nil, plan.stopped == nil {
                    Button { isReturning = true } label: { Label("Your own code", systemImage: "key.fill").labelStyle(Tinted()) }
                }
                // Nobody pays for a month that he cannot use.
                if plan.stopped == nil, let price = wallet.shop?.vpn_month {
                    Button { isAsking = true } label: {
                        HStack {
                            Text(offer(plan)).fontWeight(.semibold)
                            Spacer()
                            if wallet.isBusy { ProgressView() } else { Text("\(price.text()) GRID").monospacedDigit() }
                        }
                    }
                    .disabled(wallet.isBusy || wallet.balance == nil || wallet.balance?.frozen == true)
                    .confirmationDialog(offer(plan), isPresented: $isAsking, titleVisibility: .visible) {
                        if isEnough(price) {
                            Button("Pay \(price.text()) GRID") { Task { await wallet.buyMonth() } }
                        } else {
                            Button("Buy with Ping") { isBuying = true }
                        }
                    } message: {
                        if isEnough(price) {
                            Text("30 days, as much as you like, on up to five devices. It does not renew by itself.")
                        } else {
                            Text("It costs \(price.text()) GRID, and you have \(wallet.balance?.available.text() ?? "0").")
                        }
                    }
                }
            } header: { Text("VPN") } footer: {
                if pass.isTakenOff {
                    Text(Refusal(status: 409, code: "taken_off").words(at: .month)).foregroundStyle(Color.trouble)
                } else if pass.isAlone {
                    Text("This month is for this iPhone alone. The next one is for up to five devices.")
                } else if wallet.shop?.vpn_month != nil { Text("Your payment and your VPN are kept apart.") } else if plan.until == nil {
                    Text("They begin anew on the first of the month.")
                }
            }
        }
    }

    private func offer(_ plan: Plan) -> LocalizedStringKey { plan.until == nil ? "A month without a limit" : "One more month" }

    private func isEnough(_ price: Amount) -> Bool { wallet.balance.map { $0.available >= price } ?? false }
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

// MARK: - The door

private struct AddressEntry: View {
    @State private var wallet = Wallet.shared
    @State private var address = ""
    @FocusState private var isTyping: Bool

    var body: some View {
        Section {
            TextField("Your e-mail address", text: $address)
                .textContentType(.emailAddress).keyboardType(.emailAddress).textInputAutocapitalization(.never).autocorrectionDisabled()
                .submitLabel(.continue).focused($isTyping).onSubmit(ask)
            Button(action: ask) {
                HStack { Text("Send me a code").fontWeight(.semibold); Spacer(); if wallet.isBusy { ProgressView() } }
            }
            .disabled(!address.contains("@") || wallet.isBusy)
        } header: { Text("Sign in") } footer: {
            if let trouble = wallet.trouble { Text(trouble).foregroundStyle(Color.trouble) } else {
                Text("No password. The VPN works without this: only your GRID needs to know whose it is.")
            }
        }
    }

    private func ask() {
        isTyping = false
        Task { await wallet.ask(for: address.trimmingCharacters(in: .whitespaces)) }
    }
}

private struct CodeEntry: View {
    let address: String
    @State private var wallet = Wallet.shared
    @State private var code = ""
    @FocusState private var isTyping: Bool

    var body: some View {
        Section {
            ZStack {
                // The keyboard offers the code of the mail by itself, because this field says what it is for.
                TextField("", text: $code).textContentType(.oneTimeCode).keyboardType(.numberPad).focused($isTyping)
                    .foregroundStyle(.clear).tint(.clear).accessibilityLabel("The six digits of the mail")
                HStack(spacing: 8) { ForEach(0..<6, id: \.self) { digit(at: $0) } }
                    .allowsHitTesting(false).accessibilityHidden(true)
            }
            .padding(.vertical, 6)
            .onChange(of: code) { _, new in
                let digits = String(new.filter(\.isASCII).filter(\.isNumber).prefix(6))
                if digits != new { code = digits }
                guard digits.count == 6, !wallet.isBusy else { return }
                Task {
                    await wallet.signIn(with: digits)
                    code = ""
                }
            }
            Button("Another address") { wallet.anotherAddress() }
        } header: { Text("The six digits from your mail") } footer: {
            if let trouble = wallet.trouble { Text(trouble).foregroundStyle(Color.trouble) } else {
                Text("If \(address) is invited, a code is on its way. It is good for ten minutes.")
            }
        }
        .onAppear { isTyping = true }
    }

    private func digit(at i: Int) -> some View {
        Text(i < code.count ? String(Array(code)[i]) : " ")
            .font(.title.weight(.semibold)).monospacedDigit().foregroundStyle(Color.ink)
            .frame(maxWidth: .infinity, minHeight: 56)
            .background(Color.veil.opacity(0.07), in: .rect(cornerRadius: 14))
            .overlay(RoundedRectangle(cornerRadius: 14).strokeBorder(i == code.count && isTyping ? Color.sun : Color.veil.opacity(0.12), lineWidth: i == code.count && isTyping ? 2 : 1))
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
        case balance = "balance", earned = "balance/earned"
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
