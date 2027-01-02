// The first thing in the window: an email, then the code that went to it.

import Cocoa
import SwiftUI

enum Icon {
    /// The icon of the iPhone app, with the margin and the corners that macOS gives an icon.
    static let image: NSImage = {
        guard let picture = NSImage(data: Data(PackageResources.mark_jpg)) else { return NSImage() }
        return NSImage(size: NSSize(width: 256, height: 256), flipped: false) { all in
            let inner = all.insetBy(dx: all.width * 0.1, dy: all.height * 0.1)
            NSBezierPath(roundedRect: inner, xRadius: inner.width * 0.225, yRadius: inner.height * 0.225).addClip()
            picture.draw(in: inner)
            return true
        }
    }()
}

struct SignIn: View {
    @ObservedObject var account: Account
    @State private var email: String
    @State private var code: String
    @State private var isSent = false
    @FocusState private var isTyping: Bool
    @Environment(\.colorScheme) private var scheme

    init(account: Account, email: String = "", code: String = "") {
        self.account = account
        (_email, _code) = (State(initialValue: email), State(initialValue: code))
    }

    private var look: Look { .of(scheme) }

    var body: some View {
        VStack(spacing: 0) {
            Image(nsImage: Icon.image).resizable().frame(width: 116, height: 116).accessibilityHidden(true)
            Group {
                if case .code(let address) = account.step { enterCode(address) } else { enterEmail }
            }
            // The mark stays where it is from one step to the next.
            .frame(height: 230, alignment: .top)
        }
        .frame(width: 300)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background {
            ZStack {
                look.night
                RadialGradient(colors: [look.dusk.opacity(0.7), look.dusk.opacity(0)], center: UnitPoint(x: 0.5, y: 0.05), startRadius: 0, endRadius: 460)
            }
            .ignoresSafeArea()
        }
        .foregroundStyle(look.ink)
        .tint(look.sun)
        .onAppear { isTyping = true }
        .onChange(of: account.step) { _ in
            code = ""
            isTyping = true
        }
        // A field that was off for a moment has lost the keyboard.
        .onChange(of: account.isAsking) { isAsking in
            guard !isAsking else { return }
            if !account.wrong.isEmpty { code = "" }
            DispatchQueue.main.async { isTyping = true }
        }
    }

    private func title(_ text: String) -> some View {
        Text(text).font(.system(size: 26, weight: .bold).width(.expanded)).accessibilityAddTraits(.isHeader)
    }

    /// The one line below a field, or that something is under way.
    private var said: some View {
        ZStack {
            if account.isAsking { ProgressView().controlSize(.small) }
            else if !account.wrong.isEmpty { Text(account.wrong).foregroundStyle(look.trouble) }
            else if account.wasOn, account.step == .address { Text("The VPN is off. Sign in to switch it on.") }
        }
        .font(.system(size: 12)).multilineTextAlignment(.center)
        .frame(height: 34)
    }

    // MARK: the email

    private var enterEmail: some View {
        VStack(spacing: 0) {
            title("Sign in").padding(.top, 12).padding(.bottom, 24)
            TextField("Email", text: $email)
                .textFieldStyle(.plain).textContentType(.username).autocorrectionDisabled()
                .focused($isTyping).onSubmit(send)
                .font(.system(size: 14))
                .padding(.horizontal, 12).frame(height: 38)
                .background(look.veil.opacity(0.08), in: RoundedRectangle(cornerRadius: 10))
                .overlay(RoundedRectangle(cornerRadius: 10).strokeBorder(account.wrong.isEmpty ? look.veil.opacity(0.16) : look.trouble.opacity(0.7)))
                .disabled(account.isAsking)
            Button("Continue", action: send).buttonStyle(BigButton(look: look))
                .disabled(email.isEmpty || account.isAsking)
                .padding(.top, 10)
            // Further ways to sign in come here.
            said
        }
    }

    private func send() {
        let email = email
        Task { await account.askForCode(email) }
    }

    // MARK: the code

    private func enterCode(_ address: String) -> some View {
        VStack(spacing: 0) {
            title("Enter the code").padding(.top, 12)
            Text(address).font(.system(size: 13)).foregroundStyle(look.soft).lineLimit(1).truncationMode(.middle).padding(.top, 4).padding(.bottom, 18)
            CodeField(code: $code, isTyping: $isTyping, isWrong: !account.wrong.isEmpty, look: look)
                .disabled(account.isAsking)
                .onChange(of: code) { typed in
                    let digits = String(typed.filter { ("0"..."9").contains($0) }.prefix(6))
                    guard digits == typed else { return code = digits }
                    if digits.count == 6 { Task { await account.useCode(digits) } }
                }
            said
            HStack(spacing: 18) {
                Button(isSent ? "Sent" : "Send again") { sendAgain(address) }.disabled(isSent || account.isAsking)
                Button("Change address") { account.changeAddress() }.disabled(account.isAsking)
            }
            .buttonStyle(.plain).font(.system(size: 12)).foregroundStyle(look.sun)
        }
    }

    private func sendAgain(_ address: String) {
        Task {
            await account.askForCode(address)
            guard account.wrong.isEmpty else { return }
            isSent = true
            try? await Task.sleep(nanoseconds: 20_000_000_000)
            isSent = false
        }
    }
}

/// Six boxes, and one real field over them: so paste, the keyboard and VoiceOver work as in every field.
private struct CodeField: View {
    @Binding var code: String
    var isTyping: FocusState<Bool>.Binding
    let isWrong: Bool
    let look: Look

    var body: some View {
        let digits = Array(code)
        HStack(spacing: 8) {
            ForEach(0..<6, id: \.self) { i in
                let isNext = isTyping.wrappedValue && i == min(digits.count, 5)
                Text(i < digits.count ? String(digits[i]) : " ")
                    .font(.system(size: 22, weight: .semibold).monospacedDigit())
                    .frame(width: 42, height: 50)
                    .background(look.veil.opacity(0.08), in: RoundedRectangle(cornerRadius: 10))
                    .overlay(RoundedRectangle(cornerRadius: 10)
                        .strokeBorder(isWrong ? look.trouble.opacity(0.7) : isNext ? look.sun : look.veil.opacity(0.16), lineWidth: isNext && !isWrong ? 2 : 1))
            }
        }
        .accessibilityHidden(true)
        .overlay {
            // Not to be seen, but there for a click.
            TextField("The code, six digits", text: $code)
                .textFieldStyle(.plain).textContentType(.oneTimeCode).autocorrectionDisabled()
                .font(.system(size: 30)).focused(isTyping)
                .frame(maxHeight: .infinity)
                .opacity(0.011)
        }
    }
}
