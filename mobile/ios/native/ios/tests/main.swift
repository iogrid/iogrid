// Tests of the Swift parts that need nothing of the phone. scripts/test-swift.sh builds
// them together with this file and runs them on the Mac.

import Foundation
import Network

var failures = 0

func check(_ what: String, _ isTrue: Bool) {
  print(isTrue ? "ok    \(what)" : "FAIL  \(what)")
  if !isTrue { failures += 1 }
}

// ── WireGuard's counters ──────────────────────────────────────────────

let madeAt = Int(Date().timeIntervalSince1970) - 30
let runtime = """
  private_key=00
  listen_port=51820
  public_key=01
  last_handshake_time_sec=\(madeAt)
  last_handshake_time_nsec=0
  tx_bytes=96
  rx_bytes=1040
  """
let stats = StatsParser.parse(runtime, sessionID: "session")
check("what the phone sent is sent", stats?.bytesSent == 96)
check("what came back is received", stats?.bytesReceived == 1040)
check("the handshake's age is in seconds", (30...31).contains(stats?.handshakeAgeSeconds ?? -1))
check(
  "without a handshake there is no age",
  StatsParser.parse("last_handshake_time_sec=0\ntx_bytes=148", sessionID: "")?.handshakeAgeSeconds == -1)
check("nothing is no reading", StatsParser.parse("", sessionID: "") == nil)

// ── Connected only after a handshake (#701) ───────────────────────────

check("a handshake confirms the tunnel", StatsParser.handshakeConfirmed(runtime: runtime))
check(
  "sent bytes alone do not",
  !StatsParser.handshakeConfirmed(runtime: "last_handshake_time_sec=0\ntx_bytes=148"))
check("no answer of WireGuard does not", !StatsParser.handshakeConfirmed(runtime: nil))

// ── Which values a start counts with (#701, #789) ─────────────────────

let saved: [String: Any] = ["peerPublicKey": "old home", "clientPrivateKey": "old key"]
let given: [String: NSObject] = [
  "peerPublicKey": "new home" as NSString, "clientPrivateKey": "new key" as NSString,
]
func start(_ options: [String: NSObject]?, _ saved: [String: Any]?) -> [String?] {
  let values = StartValues.choose(options: options, saved: saved)
  return [values?["peerPublicKey"] as? String, values?["clientPrivateKey"] as? String]
}
check("another country: what the app hands over counts", start(given, saved) == ["new home", "new key"])
check("the first start of all", start(given, nil) == ["new home", "new key"])
check("switched on in the settings: the saved values", start(nil, saved) == ["old home", "old key"])
check("options of iOS itself are no values", start(["on": 1 as NSNumber], saved) == ["old home", "old key"])
check("nothing at all", start(nil, nil) == [nil, nil])

// ── The app's own question ────────────────────────────────────────────

final class Heard {
  var data: Data?
}

func sendsItsQuestion() throws -> Bool {
  let heard = Heard()
  let ready = DispatchSemaphore(value: 0)
  let arrived = DispatchSemaphore(value: 0)
  let server = try NWListener(using: .udp, on: .any)
  server.stateUpdateHandler = { state in
    if state == .ready { ready.signal() }
  }
  server.newConnectionHandler = { connection in
    connection.start(queue: .global())
    connection.receiveMessage { data, _, _, _ in
      heard.data = data
      arrived.signal()
    }
  }
  server.start(queue: .global())
  defer { server.cancel() }
  guard ready.wait(timeout: .now() + 10) == .success, let port = server.port else { return false }
  TunnelQuestion.ask(host: "127.0.0.1", port: port)
  return arrived.wait(timeout: .now() + 10) == .success && heard.data == Data(TunnelQuestion.message)
}
check("the question is sent", try sendsItsQuestion())
var question: [UInt8] = [6]
question += Array("iogrid".utf8)
question += [3]
question += Array("org".utf8)
question += [0, 0, 1, 0, 1]
check("it asks for the address of iogrid.org", Array(TunnelQuestion.message.dropFirst(12)) == question)

print(failures == 0 ? "all passed" : "\(failures) failed")
exit(failures == 0 ? 0 : 1)
