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
        let balance: Left?

        enum CodingKeys: String, CodingKey {
            case id = "session_id", peerKey = "peer_public_key", peerEndpoint = "peer_endpoint"
            case address = "customer_inner_cidr", place = "region", secondKey = "mlkem768_answer", balance
        }
    }

    /// The way to somebody's home (docs/adr/0033). It begins with a line to our server.
    struct Home: Decodable, Equatable, Sendable {
        let id: String
        /// Says to our server who is there, for this one home and for one day.
        let credential: String
        /// The country, in two small letters.
        let country: String
        let balance: Left?

        enum CodingKeys: String, CodingKey { case id = "session_id", credential, country = "region", balance }
    }

    /// A way that runs, as our server sees it.
    struct State: Decodable, Equatable, Sendable {
        /// Our server may not have it at hand: then the last one counts.
        let balance: Left?
        let ended: String?

        var problem: Problem? {
            switch ended {
            case "balance_empty": .usedUp
            case "account_frozen": .frozen
            default: nil
            }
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
        let (data, answer) = try await web.data(from: base.appending(path: "v1/vpn/regions"))
        guard (answer as? HTTPURLResponse)?.statusCode == 200 else { throw Problem.serviceDown }
        return try places(in: data)
    }

    static func places(in data: Data) throws -> [Place: Int] {
        struct Answer: Decodable {
            struct Row: Decodable { let region: String, healthy_providers: Int }
            let regions: [Row]
            /// The countries in which somebody shares their home and has room. Our server says nothing of it while there are
            /// no homes at the VPN, and then the app shows nothing of it either.
            let homes: [String]?
        }
        let answer = try JSONDecoder().decode(Answer.self, from: data)
        let computers = answer.regions.filter { $0.healthy_providers > 0 }.map { (Place(id: $0.region), $0.healthy_providers) }
        return Dictionary(computers + (answer.homes ?? []).map { (Place.home(in: $0), 1) }) { $0 + $1 }
    }

    /// Asks for the way. It ends the earlier one of this phone. With an address it needs no name server.
    static func session(for order: Order, asking question: String, at address: String? = nil) async throws -> Session {
        var body = ["api_key": order.pass, "customer_id": order.customer, "region": order.place, "client_public_key": order.publicKey]
        if !question.isEmpty { body["mlkem768_key"] = question }
        let (data, status) = try await answer(to: body, from: "v1/vpn/sessions/mobile", at: address)
        return try read(data, status: status)
    }

    /// Asks for the way to a home in the country of the order, for this key of WireGuard.
    static func home(for order: Order, key: String, at address: String? = nil) async throws -> Home {
        let body = ["api_key": order.pass, "customer_id": order.customer, "region": Place(id: order.place).country, "client_public_key": key]
        let (data, status) = try await answer(to: body, from: "v1/vpn/sessions/home", at: address)
        return try readHome(data, status: status)
    }

    /// What is left while the VPN is on, and whether our server has ended it.
    static func state(of session: String, key: String) async throws -> State { try await get("v1/vpn/sessions/\(session)", key: key) }

    /// With the key of a device: what is left, and whether the key still counts. With an old number: until when it is paid.
    static func plan(of customer: String, key: String) async throws -> Plan { try await get("v1/vpn/customers/\(customer)/plan", key: key) }

    private static func get<Answer: Decodable>(_ path: String, key: String) async throws -> Answer {
        var request = URLRequest(url: base.appending(path: path))
        request.setValue(key, forHTTPHeaderField: "X-API-Key")
        let (data, answer) = try await web.data(for: request)
        try refuse(data, status: (answer as? HTTPURLResponse)?.statusCode ?? 0)
        return try JSONDecoder().decode(Answer.self, from: data)
    }

    private static func answer(to body: [String: String], from path: String, at address: String?) async throws -> (Data, Int) {
        var request = URLRequest(url: base.appending(path: path))
        request.httpMethod = "POST"
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        request.httpBody = try JSONEncoder().encode(body)
        if let address { return try await Direct.ask(request, at: address) }
        let (data, answer) = try await web.data(for: request)
        return (data, (answer as? HTTPURLResponse)?.statusCode ?? 0)
    }

    static func read(_ data: Data, status: Int) throws -> Session {
        try refuse(data, status: status)
        guard let session = try? JSONDecoder().decode(Session.self, from: data), !session.peerKey.isEmpty, !session.peerEndpoint.isEmpty
        else { throw Problem.nobodyThere }
        return session
    }

    static func readHome(_ data: Data, status: Int) throws -> Home {
        // There are no homes at the VPN any more, and the phone had the place from before.
        if status == 404 || status == 405 { throw Problem.nobodyThere }
        try refuse(data, status: status)
        guard let home = try? JSONDecoder().decode(Home.self, from: data), !home.credential.isEmpty else { throw Problem.nobodyThere }
        return home
    }

    static func refuse(_ data: Data, status: Int) throws {
        if (200...299).contains(status) { return }
        let no = try? JSONDecoder().decode(No.self, from: data)
        switch (status, no?.code) {
        case (401, _): throw Problem.signedOut
        case (402, _): throw Problem.usedUp
        case (403, "account_frozen"): throw Problem.frozen
        case (403, "vpn_stopped"): throw Problem.stopped
        // Only an old number without a paid month hears these.
        case (403, "network_stopped"), (429, "quota_exceeded"): throw Problem.signInFirst
        case (503, _) where no?.isNobodyThere == true: throw Problem.nobodyThere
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
