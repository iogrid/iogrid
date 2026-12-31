import Foundation
import Network

/// Our server by its address instead of its name. When the computer at the other end of the tunnel goes away, the name
/// servers of the iPhone lie behind it, and a name may not be found any more.
enum Direct {
    /// What the name stands for now. Waits for the network, so not on the main thread.
    static func addresses(of host: String) -> [String] {
        var hints = addrinfo()
        hints.ai_socktype = SOCK_STREAM
        var first: UnsafeMutablePointer<addrinfo>?
        guard getaddrinfo(host, "443", &hints, &first) == 0 else { return [] }
        defer { freeaddrinfo(first) }
        var found: [String] = []
        var next = first
        while let one = next?.pointee {
            next = one.ai_next
            var text = [CChar](repeating: 0, count: Int(NI_MAXHOST))
            if getnameinfo(one.ai_addr, one.ai_addrlen, &text, socklen_t(text.count), nil, 0, NI_NUMERICHOST) == 0 { found.append(String(cString: text)) }
        }
        return found
    }

    /// The same request, to this address. The certificate still has to be the one of the name.
    static func ask(_ request: URLRequest, at address: String) async throws -> (Data, Int) {
        guard let url = request.url, let host = url.host() else { throw Problem.broken }
        let body = request.httpBody ?? Data()
        // HTTP 1.0: the answer comes in one piece, and its end is the end of the connection.
        let head = "\(request.httpMethod ?? "GET") \(url.path()) HTTP/1.0\r\nHost: \(host)\r\nContent-Type: application/json\r\nContent-Length: \(body.count)\r\n\r\n"
        guard let answer = read(try await Call(to: address, as: host, saying: Data(head.utf8) + body).answer()) else { throw Problem.serviceDown }
        return answer
    }

    static func read(_ answer: Data) -> (Data, Int)? {
        guard let end = answer.range(of: Data("\r\n\r\n".utf8)) else { return nil }
        let words = String(decoding: answer[answer.startIndex..<end.lowerBound], as: UTF8.self).split(separator: " ", maxSplits: 2)
        guard words.count > 1, words[0].hasPrefix("HTTP/"), let status = Int(words[1].prefix(3)) else { return nil }
        return (Data(answer[end.upperBound...]), status)
    }
}

/// One call. All of it happens on one queue, one after the other.
private final class Call: @unchecked Sendable {
    private let connection: NWConnection
    private let words: Data
    private let queue = DispatchQueue(label: "io.iogrid.direct")
    private var heard = Data()
    private var done: CheckedContinuation<Data, Error>?
    private var isCancelled = false

    init(to address: String, as host: String, saying words: Data) {
        let secure = NWProtocolTLS.Options()
        sec_protocol_options_set_tls_server_name(secure.securityProtocolOptions, host)
        connection = NWConnection(host: NWEndpoint.Host(address), port: 443, using: NWParameters(tls: secure))
        self.words = words
    }

    func answer() async throws -> Data {
        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { done in
                queue.async {
                    self.done = done
                    if self.isCancelled { return self.end(.failure(CancellationError())) }
                    self.connection.stateUpdateHandler = { state in
                        switch state {
                        case .ready: self.speak()
                        case .failed(let error): self.end(.failure(error))
                        default: break
                        }
                    }
                    self.connection.start(queue: self.queue)
                    self.queue.asyncAfter(deadline: .now() + 8) { self.end(.failure(Problem.serviceDown)) }
                }
            }
        } onCancel: {
            queue.async {
                self.isCancelled = true
                self.end(.failure(CancellationError()))
            }
        }
    }

    private func speak() {
        connection.send(content: words, completion: .contentProcessed { if let error = $0 { self.end(.failure(error)) } })
        hear()
    }

    private func hear() {
        connection.receive(minimumIncompleteLength: 1, maximumLength: 65_536) { data, _, isLast, error in
            if let data { self.heard += data }
            if isLast { self.end(.success(self.heard)) } else if let error { self.end(.failure(error)) } else { self.hear() }
        }
    }

    private func end(_ result: Result<Data, Error>) {
        guard let done else { return }
        self.done = nil
        connection.stateUpdateHandler = nil
        connection.cancel()
        done.resume(with: result)
    }
}
