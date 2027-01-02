import Foundation
import NetworkExtension

/// The end of the tunnel, for everybody outside of it. The app sleeps then, and hears of nothing.
enum Ending {
    /// What the notification says. nil: somebody has switched it off, and knows it.
    static func words(_ reason: NEProviderStopReason) -> String? {
        switch reason {
        case .userInitiated, .configurationRemoved: nil
        case .superceded, .configurationDisabled: String(localized: "Another VPN is on now.")
        default: String(localized: "Open ioGrid to switch it on again.")
        }
    }

    /// The tunnel ends because of this. Who has not signed in goes on with a paid month alone, until it is over.
    static func words(_ why: Problem) -> String {
        why == .signInFirst ? String(localized: "Your paid month is over. Open ioGrid to go on.") : why.title
    }

    /// A widget that looks too early finds the tunnel still there, and says "Protected" until its next look.
    static func tell(while isUp: @Sendable () -> Bool, _ tell: @Sendable () -> Void) async {
        for _ in 0..<10 where isUp() { try? await Task.sleep(for: .milliseconds(100)) }
        tell()
        // The word goes to another program, and this one is about to end.
        try? await Task.sleep(for: .milliseconds(300))
    }
}
