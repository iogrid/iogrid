import Network
import NetworkExtension
import os
import WireGuardKit

/// The tunnel to somebody's home (docs/adr/0033). vpn/way does it, in Go: this gives it the device of the tunnel, tells
/// it of another network, and asks how it is. The phone hides from the home: everything goes through our server, which
/// cannot read it.
final class HomeLine: @unchecked Sendable {
    let home: Coordinator.Home
    let key: PrivateKey
    private let number: Int32
    private let monitor = NWPathMonitor()
    /// Only on the queue of the monitor.
    private var network: Surroundings?

    /// Every home gives its guest the same address, and answers its names there. Plain questions to any other name server
    /// end at the home.
    private static let (phone, nameServer) = ("198.18.111.2", "198.18.111.1")

    init(to home: Coordinator.Home, with key: PrivateKey, shield: Shield, by addresses: [String], through provider: NEPacketTunnelProvider) async throws {
        (self.home, self.key) = (home, key)
        try await Self.give(Self.settings(shield), to: provider)
        let start = Start(server: Coordinator.base.absoluteString, credential: home.credential, key: key.rawValue, at: addresses)
        guard let device = WireGuardAdapter.tunnelFileDescriptor else { throw Problem.broken }
        number = iogridVPNStart(String(decoding: try JSONEncoder().encode(start), as: UTF8.self), device)
        guard number > 0 else { throw Problem.broken }
        monitor.pathUpdateHandler = { [weak self] in self?.look(at: $0) }
        monitor.start(queue: DispatchQueue(label: "io.iogrid.home"))
    }

    func stop() async {
        monitor.cancel()
        let number = number
        await Task.detached { iogridVPNStop(number) }.value
    }

    /// Nothing while the phone itself has no internet.
    var counters: Counters? {
        guard monitor.currentPath.status != .unsatisfied, let state else { return nil }
        return Counters(received: state.received, sent: state.sent, handshake: state.handshake)
    }

    /// Whoever lives there takes no guests any more, or not this one. A home that is away for a moment comes back.
    var isOver: Bool { ["removed", "home_off", "refused", "not_offered"].contains(state?.problem) }

    // MARK: what goes to Go and what comes from there (engine/main.go)

    private struct Start: Encodable {
        let server: String
        let credential: String
        let key: Data
        let hide = true
        let at: [String]
    }

    private struct State: Decodable {
        let received: UInt64
        let sent: UInt64
        let handshake: Double
        let problem: String?
    }

    private var state: State? {
        guard let text = iogridVPNStatus(number) else { return nil }
        defer { iogridVPNFree(text) }
        return try? JSONDecoder().decode(State.self, from: Data(String(cString: text).utf8))
    }

    // MARK: the network of the phone

    private struct Surroundings: Equatable {
        let over: [String]
        let gateways: [Network.NWEndpoint]
    }

    private func look(at path: Network.NWPath) {
        // Between two networks there is none. It counts again with the next one.
        guard path.status != .unsatisfied else { return }
        let now = Surroundings(over: path.availableInterfaces.filter { $0.type != .other }.map(\.name), gateways: path.gateways)
        if let network, network != now { iogridVPNMoved(number) }
        network = now
    }

    // MARK: the device

    private static func settings(_ shield: Shield) -> NEPacketTunnelNetworkSettings {
        let all = NEPacketTunnelNetworkSettings(tunnelRemoteAddress: "127.0.0.1")
        all.mtu = 1280
        let four = NEIPv4Settings(addresses: [phone], subnetMasks: ["255.255.255.255"])
        four.includedRoutes = [.default()]
        // So that the iPhone takes no IPv6 beside the tunnel, as at every other place.
        let six = NEIPv6Settings(addresses: ["fd69:6f67:7269:6400::2"], networkPrefixLengths: [120])
        six.includedRoutes = [.default()]
        (all.ipv4Settings, all.ipv6Settings) = (four, six)
        all.dnsSettings = names(behind: shield)
        all.dnsSettings?.matchDomains = [""]
        return all
    }

    /// A shield is another name server, so it is asked encrypted there.
    private static func names(behind shield: Shield) -> NEDNSSettings {
        guard let url = shield.encrypted else { return NEDNSSettings(servers: [nameServer]) }
        let settings = NEDNSOverHTTPSSettings(servers: shield.servers)
        settings.serverURL = url
        return settings
    }

    /// iOS does not always say that it has done so. WireGuardKit goes on after five seconds as well.
    private static func give(_ settings: NEPacketTunnelNetworkSettings, to provider: NEPacketTunnelProvider) async throws {
        try await withCheckedThrowingContinuation { (done: CheckedContinuation<Void, Error>) in
            let open = OSAllocatedUnfairLock<CheckedContinuation<Void, Error>?>(initialState: done)
            @Sendable func end(_ error: Error?) {
                let done = open.withLock { one in
                    defer { one = nil }
                    return one
                }
                if let error { done?.resume(throwing: error) } else { done?.resume() }
            }
            provider.setTunnelNetworkSettings(settings) { end($0) }
            DispatchQueue.global().asyncAfter(deadline: .now() + 5) { end(nil) }
        }
    }
}
