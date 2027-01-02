import SwiftUI

/// The one sign-in of the app, over the globe and in the wallet: an address, then the six digits that went to it.
struct SignIn: View {
    @State private var account = Account.shared
    @State private var code = ""
    @State private var isOnItsWay = false
    @FocusState private var isTyping: Bool

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            if account.wasSignedOut { Text(Problem.signedOut.title).font(.headline).foregroundStyle(Color.ink) }
            if let asked = account.asked { digits(to: asked.address) } else { address }
            if let trouble = account.trouble {
                Text(trouble).font(.footnote).foregroundStyle(Color.trouble).fixedSize(horizontal: false, vertical: true)
            }
        }
        .animation(.smooth, value: account.asked)
        .animation(.smooth, value: account.trouble)
        .sensoryFeedback(trigger: account.trouble) { (_: String?, now: String?) -> SensoryFeedback? in now == nil ? nil : .error }
    }

    // MARK: the address

    @ViewBuilder
    private var address: some View {
        TextField("Your e-mail address", text: $account.address)
            .textContentType(.emailAddress).keyboardType(.emailAddress).textInputAutocapitalization(.never).autocorrectionDisabled()
            .submitLabel(.continue).onSubmit(ask)
            .foregroundStyle(Color.ink).padding(.horizontal, 18).frame(minHeight: 56)
            .background(Color.veil.opacity(0.07), in: .rect(cornerRadius: 18))
            .overlay(RoundedRectangle(cornerRadius: 18).strokeBorder(Color.veil.opacity(0.12)))
            .accessibilityIdentifier("address")
        Button(action: ask) { if account.isBusy { ProgressView().tint(.onSun) } else { Text("Continue") } }
            .buttonStyle(MainButton()).disabled(account.isBusy || account.address.isEmpty)
            .accessibilityIdentifier("continue")
    }

    private func ask() {
        UIApplication.shared.sendAction(#selector(UIResponder.resignFirstResponder), to: nil, from: nil, for: nil)
        Task { await account.ask() }
    }

    // MARK: the digits

    @ViewBuilder
    private func digits(to address: String) -> some View {
        VStack(alignment: .leading, spacing: 3) {
            Text("The six digits from your mail").font(.headline).foregroundStyle(Color.ink)
            Text(verbatim: address).font(.subheadline).foregroundStyle(Color.soft).lineLimit(1).truncationMode(.middle)
        }
        .accessibilityElement(children: .combine)
        ZStack {
            // The keyboard offers the code of the mail by itself, because this field says what it is for.
            TextField("", text: $code).textContentType(.oneTimeCode).keyboardType(.numberPad).focused($isTyping)
                .foregroundStyle(.clear).tint(.clear).frame(minHeight: 56).accessibilityLabel("The six digits of the mail").accessibilityIdentifier("digits")
            HStack(spacing: 8) { ForEach(0..<6, id: \.self) { digit(at: $0) } }
                .allowsHitTesting(false).accessibilityHidden(true)
            if account.isBusy { ProgressView() }
        }
        .environment(\.layoutDirection, .leftToRight)
        .onAppear { isTyping = true }
        .onChange(of: code) { _, new in
            let digits = String(new.filter { ("0"..."9").contains($0) }.prefix(6))
            if digits != new { code = digits }
            guard digits.count == 6, !account.isBusy else { return }
            Task {
                await account.enter(digits)
                code = ""
            }
        }
        HStack {
            Button(isOnItsWay ? "It is on its way" : "Send again", action: again).disabled(isOnItsWay)
            Spacer()
            Button("Another address") { account.anotherAddress() }
        }
        .buttonStyle(.borderless).font(.subheadline.weight(.semibold)).tint(.sun).frame(minHeight: 44).disabled(account.isBusy)
    }

    private func again() {
        Task {
            await account.ask()
            guard account.trouble == nil else { return }
            isOnItsWay = true
            try? await Task.sleep(for: .seconds(20))
            isOnItsWay = false
        }
    }

    private func digit(at i: Int) -> some View {
        let isNext = i == code.count && isTyping
        return Text(i < code.count ? String(Array(code)[i]) : " ")
            .font(.title.weight(.semibold)).monospacedDigit().foregroundStyle(Color.ink).opacity(account.isBusy ? 0.3 : 1)
            .frame(maxWidth: .infinity, minHeight: 56)
            .background(Color.veil.opacity(0.07), in: .rect(cornerRadius: 14))
            .overlay(RoundedRectangle(cornerRadius: 14).strokeBorder(isNext ? Color.sun : Color.veil.opacity(0.12), lineWidth: isNext ? 2 : 1))
    }
}

/// The way out, under "Protection" and in the wallet.
struct SignOut: View {
    @State private var account = Account.shared

    var body: some View {
        if account.canSignOut {
            Section {
                Button("Sign out", role: .destructive) { Task { await account.signOut() } }.tint(.trouble).disabled(account.isBusy)
            } footer: {
                if let trouble = account.trouble { Text(trouble).foregroundStyle(Color.trouble) } else if let email = account.person?.email, !email.isEmpty {
                    Text("Signed in as \(email).")
                }
            }
        }
    }
}
