// The app's own question through the tunnel (src/lib/tunnel-watch.ts says when and why).
// A file of its own that needs nothing of the phone, so scripts/test-swift.sh can run it.

import Foundation
import Network

enum TunnelQuestion {
  /// A DNS message (RFC 1035) that asks for the address of iogrid.org.
  static let message: [UInt8] = [
    0x10, 0x9D, 0x01, 0x00, 0, 1, 0, 0, 0, 0, 0, 0,  // header: one question
    6, 0x69, 0x6F, 0x67, 0x72, 0x69, 0x64, 3, 0x6F, 0x72, 0x67, 0,  // iogrid.org
    0, 1, 0, 1,  // an IPv4 address
  ]

  /// Sends it to the name server the tunnel uses, as every app on the phone does before
  /// anything else.
  static func ask(host: NWEndpoint.Host = "1.1.1.1", port: NWEndpoint.Port = 53) {
    let connection = NWConnection(host: host, port: port, using: .udp)
    connection.start(queue: .global())
    connection.send(content: Data(message), completion: .contentProcessed { _ in })
    DispatchQueue.global().asyncAfter(deadline: .now() + 5) { connection.cancel() }
  }
}
