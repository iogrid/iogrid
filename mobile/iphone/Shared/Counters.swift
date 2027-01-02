import Foundation

/// WireGuard's own counters, out of the text in which it gives them.
struct Counters: Equatable {
    var received: UInt64 = 0
    var sent: UInt64 = 0
    /// When the other side last proved who it is. Never: nil.
    var handshake: Date?

    /// Of the way to a home, which gives them as numbers. The time is in seconds since 1970; 0 is never.
    init(received: UInt64, sent: UInt64, handshake: Double) {
        (self.received, self.sent) = (received, sent)
        self.handshake = handshake > 0 ? Date(timeIntervalSince1970: handshake) : nil
    }

    init(_ text: String) {
        for line in text.split(separator: "\n") {
            let parts = line.split(separator: "=", maxSplits: 1)
            guard parts.count == 2 else { continue }
            switch parts[0] {
            case "rx_bytes": received += UInt64(parts[1]) ?? 0
            case "tx_bytes": sent += UInt64(parts[1]) ?? 0
            case "last_handshake_time_sec":
                if let seconds = Double(parts[1]), seconds > 0 { handshake = Date(timeIntervalSince1970: seconds) }
            default: continue
            }
        }
    }
}

/// Watches whether answers still come back. A computer that somebody switches off takes the packets of a phone with it,
/// and WireGuard itself says nothing. While it is on it answers everything within ten seconds, if need be with an empty
/// word; only an empty word gets no answer.
struct Pulse {
    /// So long may a phone send without an answer.
    static let patience: TimeInterval = 20
    /// Bytes of an empty word.
    static let empty: UInt64 = 32
    /// Bytes of a first word. A computer that has lost the phone begins anew every five seconds: that is no answer.
    static let beginning: UInt64 = 148
    /// Nobody has looked for so long: the phone has slept, and what was before says nothing.
    static let nap: TimeInterval = 15

    private var last = Counters("")
    private var looked: Date?
    private var unanswered: Date?

    /// True as soon as another computer has to be found.
    mutating func isLost(_ now: Counters, at time: Date) -> Bool {
        defer { (last, looked) = (now, time) }
        let isAnswered = now.received < last.received || (now.received - last.received) % Self.beginning != 0
        if isAnswered || now.sent < last.sent { unanswered = nil }
        if let looked, time.timeIntervalSince(looked) > Self.nap {
            unanswered = nil
            return false
        }
        if !isAnswered, now.sent > last.sent + Self.empty, unanswered == nil { unanswered = time }
        guard let unanswered else { return false }
        return time.timeIntervalSince(unanswered) >= Self.patience
    }
}
