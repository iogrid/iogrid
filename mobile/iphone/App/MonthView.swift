import AVFoundation
import CoreImage.CIFilterBuiltins
import SwiftUI
import VisionKit

/// One month on several devices. This one has it: its code for the next one, and who is on it.
struct MonthCodeView: View {
    @State private var pass = Pass.shared
    @State private var isCopied = false
    @State private var isAsking = false
    @State private var chosen: Plan.Device?
    @State private var isRenewing = Pictures.scene == "month-new"
    @State private var trouble: String?
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        Panel(title: "Your month") {
            if let code = pass.code, let devices = pass.plan?.devices {
                Section {
                    VStack(spacing: 16) {
                        if let picture = Self.picture(of: code.scanned) {
                            Image(uiImage: picture).interpolation(.none).resizable().scaledToFit().frame(width: 200)
                                .padding(14).background(.white, in: .rect(cornerRadius: 20))
                                .accessibilityLabel("The code as a picture, for the camera of the other device")
                        }
                        Button { copy(code) } label: {
                            Text(isCopied ? String(localized: "Copied") : code.shown).font(.headline.monospaced()).foregroundStyle(Color.ink)
                                .lineLimit(1).minimumScaleFactor(0.5).frame(maxWidth: .infinity, minHeight: 44)
                        }
                        .speechSpellsOutCharacters()
                    }
                    .padding(.vertical, 8)
                } footer: { Text("On the other device open ioGrid, then the wallet, and choose “I have a month on another device”. Scan this code there, or type it.") }
                Section {
                    ForEach(devices) { one in
                        DeviceRow(device: one) {
                            // Alone on the month, this iPhone would leave it to nobody.
                            if devices.count > 1 { Button("Take off") { (chosen, isAsking) = (one, true) } }
                        }
                    }
                } header: { Text("\(devices.count) of 5 devices") } footer: {
                    if let trouble { Text(trouble).foregroundStyle(Color.trouble) } else {
                        Text("Show the code only to your own devices: whoever has it can use your month.")
                    }
                }
                Section { Button("New code") { isRenewing = true }.disabled(pass.isRenewing) } footer: {
                    if pass.isRenewing { Text("The next month that you pay has a new code. This month keeps the one above.") } else {
                        Text("Does somebody have your code who should not? Then the next month that you pay can have a new one.")
                    }
                }
            }
        }
        .confirmationDialog("Take this device off?", isPresented: $isAsking, titleVisibility: .visible, presenting: chosen) { one in
            Button("Take off", role: .destructive) { takeOff(one) }
        } message: { one in
            Text("\(one.name) \(one.mark): it then has its free 2 GB again. To bring it back, enter the code there.")
        }
        .confirmationDialog("A new code for the next month?", isPresented: $isRenewing, titleVisibility: .visible) {
            Button("New code") { do { try pass.renew() } catch { trouble = said(error) } }
        } message: { Text("Your other devices need it when that month begins. This month keeps its code.") }
        .onChange(of: pass.code) { _, now in if now == nil { dismiss() } }
        .animation(.smooth, value: pass.plan)
        .sensoryFeedback(.success, trigger: pass.plan?.devices?.count ?? 0) { $1 > $0 }
        // The next device shows up while one looks.
        .task {
            for _ in 0..<60 where !Pictures.isPlaying {
                try? await Task.sleep(for: .seconds(5))
                guard !Task.isCancelled else { return }
                await pass.refresh()
            }
        }
    }

    /// To type it on a Mac of the same person. Ten minutes later it is gone.
    private func copy(_ code: MonthCode) {
        UIPasteboard.general.setItems([[UIPasteboard.typeAutomatic: code.shown]], options: [.expirationDate: Date.now.addingTimeInterval(600)])
        isCopied = true
        Task {
            try? await Task.sleep(for: .seconds(2))
            isCopied = false
        }
    }

    private func takeOff(_ device: Plan.Device) {
        guard let code = pass.code else { return }
        Task {
            trouble = nil
            do { try await pass.takeOff(device, of: code) } catch { trouble = said(error) }
            await pass.refresh()
        }
    }

    private static func picture(of text: String) -> UIImage? {
        let filter = CIFilter.qrCodeGenerator()
        filter.message = Data(text.utf8)
        filter.correctionLevel = "M"
        return filter.outputImage.flatMap { CIContext().createCGImage($0, from: $0.extent) }.map { UIImage(cgImage: $0) }
    }
}

/// Another device has it: here somebody enters its code.
struct MonthEntryView: View {
    @State private var pass = Pass.shared
    /// A month was paid here with it, and this iPhone is not on that month.
    private let own: MonthCode?
    @State private var text: String
    @State private var isBusy = false
    @State private var isScanning = false
    @State private var trouble: String?
    /// Who is on the month, when there is no place for this one.
    @State private var full = Pictures.scene == "month-full" ? Pass.shared.plan?.devices ?? [] : []
    @Environment(\.dismiss) private var dismiss

    init(own: MonthCode? = nil) {
        self.own = own
        _text = State(initialValue: own?.shown ?? "")
    }

    var body: some View {
        Panel(title: "Your month") {
            Section {
                if DataScannerViewController.isSupported || Pictures.isPlaying {
                    Button(action: scan) { Label("Scan the code", systemImage: "qrcode.viewfinder").labelStyle(Tinted()) }
                }
                TextField("Or type it here", text: $text)
                    .font(.body.monospaced()).textInputAutocapitalization(.characters).autocorrectionDisabled().keyboardType(.asciiCapable)
                    .submitLabel(.done).onSubmit { enter() }
                Button { enter() } label: {
                    HStack { Text("Use the month here").fontWeight(.semibold); Spacer(); if isBusy { ProgressView() } }
                }
                .disabled(MonthCode(text) == nil || isBusy)
            } footer: {
                if let trouble { Text(trouble).foregroundStyle(Color.trouble) } else if own != nil {
                    Text("You keep this code, also when somebody takes this iPhone off the month.")
                } else {
                    Text("The device that has the month shows its code: open the wallet there, and choose “Use this month on another device”.")
                }
            }
            if !full.isEmpty {
                Section {
                    ForEach(full) { one in
                        DeviceRow(device: one) { Button("Take off") { enter(insteadOf: one) }.disabled(isBusy) }
                    }
                } header: { Text("Five devices use this month") } footer: { Text("Take one of them off, then this iPhone has its place. The other one then has its free 2 GB again.") }
            }
        }
        .animation(.smooth, value: full)
        .sensoryFeedback(trigger: trouble) { (_: String?, now: String?) -> SensoryFeedback? in now == nil ? nil : .error }
        .sheet(isPresented: $isScanning) {
            Scanner { code in
                isScanning = false
                text = code.shown
                enter()
            }
            .ignoresSafeArea()
        }
    }

    private func scan() {
        Task {
            guard await AVCaptureDevice.requestAccess(for: .video) else {
                trouble = String(localized: "ioGrid may not use the camera. Type the code, or allow the camera in Settings.")
                return
            }
            isScanning = true
        }
    }

    private func enter(insteadOf device: Plan.Device? = nil) {
        guard let code = MonthCode(text), !isBusy else { return }
        Task {
            (isBusy, trouble) = (true, nil)
            defer { isBusy = false }
            do {
                try await pass.enter(code, insteadOf: device)
                dismiss()
            } catch {
                full = (error as? Refusal)?.devices ?? []
                // The list says it.
                trouble = (error as? Refusal)?.code == "month_full" ? nil : said(error)
            }
        }
    }
}

private func said(_ error: Error) -> String {
    if let refusal = error as? Refusal { return refusal.words(at: .month) }
    return Problem(error) == .offline ? Problem.offline.title : String(localized: "ioGrid does not answer right now. Nothing is lost.")
}

/// A device on the month. The four letters tell two iPhones apart.
private struct DeviceRow<Act: View>: View {
    let device: Plan.Device
    @ViewBuilder let act: Act

    var body: some View {
        HStack(spacing: 14) {
            Image(systemName: device.icon).foregroundStyle(Color.sun).frame(width: 28)
            VStack(alignment: .leading, spacing: 2) {
                Text(verbatim: device.name).foregroundStyle(Color.ink)
                HStack(spacing: 6) {
                    Text(verbatim: device.mark).monospaced()
                    if device.this { Text("This iPhone") }
                }
                .font(.footnote).foregroundStyle(Color.soft)
            }
            .accessibilityElement(children: .combine)
            Spacer()
            act.font(.subheadline).buttonStyle(.borderless).tint(.trouble)
        }
    }
}

/// The camera, until it sees the code of a month.
private struct Scanner: UIViewControllerRepresentable {
    let found: (MonthCode) -> Void

    func makeCoordinator() -> Coordinator { Coordinator(found) }

    func makeUIViewController(context: Context) -> DataScannerViewController {
        let camera = DataScannerViewController(recognizedDataTypes: [.barcode(symbologies: [.qr])], isHighlightingEnabled: true)
        camera.delegate = context.coordinator
        return camera
    }

    func updateUIViewController(_ camera: DataScannerViewController, context: Context) { try? camera.startScanning() }

    static func dismantleUIViewController(_ camera: DataScannerViewController, coordinator: Coordinator) { camera.stopScanning() }

    @MainActor
    final class Coordinator: DataScannerViewControllerDelegate {
        private var found: ((MonthCode) -> Void)?

        init(_ found: @escaping (MonthCode) -> Void) { self.found = found }

        func dataScanner(_ dataScanner: DataScannerViewController, didAdd addedItems: [RecognizedItem], allItems: [RecognizedItem]) {
            for case .barcode(let seen) in addedItems {
                guard let code = MonthCode(seen.payloadStringValue) else { continue }
                found?(code)
                found = nil
                return
            }
        }
    }
}
