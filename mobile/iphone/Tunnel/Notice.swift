import UserNotifications
import WidgetKit

/// What the tunnel says outside of itself: the app sleeps while it runs.
enum Notice {
    private static let name = "io.iogrid.app.off"

    /// There is never more than one. Nothing comes where the person has not allowed it (App/VPN.swift asks).
    static func show(_ why: String) async {
        let words = UNMutableNotificationContent()
        (words.title, words.body) = (String(localized: "The VPN is off"), why)
        try? await UNUserNotificationCenter.current().add(UNNotificationRequest(identifier: name, content: words, trigger: nil))
    }

    static func remove() { UNUserNotificationCenter.current().removeDeliveredNotifications(withIdentifiers: [name]) }

    /// The widgets and the control look again.
    static func tellWidgets() {
        WidgetCenter.shared.reloadAllTimelines()
        ControlCenter.shared.reloadAllControls()
    }
}
