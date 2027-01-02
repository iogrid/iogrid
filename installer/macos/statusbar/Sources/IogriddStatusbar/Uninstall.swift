// "Uninstall ioGrid…": three steps in the window. What may stay is chosen, what goes is confirmed, and then it is done.

import SwiftUI

@MainActor
final class Removal: ObservableObject {
    enum Step { case choose, confirm, done }

    /// What can stay for the next installation.
    struct Item: Identifiable, Equatable {
        let id, name: String
        let bytes: Int64
    }

    @Published private(set) var step: Step
    /// nil: not known yet.
    @Published private(set) var items: [Item]?
    /// The person wants to keep some of it.
    @Published var isKeeping: Bool
    @Published var kept: Set<String>
    @Published private(set) var isWorking: Bool
    @Published private(set) var wrong: String
    /// What is done, but for this: only the person can take it away.
    @Published private(set) var rest = ""

    /// What goes each time: the app and its programs.
    private var always: Int64
    private var isLooking = false
    private let helper: Helper
    private let account: Account

    init(helper: Helper, account: Account, step: Step = .choose, items: [Item]? = nil, always: Int64 = 0, isKeeping: Bool = false, kept: Set<String> = [],
         isWorking: Bool = false, wrong: String = "") {
        (self.helper, self.account, self.always) = (helper, account, always)
        (self.step, self.items, self.isKeeping, self.kept) = (step, items, isKeeping, kept)
        (self.isWorking, self.wrong) = (isWorking, wrong)
    }

    /// Of the contract: the key of this Mac in the account. Whoever gets this Mac would work for that account.
    static let place = "settings"

    private var all: [Item] { items ?? [] }
    var stays: [Item] { isKeeping ? all.filter { kept.contains($0.id) } : [] }
    var goes: [Item] { all.filter { !stays.contains($0) } }
    var freed: Int64 { goes.reduce(always) { $0 + $1.bytes } }

    /// Until it is sure what is here, nothing can go: what nobody has seen would be lost.
    func look() async {
        guard items == nil, !isLooking else { return }
        (isLooking, wrong) = (true, "")
        defer { isLooking = false }
        guard case .said(let fields) = await helper.run(["parts", "sizes"]), let all = fields["kept_can"] as? [[String: Any]] else {
            wrong = account.isVPNOld ? Self.updateFirst : "That did not work. Try again."
            return
        }
        func bytes(_ of: Any?) -> Int64 { max(0, (of as? NSNumber)?.int64Value ?? 0) }
        let found = all.compactMap { one -> Item? in
            guard let id = one["id"] as? String, Helper.isPlain(id), !id.contains(","), let name = one["name"] as? String else { return nil }
            return Item(id: id, name: id == Self.place ? "This Mac’s place in your account" : name, bytes: bytes(one["bytes"]))
        }
        guard found.count == all.count else {
            wrong = "That did not work. Try again."
            return
        }
        always = bytes(fields["always_bytes"])
        items = found
        // All of it stays until the person says otherwise: one quick click must not cost a download of a day.
        (isKeeping, kept) = (!found.isEmpty, Set(found.map(\.id)))
        if found.isEmpty { step = .confirm }
    }

    /// Only the VPN of this version knows what can stay. One from before 0.1.25 stands beside this app until it is updated.
    private static let updateFirst = "Update the VPN first."
    var needsUpdate: Bool { wrong == Self.updateFirst }

    /// There is something to choose.
    var hasChoice: Bool { !all.isEmpty }

    func goOn() { if step == .choose, items != nil { step = .confirm } }

    func goBack() { if step == .confirm, hasChoice, !isWorking { (step, wrong) = (.choose, "") } }

    func remove() async {
        guard step == .confirm, !isWorking else { return }
        (isWorking, wrong) = (true, "")
        defer { isWorking = false }
        // "--forget" only after the person has seen what there is. Without a word it keeps what it finds after all.
        let more = !stays.isEmpty ? ["--keep", stays.map(\.id).sorted().joined(separator: ",")] : hasChoice ? ["--forget"] : []
        switch await helper.run(["parts", "remove"] + more, prompt: "ioGrid takes itself off this Mac.") {
        case .refused(Helper.cancelled, _): break
        case .refused("broken", ""): wrong = "That did not work, and ioGrid is still here. Try again."
        case .refused(let code, let words): wrong = Parts.words(code, words)
        case .said(let fields):
            rest = fields["words"] as? String ?? ""
            // The key of this Mac ends at our server too. Without the network it stays in the list of devices.
            await account.leave()
            step = .done
        }
    }
}

struct Wizard: View {
    @ObservedObject var removal: Removal
    let cancel: () -> Void
    let quit: () -> Void
    @Environment(\.colorScheme) private var scheme

    init(removal: Removal, cancel: @escaping () -> Void = {}, quit: @escaping () -> Void = {}) {
        (self.removal, self.cancel, self.quit) = (removal, cancel, quit)
    }

    private var look: Look { .of(scheme) }

    var body: some View {
        VStack(spacing: 0) {
            Group {
                switch removal.step {
                case .choose: choose
                case .confirm: confirm
                case .done: done
                }
            }
            .frame(width: 440)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            Divider()
            buttons.padding(.horizontal, 20).frame(height: 60)
        }
        .background(look.night.ignoresSafeArea())
        .foregroundStyle(look.ink)
        .tint(look.sun)
        .task { await removal.look() }
    }

    private func title(_ text: String) -> some View {
        Text(text).font(.system(size: 22, weight: .bold)).accessibilityAddTraits(.isHeader)
    }

    // MARK: the steps

    private var choose: some View {
        VStack(alignment: .leading, spacing: 20) {
            title("Uninstall ioGrid")
            if let items = removal.items {
                Picker("What goes", selection: $removal.isKeeping) {
                    Text("Remove everything for good").tag(false)
                    Text("Keep for the next time:").tag(true)
                }
                .pickerStyle(.radioGroup).labelsHidden()
                VStack(spacing: 10) {
                    ForEach(items) { item in
                        HStack {
                            Toggle(item.name, isOn: Binding(get: { removal.kept.contains(item.id) }, set: { isKept in
                                if isKept { removal.kept.insert(item.id) } else { removal.kept.remove(item.id) }
                            }))
                            Spacer()
                            Text(item.bytes > 0 ? sizeText(item.bytes) : "").foregroundStyle(look.soft).monospacedDigit()
                        }
                    }
                }
                .padding(.leading, 20)
                .disabled(!removal.isKeeping)
                .opacity(removal.isKeeping ? 1 : 0.45)
                if items.contains(where: { $0.id == Removal.place }) { Text("Giving this Mac away? Keep nothing.").font(.system(size: 12)).foregroundStyle(look.soft) }
            } else if removal.wrong.isEmpty {
                ProgressView().controlSize(.small)
            } else {
                Text(removal.wrong)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private var confirm: some View {
        VStack(alignment: .leading, spacing: 20) {
            title(removal.isWorking ? "Uninstalling ioGrid…" : "Uninstall ioGrid from this Mac?")
            VStack(alignment: .leading, spacing: 12) {
                line("Goes", (["ioGrid and its VPN"] + removal.goes.map(\.name)).joined(separator: "\n"))
                if !removal.stays.isEmpty { line("Stays", removal.stays.map(\.name).joined(separator: "\n")) }
                if removal.freed > 0 { line("Frees", sizeText(removal.freed)) }
            }
            // The place is always there, so nothing jumps.
            Group {
                if removal.isWorking { ProgressView().progressViewStyle(.linear).accessibilityLabel("Uninstalling") } else { Text(removal.wrong.isEmpty ? " " : removal.wrong).foregroundStyle(look.trouble) }
            }
            .frame(height: 20)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private func line(_ name: String, _ text: String) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 14) {
            Text(name).foregroundStyle(look.soft).frame(width: 46, alignment: .leading)
            Text(text).lineSpacing(4).fixedSize(horizontal: false, vertical: true)
        }
        .accessibilityElement(children: .combine)
    }

    private var done: some View {
        VStack(spacing: 14) {
            Image(systemName: "checkmark.circle.fill").font(.system(size: 52)).foregroundStyle(look.sun).accessibilityHidden(true)
            title("ioGrid is uninstalled")
            if !removal.stays.isEmpty { Text("Kept: \(removal.stays.map(\.name).joined(separator: ", "))").foregroundStyle(look.soft).multilineTextAlignment(.center) }
            if !removal.rest.isEmpty { Text(removal.rest).font(.system(size: 12)).foregroundStyle(look.soft).textSelection(.enabled).fixedSize(horizontal: false, vertical: true) }
        }
    }

    // MARK: the buttons

    @ViewBuilder private var buttons: some View {
        HStack(spacing: 10) {
            switch removal.step {
            case .choose:
                Spacer()
                Button("Cancel", action: cancel).keyboardShortcut(.cancelAction)
                if removal.needsUpdate {
                    Button("Update the VPN") { NSWorkspace.shared.open(URL(string: "https://iogrid.org/vpn")!) }.keyboardShortcut(.defaultAction)
                } else if removal.items == nil, !removal.wrong.isEmpty {
                    Button("Try again") { Task { await removal.look() } }.keyboardShortcut(.defaultAction)
                } else {
                    Button("Continue") { removal.goOn() }.keyboardShortcut(.defaultAction).disabled(removal.items == nil)
                }
            case .confirm:
                if removal.hasChoice { Button("Back") { removal.goBack() } }
                Spacer()
                Button("Cancel", action: cancel).keyboardShortcut(.cancelAction)
                // Nothing of this goes by the Return key alone.
                Button("Uninstall", role: .destructive) { Task { await removal.remove() } }
            case .done:
                Spacer()
                Button("Quit", action: quit).keyboardShortcut(.defaultAction)
            }
        }
        .controlSize(.large)
        .disabled(removal.isWorking)
    }
}
