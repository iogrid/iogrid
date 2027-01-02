import CryptoKit
import Foundation

/// The keys of this iPhone for WireGuard.
struct Identity {
    let alone: Pair
    /// For the way through two computers, one for each: the first cannot tell the second whom it has, and the second
    /// cannot tell that it has had this phone without the first one between.
    let entry: Pair
    let exit: Pair

    struct Pair {
        let privateKey, publicKey: String
    }

    private static let places = ["io.iogrid.device.wg.privateKey", "io.iogrid.device.wg.entryPrivateKey", "io.iogrid.device.wg.exitPrivateKey"]

    @MainActor private static var known: Identity?

    @MainActor
    static func mine() throws -> Identity {
        if let known { return known }
        let pairs = try places.map(pair)
        let me = Identity(alone: pairs[0], entry: pairs[1], exit: pairs[2])
        known = me
        return me
    }

    /// New ones for whoever signs in: nothing then ties the account to the number of before.
    @MainActor
    static func renew() throws {
        known = nil
        for place in places {
            let key = Curve25519.KeyAgreement.PrivateKey().rawRepresentation.base64EncodedString()
            Keychain.keep(key, as: place)
            guard try Keychain.read(place) == key else { throw Problem.locked }
            UserDefaults.standard.removeObject(forKey: place)
        }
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

    // MARK: before the sign-in

    /// The 16 digits that stood for this iPhone until version 2.5. nil: it has never had any, and gets none any more.
    static func number() throws -> String? {
        let place = "iogrid.account.number"
        guard let number = try Keychain.read(place) else { return nil }
        // The first version of the app has locked it up while the iPhone is locked.
        Keychain.open(place)
        return number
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
