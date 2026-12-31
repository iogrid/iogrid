import Foundation
import Network

/// What a website sees of somebody.
struct Seen: Equatable, Sendable {
    let address: String
    /// Two letters.
    let country: String
    /// Milliseconds to the first word of the answer and back.
    let delay: Int?

    static func look() async -> Seen? {
        let settings = URLSessionConfiguration.ephemeral
        settings.timeoutIntervalForRequest = 6
        async let delay = Delay.measure()
        // Whose name server the tunnel asks anyway, unless something is blocked.
        guard let (data, _) = try? await URLSession(configuration: settings).data(from: URL(string: "https://1.1.1.1/cdn-cgi/trace")!) else { return nil }
        return Seen(String(decoding: data, as: UTF8.self), delay: await delay)
    }

    init(address: String, country: String, delay: Int?) { (self.address, self.country, self.delay) = (address, country, delay) }

    init?(_ text: String, delay: Int?) {
        let lines = text.split(separator: "\n").reduce(into: [Substring: String]()) { all, line in
            let parts = line.split(separator: "=", maxSplits: 1)
            if parts.count == 2 { all[parts[0]] = String(parts[1]) }
        }
        guard let address = lines["ip"], let country = lines["loc"] else { return nil }
        self.init(address: address, country: country, delay: delay)
    }
}

/// How long a word takes to the internet and back.
enum Delay {
    static func measure() async -> Int? {
        let connection = NWConnection(host: "1.1.1.1", port: 443, using: .tcp)
        defer { connection.cancel() }
        let begun = ContinuousClock.now
        let took: Duration? = await withTaskGroup(of: Duration?.self) { group in
            group.addTask {
                await withCheckedContinuation { (done: CheckedContinuation<Duration?, Never>) in
                    connection.stateUpdateHandler = { state in
                        switch state {
                        case .ready:
                            connection.stateUpdateHandler = nil
                            done.resume(returning: ContinuousClock.now - begun)
                        case .failed, .cancelled:
                            connection.stateUpdateHandler = nil
                            done.resume(returning: nil)
                        default: break
                        }
                    }
                    // One word after the other: the answer is given once.
                    connection.start(queue: DispatchQueue(label: "delay"))
                }
            }
            group.addTask {
                try? await Task.sleep(for: .seconds(4))
                connection.cancel()
                return nil
            }
            let first = await group.next() ?? nil
            group.cancelAll()
            return first
        }
        return took.map { Int(($0 / .milliseconds(1)).rounded()) }
    }
}
