import NetworkExtension
import Observation
import UIKit
import UserNotifications
import WidgetKit

/// The VPN of this iPhone, as the screen, Siri and the button in Control Center see it.
@MainActor @Observable
final class VPN {
    static let shared = VPN()

    struct Speed: Equatable {
        /// Bytes in a second.
        var down = 0.0, up = 0.0
    }

    private(set) var phase = Phase.off
    /// Where it goes out, or is about to.
    private(set) var place: Place?
    /// Where it goes in, when it goes through two countries.
    private(set) var entry: Place?
    private(set) var since: Date?
    private(set) var speed = Speed()
    private(set) var received: UInt64 = 0
    private(set) var sent: UInt64 = 0
    /// A quantum computer does not open this connection either.
    private(set) var hasSecondKey = false
    /// The network of the phone cannot tell that this is a VPN.
    private(set) var isDisguised = false
    /// The last minute, a second each.
    private(set) var history: [Speed] = []
    /// What a website sees, asked through the tunnel itself. nil: not known yet.
    private(set) var seen: Seen?
    var problem: Problem?
    /// False until iOS has said at the start of the app how things are.
    private(set) var isKnown = Pictures.isPlaying
    /// The app has asked the tunnel to move and waits for its answer. Without that, a tunnel that moves has lost its
    /// computer and looks for another one by itself.
    private(set) var hasAsked = false

    var isOn: Bool { phase == .on || phase == .moving }

    @ObservationIgnored private var manager: NETunnelProviderManager?
    @ObservationIgnored private var watch: Task<Void, Never>?
    @ObservationIgnored private var last: (report: Report, at: ContinuousClock.Instant)?
    @ObservationIgnored private var proof: Task<Void, Never>?
    @ObservationIgnored private var wishes = 0
    @ObservationIgnored private var wantsOn = false
    /// The app has asked iOS to connect, and iOS has begun to. Before that it also says "disconnected", about an entry
    /// that is new.
    @ObservationIgnored private var hasStarted = false
    @ObservationIgnored private var hasBegun = false
    /// An earlier connection still has to end before the next one can begin.
    @ObservationIgnored private var isTurning = false
    /// The entry of the VPN is being saved.
    @ObservationIgnored private var isKeeping = false
    /// The last order that went to the tunnel.
    @ObservationIgnored private var asked: Order?
    /// When the tunnel last heard of "two countries" once more.
    @ObservationIgnored private var reminded: ContinuousClock.Instant?
    @ObservationIgnored private var awake = UIBackgroundTaskIdentifier.invalid

    private init() {
        NotificationCenter.default.addObserver(forName: .NEVPNStatusDidChange, object: nil, queue: .main) { [weak self] note in
            let status = (note.object as? NEVPNConnection)?.status
            MainActor.assumeIsolated { self?.changed(to: status) }
        }
    }

    // MARK: what somebody does

    func go(to place: Place) async {
        if self.place == place, phase == .on || phase == .connecting || (phase == .moving && hasAsked) { return }
        await set(out: place)
    }

    private func set(out place: Place) async {
        let mine = wish(on: true)
        let earlier = self.place
        self.place = place
        entry = Choices.shared.isDouble(to: place) ? World.shared.entries(to: place).first : nil
        Choices.shared.went(to: place)
        forgetProof()
        if isOn {
            Journey.begin(to: place)
            return await move(to: place, from: earlier, mine)
        }
        let isUnderWay = phase == .leaving || (phase == .connecting && (hasStarted || hasBegun))
        if isUnderWay { isTurning = hasStarted || hasBegun || !hasEnded }
        phase = .connecting
        Journey.begin(to: place)
        do {
            try await Account.shared.ready()
            guard mine == wishes else { return }
            // First of all: iOS may start what is saved without the app, and that has to be what is set now. By itself
            // only after the first arrival: otherwise iOS would try again and again.
            try await keep(order(for: place), on: false)
            guard mine == wishes else { return }
            guard let manager else { throw Problem.broken }
            if isUnderWay {
                // iOS starts nothing before the earlier one has ended.
                manager.connection.stopVPNTunnel()
                for _ in 0..<150 where isTurning && mine == wishes { try? await Task.sleep(for: .milliseconds(100)) }
                guard mine == wishes else { return }
                isTurning = false
            }
            let order = try order(for: place)
            (asked, hasStarted) = (order, true)
            try manager.connection.startVPNTunnel(options: order.options)
            giveUp(mine)
        } catch {
            guard mine == wishes else { return }
            if isUnderWay { manager?.connection.stopVPNTunnel() }
            isTurning = false
            fail(Problem(error))
        }
    }

    /// For Siri and the buttons outside of the app: switches the VPN on or off and waits until it is.
    func turn(on: Bool, to goal: Place? = nil) async throws {
        await look()
        guard on else { return await leave() }
        let world = World.shared
        if world.places.isEmpty { await world.refresh() }
        guard let goal = goal ?? world.place(Choices.shared.place) ?? world.suggested else { throw Problem.serviceDown }
        await go(to: goal)
        for _ in 0..<112 where phase != .on && problem == nil { try await Task.sleep(for: .milliseconds(250)) }
        if let problem { throw problem }
        if phase != .on { throw Problem.noAnswer }
    }

    func leave() async {
        guard phase != .off else { return }
        let mine = wish(on: false)
        phase = .leaving
        await disarm()
        guard mine == wishes else { return }
        manager?.connection.stopVPNTunnel()
        for _ in 0..<50 where phase == .leaving && mine == wishes {
            // Nothing had begun, so iOS will not say that it has ended.
            if !hasStarted, !hasBegun, hasEnded { break }
            try? await Task.sleep(for: .milliseconds(100))
        }
        guard mine == wishes, phase == .leaving, hasEnded else { return }
        ended()
        Journey.stop()
    }

    /// Nobody is signed in any more: it goes off, and iOS starts it by itself neither now nor later.
    func close() async {
        if manager == nil { await load() }
        guard manager != nil else { return }
        if ![nil, .disconnected, .invalid].contains(manager?.connection.status), phase == .off { changed(to: manager?.connection.status) }
        await leave()
        await disarm()
        guard let manager, let saved = manager.protocolConfiguration as? NETunnelProviderProtocol, var order = Order(text: saved.providerConfiguration?[Order.key]),
              !order.customer.isEmpty, Account.shared.who == .nobody else { return }
        // The entry itself stays: iOS asks for the passcode at every new one.
        (order.account, order.customer, order.privateKey, order.publicKey, order.entry) = ("", "", "", "", nil)
        saved.providerConfiguration = [Order.key: order.text]
        manager.protocolConfiguration = saved
        try? await manager.saveToPreferences()
        asked = nil
    }

    /// Otherwise iOS switches it on again at once.
    func disarm() async {
        guard let manager, manager.isOnDemandEnabled else { return }
        manager.isOnDemandEnabled = false
        try? await manager.saveToPreferences()
    }

    /// The last wish counts: whoever waits for something looks afterwards whether his is still the last.
    private func wish(on: Bool) -> Int {
        wishes += 1
        wantsOn = on
        (problem, hasAsked, isTurning) = (nil, false, false)
        stayAwake()
        return wishes
    }

    /// iOS puts an app to sleep a moment after somebody has left it. What they asked for is brought to its end first.
    private func stayAwake() {
        guard awake == .invalid else { return }
        awake = UIApplication.shared.beginBackgroundTask(withName: "VPN") { [weak self] in self?.rest() }
        Task {
            // What follows an arrival is saved, too: so two quiet seconds.
            var quiet = 0
            while quiet < 2 {
                try? await Task.sleep(for: .seconds(1))
                quiet = phase == .connecting || phase == .leaving || hasAsked ? 0 : quiet + 1
            }
            rest()
        }
    }

    private func rest() {
        guard awake != .invalid else { return }
        UIApplication.shared.endBackgroundTask(awake)
        awake = .invalid
    }

    /// The tunnel stays up, so nothing leaves the phone beside it on the way.
    private func move(to place: Place, from earlier: Place?, _ mine: Int) async {
        (phase, hasAsked) = (.moving, true)
        var report: Report?
        if let order = try? order(for: place) {
            asked = order
            report = try? await tell(.go(order, deviceKey: order.deviceKey))
        }
        guard mine == wishes, isOn else { return }
        hasAsked = false
        if let report, report.problem == nil {
            heard(report)
            arrived()
        } else if let why = report?.problem, why.isFinal {
            await leave()
            return fail(why)
        } else {
            // It is still where it was, or looks for a way back there.
            let why = report?.problem ?? .broken
            self.place = report.map { Place(id: $0.place) } ?? earlier
            entry = report?.entry.map(Place.init(id:))
            phase = report?.moving == true ? .moving : .on
            problem = why
            Journey.fail(at: place, why)
            prove()
        }
        // iOS may start it without the app: at the place where it is now, with what is set now.
        if let place = self.place, let order = try? order(for: place) { try? await keep(order, on: true) }
    }

    /// Takes over what was changed under "Protection", and at once, also while the VPN is on its way: whoever leaves the
    /// app after the change would otherwise go on with what was set before.
    func adopt() async {
        guard let place, manager != nil, let order = try? order(for: place) else { return }
        let isNew = order != asked
        switch phase {
        case .off, .leaving:
            try? await keep(order, on: false)
        case .connecting:
            if isNew { await set(out: place) }
        case .on, .moving:
            let before = wishes
            try? await keep(order, on: true)
            // Whatever was asked for in the meantime has what is set now.
            guard isNew, before == wishes, isOn, let place = self.place else { return }
            await move(to: place, from: place, wish(on: true))
        }
    }

    /// In case that iOS says nothing at all.
    private func giveUp(_ mine: Int) {
        Task {
            try? await Task.sleep(for: .seconds(45))
            guard mine == wishes, phase == .connecting else { return }
            manager?.connection.stopVPNTunnel()
            fail(.noAnswer)
        }
    }

    private func fail(_ why: Problem) {
        ended()
        problem = why
        if let place { Journey.fail(at: place, why) }
        guard why.isFinal else { return }
        let account = Account.shared
        if why == .usedUp { account.usedUp() }
        Task {
            // iOS would try again and again.
            await disarm()
            if why == .signedOut { return await account.wasEnded() }
            await account.refresh()
            // Whoever is signed in has a key now.
            if problem == .signInFirst, account.isIn { problem = nil }
        }
    }

    /// Finds out what is going on: the VPN may have been switched on in the settings of the iPhone, or by Siri.
    func look() async {
        await load()
        changed(to: manager?.connection.status)
        isKnown = true
    }

    private func load() async {
        // While iOS asks for the permission, there is a new entry that it does not know yet.
        guard !isKeeping else { return }
        let all = try? await NETunnelProviderManager.loadAllFromPreferences()
        manager = all?.first { [.connected, .connecting, .reasserting].contains($0.connection.status) } ?? all?.first
        if place == nil {
            place = Order(text: (manager?.protocolConfiguration as? NETunnelProviderProtocol)?.providerConfiguration?[Order.key]).map { Place(id: $0.place) }
        }
    }

    /// Asks the tunnel every second while somebody looks at the screen.
    func watch(_ isSeen: Bool) {
        watch?.cancel()
        watch = nil
        last = nil
        guard isSeen else { return }
        watch = Task { [weak self] in
            while !Task.isCancelled {
                if let self, self.isOn, !self.hasAsked, let report = try? await self.tell(.report), !self.hasAsked { self.heard(report) }
                try? await Task.sleep(for: .seconds(1))
            }
        }
    }

    // MARK: iOS

    private func order(for place: Place) throws -> Order {
        let me = try Identity.mine()
        var order = Order(place: place.id, shield: Choices.shared.shield, customer: "", privateKey: me.alone.privateKey, publicKey: me.alone.publicKey)
        switch Account.shared.who {
        case .nobody: throw Problem.signInFirst
        case .device(let device): (order.customer, order.deviceKey) = (device.customer_id, device.key)
        case .number(let until):
            guard let number = try Identity.number() else { throw Problem.signInFirst }
            (order.customer, order.account, order.until) = (Identity.customer(of: number), number, until)
        }
        if Choices.shared.isDouble(to: place) {
            (order.privateKey, order.publicKey) = (me.exit.privateKey, me.exit.publicKey)
            order.entry = Order.Entry(places: World.shared.entries(to: place).map(\.id), privateKey: me.entry.privateKey, publicKey: me.entry.publicKey)
        }
        if Choices.shared.isDisguised { order.isDisguised = true }
        return order
    }

    /// The one entry under "VPN" in the settings of the iPhone. It stays for good: iOS asks for the passcode at every
    /// new one.
    private func keep(_ order: Order, on: Bool) async throws {
        if manager == nil { await load() }
        let manager = self.manager ?? NETunnelProviderManager()
        self.manager = manager
        isKeeping = true
        defer { isKeeping = false }
        let tunnel = NETunnelProviderProtocol()
        tunnel.providerBundleIdentifier = "io.iogrid.app.PacketTunnelProvider"
        tunnel.serverAddress = Place(id: order.place).spoken
        tunnel.providerConfiguration = [Order.key: order.text]
        manager.protocolConfiguration = tunnel
        manager.localizedDescription = "ioGrid"
        manager.isEnabled = true
        manager.onDemandRules = Choices.shared.rules
        manager.isOnDemandEnabled = on && Choices.shared.always != .off
        try await manager.saveToPreferences()
        try await manager.loadFromPreferences()
    }

    private var hasEnded: Bool { [nil, .disconnected, .invalid].contains(manager?.connection.status) }

    private func changed(to status: NEVPNStatus?) {
        if isTurning {
            // The end of an earlier one, so that the next can begin.
            if status == .connecting { hasBegun = true }
            if [nil, .disconnected, .invalid].contains(status) { (isTurning, hasStarted, hasBegun) = (false, false, false) }
            return
        }
        switch status {
        case .connected:
            hasBegun = true
            guard phase != .on, phase != .leaving, !hasAsked else { return }
            (phase, wantsOn) = (.on, true)
            since = manager?.connection.connectedDate ?? .now
            let mine = wishes
            Task {
                let report = try? await tell(.report)
                guard mine == wishes, isOn else { return }
                if let report { heard(report) } else { entry = nil }
                arrived()
                await arm()
            }
        case .connecting:
            hasBegun = true
            if phase == .off { phase = .connecting }
        case .reasserting:
            hasBegun = true
            if !hasAsked, phase != .leaving { phase = .moving }
        case .disconnecting:
            // On the way to somewhere it is a failure, and iOS says at the end which one.
            if isOn, !hasAsked { phase = .leaving }
        default:
            // Before iOS has begun it also says this, about an entry that is new.
            if phase == .connecting, !hasBegun { return }
            let isOver = wantsOn && status == .disconnected && phase != .off
            let failed = isOver && (phase == .connecting || hasAsked)
            ended()
            if !failed { Journey.stop() }
            guard isOver else { return }
            let mine = wishes
            manager?.connection.fetchLastDisconnectError { error in
                let why = error.map(Problem.init) ?? .broken
                // After an arrival it is a failure only when our server has ended it: somebody may have switched it off in
                // the settings of the iPhone.
                guard failed || why.isFinal else { return }
                Task { @MainActor in if mine == self.wishes { self.fail(why) } }
            }
        }
    }

    private func ended() {
        (hasStarted, hasBegun, hasAsked) = (false, false, false)
        (speed, history, last, since) = (Speed(), [], nil, nil)
        hasSecondKey = false
        phase = .off
        forgetProof()
        tellWidgets()
    }

    /// From the first arrival on iOS may switch it on by itself.
    private func arm() async {
        guard Choices.shared.always != .off, let manager, !manager.isOnDemandEnabled, let place, let order = try? order(for: place) else { return }
        try? await keep(order, on: true)
    }

    private func arrived() {
        if let place { Journey.arrive(at: place) }
        tellWidgets()
        prove()
        askForNotices()
    }

    /// The tunnel says so when it has ended by itself. iOS asks the person first, and only once.
    private func askForNotices() {
        let store = UserDefaults.standard, first = store.object(forKey: "arrived") as? Date
        if first == nil { store.set(Date.now, forKey: "arrived") }
        guard Asking.isTime(since: first), UIApplication.shared.applicationState == .active else { return }
        Task { _ = try? await UNUserNotificationCenter.current().requestAuthorization(options: .alert) }
    }

    private func tellWidgets() {
        WidgetCenter.shared.reloadAllTimelines()
        ControlCenter.shared.reloadAllControls()
    }

    private func tell(_ message: Message) async throws -> Report {
        guard let session = manager?.connection as? NETunnelProviderSession else { throw Problem.broken }
        let words = try JSONEncoder().encode(message)
        let answer: Data? = try await withCheckedThrowingContinuation { done in
            do { try session.sendProviderMessage(words) { @Sendable data in done.resume(returning: data) } } catch { done.resume(throwing: error) }
        }
        return try JSONDecoder().decode(Report.self, from: answer ?? Data())
    }

    private func heard(_ report: Report) {
        let now = ContinuousClock.now
        if let last, report.received >= last.report.received, report.sent >= last.report.sent {
            let seconds = max(0.2, Double((now - last.at).components.seconds) + Double((now - last.at).components.attoseconds) / 1e18)
            speed = Speed(down: Double(report.received - last.report.received) / seconds, up: Double(report.sent - last.report.sent) / seconds)
            history = Array((history + [speed]).suffix(60))
        }
        last = (report, now)
        (received, sent, since) = (report.received, report.sent, report.since)
        (hasSecondKey, isDisguised) = (report.hasSecondKey, report.isDisguised)
        if let left = report.left { Account.shared.heard(left) }
        guard isOn, !hasAsked else { return }
        let wasMoving = phase == .moving
        phase = report.moving ? .moving : .on
        entry = report.entry.map(Place.init(id:))
        let isElsewhere = !report.place.isEmpty && report.place != place?.id
        if isElsewhere { place = Place(id: report.place) }
        // The tunnel has found another way by itself.
        if isElsewhere || (wasMoving && phase == .on) { prove() }
        // It said so while the tunnel looked for one.
        if wasMoving, phase == .on, problem == .noEntry { problem = nil }
        // The switch says two countries, and the tunnel has one: the app has ended before it could tell it.
        if phase == .on, let place, Choices.shared.isDouble(to: place), report.entry == nil, (reminded.map { $0.duration(to: now) > .seconds(20) } ?? true) {
            (reminded, asked) = (now, nil)
            Task { await adopt() }
        }
    }

    // MARK: the proof

    /// Asks a server in the internet, through the tunnel, whom it sees.
    func prove() {
        forgetProof()
        proof = Task {
            var tries = 0
            while !Task.isCancelled {
                try? await Task.sleep(for: .seconds(tries == 0 ? 0.2 : min(Double(tries) * 2, 15)))
                if Task.isCancelled { return }
                let seen = await Seen.look()
                if Task.isCancelled { return }
                if let seen {
                    self.seen = seen
                    if problem == .silent { problem = nil }
                    return
                }
                tries += 1
                if tries == 3, phase == .on { problem = .silent }
            }
        }
    }

    private func forgetProof() {
        proof?.cancel()
        seen = nil
    }

    #if targetEnvironment(simulator)
    /// The simulator has no VPN. Pictures of the app are made with these values.
    func play(_ phase: Phase, at place: Place?, problem: Problem? = nil) {
        (self.phase, self.place, self.problem, hasAsked) = (phase, place, problem, phase == .moving)
        guard phase == .on, let place else { return }
        since = Date(timeIntervalSinceNow: -1934)
        history = (0..<60).map { i in
            let wave = 0.5 + 0.35 * sin(Double(i) / 5) + 0.15 * sin(Double(i) / 1.7)
            return Speed(down: wave * 6_200_000, up: (1 - wave) * 900_000)
        }
        speed = history[59]
        (received, sent) = (1_840_000_000, 96_000_000)
        seen = Seen(address: "203.0.113.24", country: place.country, delay: 46)
        (hasSecondKey, isDisguised) = (!place.isHome, Choices.shared.isDisguised && !place.isHome)
        entry = Choices.shared.isDouble(to: place) ? Place(id: "it-milan") : nil
    }
    #endif
}
