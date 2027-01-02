import NetworkExtension
import os
import WireGuardKit

/// The program that iOS runs while the VPN is on. It has a life of its own: it goes on when the app is closed, and starts
/// without the app.
@objc(PacketTunnelProvider)
final class PacketTunnelProvider: NEPacketTunnelProvider {
    private lazy var engine = Engine(provider: self)

    override func startTunnel(options: [String: NSObject]? = nil) async throws {
        let saved = (protocolConfiguration as? NETunnelProviderProtocol)?.providerConfiguration
        guard let order = Order.choose(options: options, saved: saved) else { throw Problem.broken }
        try await engine.start(order)
    }

    override func stopTunnel(with reason: NEProviderStopReason) async {
        await engine.stop(reason)
    }

    override func handleAppMessage(_ data: Data) async -> Data? {
        guard let message = try? JSONDecoder().decode(Message.self, from: data) else { return nil }
        return try? JSONEncoder().encode(await engine.answer(message))
    }

    /// WireGuardKit switches this on and off with every new configuration, and iOS says "connected" as soon as it goes
    /// off, also when nobody has answered yet. Only the engine knows whether somebody has.
    override var reasserting: Bool {
        get { super.reasserting }
        set {}
    }

    func say(moving: Bool) { if super.reasserting != moving { super.reasserting = moving } }
}

/// Holds the tunnel, and sees to it that there is always somebody at the other end.
actor Engine {
    private unowned let provider: PacketTunnelProvider
    private let log = Logger(subsystem: "io.iogrid.app.PacketTunnelProvider", category: "tunnel")
    private lazy var adapter = WireGuardAdapter(with: provider) { [log] _, text in log.debug("wg: \(text, privacy: .public)") }

    /// What the tunnel runs on now.
    private enum Line { case down, place, home(HomeLine) }
    private var line = Line.down

    private var order: Order?
    private var report = Report(place: "", since: .now, received: 0, sent: 0, moving: false, hasSecondKey: false)
    /// What was counted before it began anew at another place.
    private var before: (received: UInt64, sent: UInt64) = (0, 0)
    private var ends = Date.distantFuture
    private var watch: Task<Void, Never>?

    /// One way is looked for at a time, and the last order counts: the one before gives up as soon as it sees that.
    private var isBusy = false
    private var latest = 0
    private var waiting = 0
    /// The questions to our server for the order that is being carried out.
    private var question: Task<(Way, Settings), Error>?
    private var isStopped = false
    /// The old way is gone, and nobody has answered on a new one.
    private var isLost = false
    /// The way that the tunnel has and that has not answered yet. It may still do so.
    private var untried: Way?
    /// The last way through one computer alone. While our server gives none, it is the way back from two computers.
    private var single: (way: Way, settings: TunnelConfiguration)?
    /// The tunnel has that way now.
    private var isStraight = false
    /// WireGuard speaks in disguise now (docs/adr/0028).
    private var isDisguised = false
    /// The first of two computers may be the one that has gone, so another try takes the next one.
    private var turn = 0

    /// Of our server, for the time when nobody at the other end leads to a name server.
    private var addresses: [String] = []

    /// The last way, as our server knows it.
    private var session = ""

    /// A way is good for 24 hours at our server.
    private static let lasts: TimeInterval = 23 * 3600
    /// So often our server says what is left.
    private static let tells: TimeInterval = 60
    /// The key of this iPhone, in the keychain of the tunnel: iOS starts it without the app, too.
    private static let kept = "iogrid.tunnel.device"

    init(provider: PacketTunnelProvider) { self.provider = provider }

    // MARK: what the app and iOS ask

    /// iOS says "connected" as soon as this returns.
    func start(_ order: Order) async throws {
        latest += 1
        let mine = latest
        isBusy = true
        defer { isBusy = false }
        keep(order)
        var order = order
        if order.account.isEmpty, order.deviceKey == nil { order = order.with(kept: try Keychain.read(Self.kept)) }
        var (way, settings) = try await search(for: order)
        // As long as the tunnel is not up the name is still found.
        await lookUp()
        try stillWanted(mine)
        do {
            try await give(settings)
            // Our server may still name a first computer that has gone a moment ago.
            var others = min(order.entry?.places.count ?? 1, 3) - 1
            while true {
                do {
                    try await handshake(settings, of: order, within: order.entry == nil ? 20 : 10, for: mine)
                    break
                } catch Problem.noAnswer where others > 0 {
                    others -= 1
                    turn += 1
                    isLost = true
                    (way, settings) = try await search(for: order)
                    try stillWanted(mine)
                    try await give(settings)
                }
            }
        } catch {
            await halt()
            throw error
        }
        remember(way, settings)
        arrived(way)
        report.since = .now
        watch = Task { await self.keepWatch() }
        // iOS may have started it without the app.
        Notice.remove()
        Notice.tellWidgets()
    }

    func stop(_ reason: NEProviderStopReason) async {
        // Before an arrival nothing was on, and an end of our own is said already.
        let wasOn = watch != nil
        isStopped = true
        watch?.cancel()
        watch = nil
        if wasOn { await leave(Ending.words(reason)) } else { await halt() }
    }

    func answer(_ message: Message) async -> Report {
        if case .go(var order, let key) = message {
            order.deviceKey = key
            keep(order)
            do {
                try await move(to: order)
                report.problem = nil
            } catch {
                report.problem = Problem(error)
                log.error("not there: \(String(describing: error), privacy: .public)")
            }
        }
        await count()
        return report
    }

    private func keep(_ order: Order) { if let kept = order.kept { Keychain.keep(kept, as: Self.kept) } }

    /// It goes off by itself, and iOS tells the app why.
    private func end(_ why: Problem) async {
        guard !isStopped else { return }
        log.info("it ends: \(String(describing: why), privacy: .public)")
        isStopped = true
        watch = nil
        await leave(Ending.words(why))
        provider.cancelTunnelWithError(why)
    }

    /// Every end comes through here: the widgets and the control go by the address of the tunnel, so it has to be gone
    /// before they look again. iOS does not always say when it has taken the address back.
    private func leave(_ why: String?) async {
        await halt()
        provider.setTunnelNetworkSettings(nil) { @Sendable _ in }
        if let why { await Notice.show(why) }
        await Ending.tell(while: { Sight.isUp }) { Notice.tellWidgets() }
    }

    // MARK: from one place to another

    /// The tunnel stays up the whole time, so nothing leaves the phone beside it.
    private func move(to order: Order) async throws {
        latest += 1
        let mine = latest
        waiting += 1
        // Nobody waits any more for the answer to the order before.
        question?.cancel()
        while isBusy, !isStopped { try? await Task.sleep(for: .milliseconds(100)) }
        waiting -= 1
        try stillWanted(mine)
        isBusy = true
        show(moving: true)
        defer {
            isBusy = false
            show(moving: isLost)
        }
        if order.entry != nil, isStraight, let single {
            // Whoever asks for two computers does not want one any more, also when no way through two is found. So this
            // is the order from now on, and nobody is at the other end until there are two.
            (self.order, isLost, untried) = (order, true, nil)
            try await take(.place(nobody(insteadOf: single.settings)))
            isStraight = false
            try stillWanted(mine)
        }
        if order.entry == nil, let old = self.order, old.entry != nil, old.place == order.place {
            // Nor does anybody want two after this. They go on until there is a way through one, and do not come back.
            self.order = order
        }
        // The switch is off again. It comes back by itself where it is needed.
        if self.order?.isDisguised == true, order.isDisguised != true { isDisguised = false }
        if case .home = line, isLost || ends < .now {
            // The home holds a place for this phone, and it may have only that one.
            await count()
            (before, isLost, untried) = ((report.received, report.sent), true, nil)
            await halt()
            try stillWanted(mine)
        }
        let (way, settings) = try await search(for: order)
        try stillWanted(mine)
        try await take(settings)
        remember(way, settings)
        isLost = true
        untried = way
        try await handshake(settings, of: order, within: 20, for: mine)
        arrived(way)
    }

    private func search(for order: Order) async throws -> (Way, Settings) {
        guard order.isAllowed else { throw Problem.signInFirst }
        let asked = Task { try await look(for: order) }
        question = asked
        defer { question = nil }
        do { return try await asked.value } catch Problem.signedOut {
            if let kept = order.kept, kept == (try? Keychain.read(Self.kept)) { Keychain.remove(Self.kept) }
            throw Problem.signedOut
        }
    }

    private func look(for order: Order) async throws -> (Way, Settings) {
        if Place(id: order.place).isHome { return try await home(for: order) }
        do {
            let (first, last) = try await hops(for: order)
            let way = Way(order: order, session: last.session.id, place: last.session.place, left: last.session.balance, entry: first?.session.place, hasSecondKey: last.secondKey != nil)
            let tunnel = try tunnel(to: last)
            tunnel.entry = try first.map { try self.tunnel(to: $0) }
            return (way, .place(dressed(tunnel, for: order)))
        } catch {
            // Back from two computers to the one of before: our server need not agree to that once more.
            guard isLost, let single, single.way.order == order, single.way.ends > .now else { throw error }
            return (single.way, .place(dressed(single.settings, for: order)))
        }
    }

    /// What worked last comes first. Of two computers only the way to the first one is in the network of the phone.
    private func dressed(_ settings: TunnelConfiguration, for order: Order) -> TunnelConfiguration {
        isDisguised = isDisguised || order.isDisguised == true
        (settings.entry ?? settings).isDisguised = isDisguised
        return settings
    }

    private func remember(_ way: Way, _ settings: Settings) {
        isStraight = false
        guard way.entry == nil, case .place(let tunnel) = settings else { return }
        (isStraight, single) = (true, (way, tunnel))
    }

    /// Gives the tunnel another way. It counts from 0 then.
    private func take(_ settings: Settings) async throws {
        await count()
        let old = before
        before = (report.received, report.sent)
        do { try await give(settings) } catch {
            var isGone = false
            if case .down = line { isGone = true }
            if case WireGuardAdapterError.refusedConfiguration(_) = error { isGone = true }
            // The way before has gone all the same.
            if isGone { (isLost, untried) = (true, nil) } else { before = old }
            throw error
        }
    }

    /// From a place to a home and back the one before ends first: there is one device, and whoever holds it reads it. iOS
    /// keeps it, so what the phone sends in between goes nowhere.
    private func give(_ settings: Settings) async throws {
        switch settings {
        case .place(let tunnel):
            if case .place = line { return try await call { self.adapter.update(tunnelConfiguration: tunnel, completionHandler: $0) } }
            await halt()
            line = .place
            do { try await call { self.adapter.start(tunnelConfiguration: tunnel, completionHandler: $0) } } catch {
                line = .down
                throw error
            }
        case .home(let home, let key, let shield):
            if addresses.isEmpty { await lookUp() }
            await halt()
            let new = try await HomeLine(to: home, with: key, shield: shield, by: addresses, through: provider)
            if isStopped {
                await new.stop()
                throw Problem.broken
            }
            line = .home(new)
        }
    }

    /// The same tunnel to a computer that does not exist, so that everything still goes into it and nothing comes out.
    /// The one before is forgotten: it cannot begin anew by itself either.
    private func nobody(insteadOf way: TunnelConfiguration) -> TunnelConfiguration {
        var none = PeerConfiguration(publicKey: PrivateKey().publicKey)
        none.allowedIPs = way.peers.flatMap(\.allowedIPs)
        return TunnelConfiguration(name: way.name, interface: way.interface, peers: [none])
    }

    private func stillWanted(_ mine: Int) throws {
        if isStopped || mine != latest { throw Problem.broken }
    }

    private func arrived(_ way: Way) {
        order = way.order
        isLost = false
        untried = nil
        (report.place, report.entry, report.hasSecondKey) = (way.place, way.entry, way.hasSecondKey)
        report.isDisguised = isDisguised && !Place(id: way.place).isHome
        report.left = way.left ?? report.left
        (session, ends) = (way.session, way.ends)
        log.info("through \(self.report.entry ?? "", privacy: .public) \(self.report.place, privacy: .public)")
    }

    /// Tells the app and iOS. Not before the first arrival: iOS would take it for one.
    private func show(moving: Bool) {
        report.moving = moving
        provider.say(moving: moving)
    }

    /// One computer on the way, as our server has named it.
    private struct Hop: Sendable {
        let order: Order
        let session: Coordinator.Session
        let secondKey: Data?
    }

    /// What one order has come to.
    private struct Way: Sendable {
        let order: Order
        let session: String
        let place: String
        let left: Left?
        /// Where to go in when there are two computers.
        var entry: String?
        var hasSecondKey = false
        var ends = Date(timeIntervalSinceNow: Engine.lasts)
    }

    /// What the tunnel has to know for it.
    private enum Settings { case place(TunnelConfiguration), home(Coordinator.Home, PrivateKey, Shield) }

    private func home(for order: Order) async throws -> (Way, Settings) {
        if !isLost, case .home(let now) = line, self.order?.place == order.place {
            // Only the shield is another one. A second place at the home is not to be had for that.
            return (Way(order: order, session: now.home.id, place: order.place, left: nil, ends: ends), .home(now.home, now.key, order.shield))
        }
        // A new key for each way: a home cannot tell that it has had this phone before.
        let key = PrivateKey()
        let home = try await ask { try await Coordinator.home(for: order, key: key.publicKey.base64Key, at: $0) }
        return (Way(order: order, session: home.id, place: order.place, left: home.balance), .home(home, key, order.shield))
    }

    /// The computer to go out at, and the one to go in at when there are two.
    private func hops(for order: Order) async throws -> (first: Hop?, last: Hop) {
        guard let entry = order.entry else { return (nil, try await hop(for: order)) }
        async let last = hop(for: order)
        let start = turn
        for i in entry.places.indices {
            do {
                let first = try await hop(for: order.into(entry.places[(start + i) % entry.places.count], by: entry))
                // The next try goes on behind this one, also when others before it were not there.
                turn = start + i
                return (first, try await last)
            } catch let problem as Problem where problem == .nobodyThere {
                _ = try await last // when nobody is at the place itself, that is what there is to say
            }
        }
        _ = try await last
        // Not straight on: then the last computer would see the phone.
        throw Problem.noEntry
    }

    private func hop(for order: Order) async throws -> Hop {
        let second = SecondKey()
        let session = try await ask { try await Coordinator.session(for: order, asking: second?.question ?? "", at: $0) }
        guard let answer = session.secondKey, !answer.isEmpty else { return Hop(order: order, session: session, secondKey: nil) }
        // The other end has mixed it in already and lets nobody in without it.
        guard let theirs = Data(base64Encoded: session.peerKey), let mine = Data(base64Encoded: order.publicKey),
              let key = second?.key(from: answer, theirs: theirs, mine: mine)
        else { throw Problem.broken }
        return Hop(order: order, session: session, secondKey: key)
    }

    private func tunnel(to hop: Hop) throws -> TunnelConfiguration {
        let (order, session) = (hop.order, hop.session)
        guard let mine = PrivateKey(base64Key: order.privateKey), let address = IPAddressRange(from: session.address),
              let key = PublicKey(base64Key: session.peerKey), let endpoint = Endpoint(from: session.peerEndpoint)
        else { throw Problem.broken }
        var phone = InterfaceConfiguration(privateKey: mine)
        // The second one is only for the iPhone itself, so that it has IPv6 in the tunnel and takes none beside it. It is
        // of the private kind: a server that has both is asked over IPv4 first (RFC 6724).
        phone.addresses = [address, IPAddressRange(from: "fd69:6f67:7269:6400::2/128")].compactMap(\.self)
        phone.mtu = 1280
        phone.dns = order.shield.servers.compactMap(DNSServer.init(from:))
        var other = PeerConfiguration(publicKey: key)
        other.endpoint = endpoint
        // Both kinds of addresses. The way has IPv4 alone; what a phone sends over IPv6 ends in the tunnel and does not
        // pass beside it.
        other.allowedIPs = ["0.0.0.0/0", "::/0"].compactMap(IPAddressRange.init(from:))
        other.persistentKeepAlive = 25
        other.preSharedKey = hop.secondKey.flatMap(PreSharedKey.init(rawValue:))
        return TunnelConfiguration(name: session.id, interface: phone, peers: [other])
    }

    /// Our server by its address while nobody at the other end leads to a name server, and else by its name.
    private func ask<Answer: Sendable>(_ question: (_ address: String?) async throws -> Answer) async throws -> Answer {
        if isLost {
            for address in addresses.prefix(2) {
                do { return try await question(address) } catch let problem as Problem where problem != .serviceDown {
                    throw problem
                } catch { log.error("by its address: \(String(describing: error), privacy: .public)") }
            }
        }
        return try await question(nil)
    }

    /// Waits until the other side has proved who it is: only then the VPN is on. A computer hears of a new phone a moment
    /// after the phone does, and WireGuard repeats its first word only after five seconds. So the phone begins anew
    /// sooner, and each time leaves the answer more time than before: it throws away what is still on its way.
    /// Every second time in disguise, because the network may stop a VPN. A computer with an old version does not answer
    /// that. The way to a home does all of this by itself.
    private func handshake(_ settings: Settings, of order: Order, within: TimeInterval, for mine: Int) async throws {
        let begun = Date.now
        var (spoken, pause) = (begun, 1.5)
        while Date.now.timeIntervalSince(begun) < within {
            try stillWanted(mine)
            if let proved = await counters()?.handshake, proved > begun.addingTimeInterval(-2) { return }
            if isOver { throw Problem.nobodyThere }
            if case .place(let tunnel) = settings, Date.now.timeIntervalSince(spoken) > pause {
                if order.isDisguised != true { isDisguised.toggle() }
                (tunnel.entry ?? tunnel).isDisguised = isDisguised
                try await call { self.adapter.update(tunnelConfiguration: tunnel, completionHandler: $0) }
                (spoken, pause) = (.now, min(pause * 1.6, 6))
            }
            try await Task.sleep(for: .milliseconds(150))
        }
        throw Problem.noAnswer
    }

    /// The home has said no to this phone, and does not say yes again.
    private var isOver: Bool {
        if case .home(let home) = line { home.isOver } else { false }
    }

    // MARK: always somebody at the other end

    private func keepWatch() async {
        var pulse = Pulse()
        var pause: TimeInterval = 5
        var told = Date.now
        while !Task.isCancelled {
            try? await Task.sleep(for: .seconds(5))
            if addresses.isEmpty { await lookUp() }
            // No counters: the tunnel rests because the phone itself has no internet.
            guard !Task.isCancelled, !isBusy, let now = await counters(), !isBusy, waiting == 0, let order else { continue }
            if isLost, now.handshake != nil, let untried {
                arrived(untried)
                pulse = Pulse()
            } else if pulse.isLost(now, at: .now) || isOver {
                isLost = true
            }
            show(moving: isLost)
            // The paid month of the old number is over.
            guard order.isAllowed else { return await end(.signInFirst) }
            if !isLost, let key = order.deviceKey, Date.now.timeIntervalSince(told) > Self.tells {
                told = .now
                if let why = await hear(key) { return await end(why) }
                continue
            }
            // Two computers that nobody wants any more: our server had no answer when somebody switched them off.
            guard isLost || Date.now > ends || (order.entry == nil && report.entry != nil) else { continue }
            log.info("looking for another way")
            if isLost { turn += 1 }
            do {
                try await move(to: order)
                pulse = Pulse()
                pause = 5
            } catch {
                if Problem(error).isFinal { return await end(Problem(error)) }
                log.error("none yet: \(String(describing: error), privacy: .public)")
                try? await Task.sleep(for: .seconds(pause))
                pause = min(pause * 2, 20)
            }
        }
    }

    /// Asks our server what is left. A problem: it goes no further with this key. Without an answer nothing changes.
    private func hear(_ key: String) async -> Problem? {
        let why: Problem?
        do {
            let state = try await Coordinator.state(of: session, key: key)
            report.left = state.balance ?? report.left
            why = state.problem
        } catch { why = Problem(error) }
        // The app may have sent another order in the meantime, with a new key.
        return why?.isFinal == true && order?.deviceKey == key && !isBusy ? why : nil
    }

    private func lookUp() async {
        let host = Coordinator.base.host() ?? ""
        addresses = await Task.detached { Direct.addresses(of: host) }.value
    }

    // MARK: the tunnel

    private func count() async {
        let base = before
        // Another place in the meantime: these belong to the one before.
        guard let now = await counters(), base == before else { return }
        report.received = before.received + now.received
        report.sent = before.sent + now.sent
    }

    private func counters() async -> Counters? {
        switch line {
        case .down: return Counters("")
        case .home(let home): return home.counters
        case .place:
            return await withCheckedContinuation { done in
                adapter.getRuntimeConfiguration { done.resume(returning: $0.map { Counters($0) }) }
            }
        }
    }

    private func halt() async {
        let old = line
        line = .down
        switch old {
        case .down: break
        case .home(let home): await home.stop()
        case .place: try? await call { self.adapter.stop(completionHandler: $0) }
        }
    }

    private func call(_ body: (@escaping (WireGuardAdapterError?) -> Void) -> Void) async throws {
        try await withCheckedThrowingContinuation { (done: CheckedContinuation<Void, Error>) in
            body { error in
                if let error { done.resume(throwing: error) } else { done.resume() }
            }
        }
    }
}
