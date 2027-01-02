// "This Mac": what it can do besides the VPN, a row with a switch each.

import SwiftUI

struct MacPage: View {
    @ObservedObject var parts: Parts
    let account: Account
    let look: Look
    var isIn = true

    var body: some View {
        Form {
            Section { ForEach(parts.shown) { PartRow(part: $0, parts: parts, account: account, look: look, isIn: isIn) } }
        }
        .formStyle(.grouped)
        .scrollContentBackground(.hidden)
        .modifier(UnderTitle())
        .sheet(item: $parts.asked) { part in
            Agreement(part: part, reads: parts.reads(part), isFirst: !parts.hasWhole, size: size(part), look: look, no: { parts.asked = nil },
                      yes: { Task { await parts.switchOn(part, for: account) } })
        }
        .task {
            while !Task.isCancelled {
                await parts.look()
                try? await Task.sleep(nanoseconds: parts.isWorking ? 1_000_000_000 : 4_000_000_000)
            }
        }
    }

    private func size(_ part: Part) -> String {
        let download = parts.download(for: part)
        let texts = [download > 0 ? "\(sizeText(download)) to download" : "", part.disk > 0 && !part.isThere ? "\(sizeText(part.disk)) on this Mac" : ""]
        return texts.filter { !$0.isEmpty }.joined(separator: ", ")
    }
}

/// The sign of a part, as the System Settings have them.
struct PartSign: View {
    let part: Part
    let look: Look
    var size = 30.0

    var body: some View {
        Image(systemName: part.picture)
            .font(.system(size: size * 0.5, weight: .medium)).foregroundStyle(.white)
            .frame(width: size, height: size)
            .background(LinearGradient(colors: [Color(hex: 0x3D9BF0), Color(hex: 0x1B5FC4)], startPoint: .top, endPoint: .bottom), in: RoundedRectangle(cornerRadius: size * 0.24))
            .accessibilityHidden(true)
    }
}

private struct PartRow: View {
    let part: Part
    @ObservedObject var parts: Parts
    let account: Account
    let look: Look
    let isIn: Bool

    private var isBusy: Bool { parts.busy == part.id }

    var body: some View {
        let isOn = part.isOn || isBusy
        return HStack(spacing: 12) {
            PartSign(part: part, look: look)
            VStack(alignment: .leading, spacing: 2) {
                Text(part.name)
                if let work = parts.progress(of: part) {
                    ProgressView(value: work.share) { EmptyView() }.progressViewStyle(.linear).accessibilityLabel("Progress")
                    line(work.words, look.soft).monospacedDigit()
                } else if let why = parts.refused[part.id] {
                    line(why, look.trouble)
                } else {
                    line(part.isOn && !part.words.isEmpty ? part.words : !part.isOn && !part.cannot.isEmpty ? part.cannot : part.about, part.isBroken ? look.trouble : look.soft)
                }
            }
            Spacer(minLength: 12)
            Toggle(part.name, isOn: Binding(get: { isOn }, set: { turn($0) })).labelsHidden().toggleStyle(.switch)
                .disabled(!parts.canTurn(part, isIn: isIn))
        }
        .padding(.vertical, 5)
    }

    private func line(_ text: String, _ color: Color) -> some View {
        Text(text).font(.system(size: 11)).foregroundStyle(color).fixedSize(horizontal: false, vertical: true)
    }

    private func turn(_ isOn: Bool) {
        if isOn { parts.ask(part, for: account) } else { Task { await parts.switchOff(part) } }
    }
}

/// What it means, before it goes on.
struct Agreement: View {
    let part: Part
    let reads: [String]
    /// ioGrid comes to this Mac with it.
    var isFirst = false
    let size: String
    let look: Look
    let no: () -> Void
    let yes: () -> Void

    /// More than fits in without scrolling.
    private var isLong: Bool { reads.reduce(0) { $0 + 60 + $1.count } > 900 }

    var body: some View {
        VStack(alignment: .leading, spacing: 18) {
            HStack(spacing: 12) {
                PartSign(part: part, look: look, size: 40)
                VStack(alignment: .leading, spacing: 2) {
                    Text(part.name).font(.system(size: 17, weight: .bold)).accessibilityAddTraits(.isHeader)
                    if !size.isEmpty { Text(size).foregroundStyle(look.soft) }
                }
            }
            if isLong { ScrollView { sentences.padding(.trailing, 12) }.frame(height: 290) } else if !reads.isEmpty { sentences }
            HStack {
                if isFirst { Link("Terms", destination: URL(string: "https://iogrid.org/terms#owners")!) }
                Spacer()
                Button("Cancel", action: no).keyboardShortcut(.cancelAction)
                Button(part.means.isEmpty ? "Continue" : "Agree and switch on", action: yes).keyboardShortcut(.defaultAction)
            }
        }
        .padding(22)
        .frame(width: 460)
        .background(look.night)
        .foregroundStyle(look.ink)
        .tint(look.sun)
    }

    private var sentences: some View {
        VStack(alignment: .leading, spacing: 9) {
            ForEach(reads, id: \.self) { sentence in
                HStack(alignment: .firstTextBaseline, spacing: 9) {
                    Circle().fill(look.lamp).frame(width: 5, height: 5).offset(y: -2)
                    Text(sentence).fixedSize(horizontal: false, vertical: true)
                }
                .accessibilityElement(children: .combine)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}
