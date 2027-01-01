import Foundation

/// Our server, as far as the VPN needs it. The app and the tunnel both ask it.
enum Coordinator {
    static let base = URL(string: "https://api.iogrid.org")!

    /// The way through one computer of the network, for one phone.
    struct Session: Decodable, Equatable, Sendable {
        let id: String
        let peerKey: String
        let peerEndpoint: String
        /// The address of the phone inside the tunnel, with its length: 10.66.1.2/32.
        let address: String
        let place: String
        /// The answer to the question for a second key. Empty when the other end has none.
        let secondKey: String?

        enum CodingKeys: String, CodingKey {
            case id = "session_id", peerKey = "peer_public_key", peerEndpoint = "peer_endpoint"
            case address = "customer_inner_cidr", place = "region", secondKey = "mlkem768_answer"
        }
    }

    /// Without a store on the disk: nothing of what somebody asks stays on the phone.
    private static let web: URLSession = {
        let settings = URLSessionConfiguration.ephemeral
        settings.timeoutIntervalForRequest = 10
        settings.waitsForConnectivity = false
        return URLSession(configuration: settings)
    }()

    /// Every place where a computer is on, and how many are.
    static func places() async throws -> [Place: Int] {
        struct Answer: Decodable {
            struct Row: Decodable { let region: String, healthy_providers: Int }
            let regions: [Row]
        }
        let (data, answer) = try await web.data(from: base.appending(path: "v1/vpn/regions"))
        guard (answer as? HTTPURLResponse)?.statusCode == 200 else { throw Problem.serviceDown }
        let rows = try JSONDecoder().decode(Answer.self, from: data).regions
        return Dictionary(rows.filter { $0.healthy_providers > 0 }.map { (Place(id: $0.region), $0.healthy_providers) }) { $0 + $1 }
    }

    /// Asks for the way. It ends the earlier one of this phone.
    static func session(for order: Order, asking question: String) async throws -> Session {
        let (data, answer) = try await web.data(for: request(for: order, asking: question))
        return try read(data, status: (answer as? HTTPURLResponse)?.statusCode ?? 0)
    }

    /// The same, without a name server.
    static func session(for order: Order, asking question: String, at address: String) async throws -> Session {
        let (data, status) = try await Direct.ask(request(for: order, asking: question), at: address)
        return try read(data, status: status)
    }

    private static func request(for order: Order, asking question: String) throws -> URLRequest {
        var request = URLRequest(url: base.appending(path: "v1/vpn/sessions/mobile"))
        request.httpMethod = "POST"
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        var body = ["api_key": order.account, "customer_id": order.customer, "region": order.place, "client_public_key": order.publicKey]
        if !question.isEmpty { body["mlkem768_key"] = question }
        request.httpBody = try JSONEncoder().encode(body)
        return request
    }

    static func read(_ data: Data, status: Int) throws -> Session {
        switch status {
        case 200...299:
            guard let session = try? JSONDecoder().decode(Session.self, from: data), !session.peerKey.isEmpty, !session.peerEndpoint.isEmpty
            else { throw Problem.nobodyThere }
            return session
        case 403: throw (try? JSONDecoder().decode(No.self, from: data))?.code == "vpn_stopped" ? Problem.stopped : .serviceDown
        case 429: throw Problem.shareUsed
        case 503: throw (try? JSONDecoder().decode(No.self, from: data))?.isNobodyThere == true ? Problem.nobodyThere : .serviceDown
        default: throw Problem.serviceDown
        }
    }

    /// Why there is no way. Any other 503 is about our server, or comes from what stands before it.
    private struct No: Decodable {
        let code: String?
        /// What the server said before it had a code.
        let error: String?
        var isNobodyThere: Bool { code == "no_provider" || error == "no_peer_available" }
    }
}
