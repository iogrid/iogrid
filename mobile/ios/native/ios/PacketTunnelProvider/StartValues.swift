// Which values does a start of the tunnel count with? A file of its own that needs nothing of
// the phone, so scripts/test-swift.sh can run it.

import Foundation

enum StartValues {
    /// What the app handed over with this start, and only without that what iOS has saved: a
    /// person can also switch the VPN on in the settings of the iPhone, and then nobody hands
    /// anything over. The saved values may be those of an older start (#701, #789).
    static func choose(options: [String: NSObject]?, saved: [String: Any]?) -> [String: Any]? {
        guard let options = options, options["peerPublicKey"] != nil else { return saved }
        return options
    }
}
