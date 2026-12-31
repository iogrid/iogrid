import CryptoKit
import Foundation

/// The second key of a connection (docs/adr/0025). WireGuard agrees on its keys with a kind of mathematics that a quantum
/// computer of the future opens, also for what somebody has recorded today. So the phone makes a new key of another kind
/// for each connection, ML-KEM-768, and sends the public half along. The computer at the other end closes a secret with
/// it, and WireGuard mixes that into its own. It can only add to what there is.
///
/// Apple's library has it from iOS 26 on. An older iPhone asks nothing and connects as before.
struct SecondKey {
    /// The public half, base64.
    let question: String
    private let open: (Data) throws -> SymmetricKey

    init?() {
        guard #available(iOS 26, macOS 26, *), let key = try? MLKEM768.PrivateKey() else { return nil }
        (question, open) = (key.publicKey.rawRepresentation.base64EncodedString(), key.decapsulate)
    }

    /// For the tests: the key that follows from these 64 bytes.
    @available(iOS 26, macOS 26, *)
    init(seed: Data) throws {
        let key = try MLKEM768.PrivateKey(seedRepresentation: seed, publicKey: nil)
        (question, open) = (key.publicKey.rawRepresentation.base64EncodedString(), key.decapsulate)
    }

    /// What WireGuard mixes in. The computer at the other end makes the same (second_key.rs), for these two ends alone.
    func key(from answer: String, theirs: Data, mine: Data) -> Data? {
        guard let answer = Data(base64Encoded: answer), let secret = try? open(answer) else { return nil }
        var mixed = SHA256()
        mixed.update(data: Data("ioGrid VPN, second key\n".utf8))
        secret.withUnsafeBytes { mixed.update(bufferPointer: $0) }
        mixed.update(data: theirs)
        mixed.update(data: mine)
        return Data(mixed.finalize())
    }
}
