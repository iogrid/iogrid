import CryptoKit
import Foundation
import Security

/// Who this iPhone is for our server: a number that it has made up itself. No name, no mail, no phone number.
struct Identity {
    /// 16 digits.
    let number: String
    /// Follows from the number, so whoever knows it can be the same customer on another device.
    let customer: String
    let privateKey: String
    let publicKey: String
    /// For the way through two computers, one for each: the first cannot tell the second whom it has, and the second
    /// cannot tell that it has had this phone without the first one between.
    let entry: Pair
    let exit: Pair

    struct Pair {
        let privateKey, publicKey: String
    }

    var shown: String { stride(from: 0, to: number.count, by: 4).map { String(number.dropFirst($0).prefix(4)) }.joined(separator: " ") }

    @MainActor private static var known: Identity?

    /// The one of this iPhone. The first version of the app has left its number and its key at the same places, so
    /// nobody becomes a new customer with this one. It fails while the phone is locked and the number is still kept as
    /// that version kept it: then nobody may make up a new one.
    @MainActor
    static func mine() throws -> Identity {
        if let known { return known }
        let number: String
        if let kept = try Keychain.read("iogrid.account.number") {
            number = kept
            Keychain.open("iogrid.account.number")
        } else {
            number = Self.number(from: (0..<8).map { _ in UInt8.random(in: .min ... .max) })
            Keychain.keep(number, as: "iogrid.account.number")
        }
        let alone = try pair(at: "io.iogrid.device.wg.privateKey")
        let me = Identity(
            number: number, customer: customer(of: number), privateKey: alone.privateKey, publicKey: alone.publicKey,
            entry: try pair(at: "io.iogrid.device.wg.entryPrivateKey"), exit: try pair(at: "io.iogrid.device.wg.exitPrivateKey"))
        known = me
        return me
    }

    private static func pair(at place: String) throws -> Pair {
        let key = try key(at: place)
        return Pair(privateKey: key.rawRepresentation.base64EncodedString(), publicKey: key.publicKey.rawRepresentation.base64EncodedString())
    }

    /// The key that lies there, or a new one. The first version of the app kept its key in the settings, and those go
    /// into a backup of the iPhone: from there it moves into the keychain.
    private static func key(at place: String) throws -> Curve25519.KeyAgreement.PrivateKey {
        let settings = UserDefaults.standard, inSettings = settings.string(forKey: place)
        let kept = try Keychain.read(place) ?? inSettings
        let old = kept.flatMap { Data(base64Encoded: $0) }.flatMap { try? Curve25519.KeyAgreement.PrivateKey(rawRepresentation: $0) }
        let key = old ?? Curve25519.KeyAgreement.PrivateKey()
        if old == nil || inSettings != nil {
            Keychain.keep(key.rawRepresentation.base64EncodedString(), as: place)
            settings.removeObject(forKey: place)
        }
        return key
    }

    static func number(from bytes: [UInt8]) -> String {
        let whole = bytes.reduce(UInt64(0)) { $0 << 8 | UInt64($1) }
        let digits = String(whole % 10_000_000_000_000_000)
        return String(repeating: "0", count: 16 - digits.count) + digits
    }

    /// As our server makes it from the number (billing-svc, deriveConsumerWorkspaceID): a UUID of version 5 (RFC 4122).
    static func customer(of number: String) -> String {
        let space = withUnsafeBytes(of: UUID(uuidString: "6F3B27AA-9B41-5F10-8D6E-1C2A90B4E8D3")!.uuid) { Data($0) }
        var b = Array(Insecure.SHA1.hash(data: space + Data(number.utf8)).prefix(16))
        b[6] = b[6] & 0x0F | 0x50
        b[8] = b[8] & 0x3F | 0x80
        let hex = b.map { String(format: "%02x", $0) }.joined()
        return [(0, 8), (8, 4), (12, 4), (16, 4), (20, 12)].map { String(hex.dropFirst($0.0).prefix($0.1)) }.joined(separator: "-")
    }
}

/// The keychain of the iPhone, never copied to iCloud.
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

    static func text(_ name: String) -> String? { (try? read(name)) ?? nil }

    /// Lets it be read behind the lock too, for the buttons on the Lock Screen.
    static func open(_ name: String) {
        let how: [CFString: Any] = [kSecAttrAccessible: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly]
        SecItemUpdate(query(name) as CFDictionary, how as CFDictionary)
    }

    /// What lay there stays until the new one is in its place: the app can end at any moment, and some of it is paid for.
    static func keep(_ text: String, as name: String) {
        let new: [CFString: Any] = [kSecValueData: Data(text.utf8), kSecAttrAccessible: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly]
        if SecItemUpdate(query(name) as CFDictionary, new as CFDictionary) == errSecItemNotFound {
            SecItemAdd(query(name).merging(new) { $1 } as CFDictionary, nil)
        }
    }

    static func remove(_ name: String) { SecItemDelete(query(name) as CFDictionary) }
}
