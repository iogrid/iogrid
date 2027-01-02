import Foundation
import Security

/// The keychain of the iPhone, never copied to iCloud. The app and the tunnel each have their own.
enum Keychain {
    private static func query(_ name: String) -> [CFString: Any] {
        // As the first version of the app wrote them.
        [kSecClass: kSecClassGenericPassword, kSecAttrService: "app:no-auth", kSecAttrAccount: Data(name.utf8), kSecAttrGeneric: Data(name.utf8)]
    }

    /// nil: there is none. An error: the iPhone does not give it now.
    static func read(_ name: String) throws -> String? {
        var found: CFTypeRef?
        let ask = query(name).merging([kSecReturnData: true, kSecMatchLimit: kSecMatchLimitOne]) { $1 }
        switch SecItemCopyMatching(ask as CFDictionary, &found) {
        case errSecSuccess: return (found as? Data).flatMap { String(data: $0, encoding: .utf8) }
        case errSecItemNotFound: return nil
        default: throw Problem.locked
        }
    }

    /// Lets it be read behind the lock too, for the buttons on the Lock Screen.
    static func open(_ name: String) {
        let how: [CFString: Any] = [kSecAttrAccessible: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly]
        SecItemUpdate(query(name) as CFDictionary, how as CFDictionary)
    }

    /// What lay there stays until the new one is in its place: the app can end at any moment.
    static func keep(_ text: String, as name: String) {
        let new: [CFString: Any] = [kSecValueData: Data(text.utf8), kSecAttrAccessible: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly]
        if SecItemUpdate(query(name) as CFDictionary, new as CFDictionary) == errSecItemNotFound {
            SecItemAdd(query(name).merging(new) { $1 } as CFDictionary, nil)
        }
    }

    static func remove(_ name: String) { SecItemDelete(query(name) as CFDictionary) }
}
