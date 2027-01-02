import SwiftUI

enum Phase: Equatable { case off, connecting, on, moving, leaving }

/// The earth at night. Every light is a place where one can go out.
struct Globe: View {
    var places: [Place]
    var chosen: Place?
    /// The first computer, when the way goes through two countries.
    var over: Place?
    var here: Point?
    var phase: Phase
    /// Bytes in a second, for the sparks on the way.
    var flow: Double
    /// The part of the height that nothing covers.
    var free: ClosedRange<Double>
    /// Nobody has chosen yet: it turns slowly.
    var isIdle = false
    var pick: (Place) -> Void

    @State private var scene = GlobeScene()
    @State private var isCalm = false
    /// The system may end a gesture without a word; this goes back to false all the same.
    @GestureState private var isPinched = false
    @Environment(\.accessibilityReduceMotion) private var still
    @Environment(\.scenePhase) private var life

    var body: some View {
        TimelineView(.animation(minimumInterval: isCalm ? 1 / 30 : 1 / 120, paused: life != .active)) { time in
            Canvas { context, size in
                scene.show(places: places, chosen: chosen, over: over, here: here, phase: phase, flow: flow, free: free, isIdle: isIdle, still: still)
                scene.step(to: time.date.timeIntervalSinceReferenceDate)
                scene.draw(in: context, size: size)
            }
            .onChange(of: scene.isCalm) { isCalm = $1 }
        }
        .contentShape(Rectangle())
        .gesture(
            DragGesture(minimumDistance: 6)
                .onChanged { scene.drag(by: $0.translation) }
                .onEnded { scene.release(with: $0.velocity) }
        )
        .simultaneousGesture(
            MagnifyGesture()
                .updating($isPinched) { _, isPinched, _ in isPinched = true }
                .onChanged { scene.pinch(by: $0.magnification, at: $0.startLocation) }
        )
        .onChange(of: isPinched) { if !$1 { scene.letGo() } }
        .simultaneousGesture(SpatialTapGesture().onEnded { tap in
            if let place = scene.place(at: tap.location) { pick(place) }
        })
        .simultaneousGesture(SpatialTapGesture(count: 2).onEnded { tap in
            if scene.place(at: tap.location) == nil { scene.look(closer: !scene.isClose, at: tap.location) }
        })
        .accessibilityElement()
        .accessibilityLabel(Text("Globe with \(places.count) places"))
        .accessibilityHint(Text("The same places are in the list below."))
        .accessibilityZoomAction { scene.look(closer: $0.direction == .zoomIn) }
        #if targetEnvironment(simulator)
        .task { // for a picture, as if somebody had tapped twice
            guard UserDefaults.standard.string(forKey: "scene") == "close" else { return }
            try? await Task.sleep(for: .seconds(2.5))
            scene.look(closer: true, at: chosen.flatMap(scene.where(is:)))
        }
        #endif
    }
}

/// What the globe remembers from one picture to the next.
@MainActor
final class GlobeScene {
    private struct Spot { let place: Place, at: SIMD3<Double> }

    private static let land: [SIMD3<Double>] = {
        guard let file = Bundle.main.url(forResource: "land", withExtension: "bin"), let data = try? Data(contentsOf: file) else { return [] }
        let numbers = data.withUnsafeBytes { Array($0.bindMemory(to: Int16.self)) }
        return stride(from: 0, to: numbers.count - 1, by: 2).map { onEarth(Double(numbers[$0]) / 100, Double(numbers[$0 + 1]) / 100) }
    }()

    private var spots: [Spot] = []
    private var places: [Place] = []
    private var chosen: Place?
    private var here: Point?
    private var over: Place?
    private var phase = Phase.off
    private var flow = 0.0
    private var free = 0.0...1.0
    private var isIdle = false
    private var still = false

    private var now = 0.0
    /// The middle of the picture, in radians, and how fast it moves.
    private var turn = SIMD2(0.35, 0.6)
    private var speed = SIMD2(0.0, 0.0)
    private var goal: SIMD2<Double>?
    private var zoom = 0.94
    /// How close somebody has come with two fingers: 1 is the whole earth.
    private var near = 1.0
    private var nearGoal = 1.0
    private var nearAt: CGPoint?
    /// Where the fingers began.
    private var pinched: Double?
    /// The rest of a drag in which two fingers were down: its jumps are not meant.
    private var isStray = false
    private var warmth = 0.0
    /// How much of the way is drawn.
    private var way = 0.0
    private var sparks = 0.0
    private var dragged = CGSize.zero
    private var held = false
    /// Nothing moves fast: fewer pictures do, and the battery lasts longer.
    private(set) var isCalm = false
    private var top: Double?
    private var touched = -100.0

    /// Of turn, for the picture that is drawn now.
    private var aim = (cosX: 1.0, sinX: 0.0, cosY: 1.0, sinY: 0.0)
    private var center = CGPoint.zero
    private var radius = 1.0
    /// The radius for the whole earth, and the point of the screen that stays when somebody comes closer.
    private var base = 1.0
    private var middle = CGPoint.zero
    /// Whoever looks around close up is left alone for longer.
    private var isLeft: Bool { now - touched > (abs(near - 1) > 0.15 ? 40 : 9) }

    // MARK: what goes on

    func show(places: [Place], chosen: Place?, over: Place?, here: Point?, phase: Phase, flow: Double, free: ClosedRange<Double>, isIdle: Bool, still: Bool) {
        if places != self.places || chosen != self.chosen {
            self.places = places
            // A home shines only when somebody has chosen it: otherwise its light would lie on that of a city.
            let shown = places.filter { !$0.isHome } + [chosen].compactMap { $0 }.filter(\.isHome)
            spots = shown.compactMap { place in World.point(of: place).map { Spot(place: place, at: Self.onEarth($0.latitude, $0.longitude)) } }
        }
        if chosen != self.chosen || phase != self.phase {
            if chosen != self.chosen { way = 0 }
            touched = -100
            self.chosen = chosen
            self.phase = phase
            face()
        }
        if over != self.over {
            self.over = over
            way = 0
        }
        if self.here != here {
            self.here = here
            face()
        }
        if free != self.free || isIdle != self.isIdle {
            (self.free, self.isIdle) = (free, isIdle)
            if isLeft { face() }
        }
        (self.flow, self.still) = (flow, still)
    }

    /// Looks at the chosen place; while the VPN is on, a little towards home, so that the way is in the picture.
    private func face() {
        guard !isIdle, let there = chosen.flatMap({ World.point(of: $0) }) ?? here else { return goal = nil }
        var (latitude, longitude) = (there.latitude, there.longitude)
        if let here, phase != .off, phase != .leaving {
            var turn = here.longitude - longitude
            if turn > 180 { turn -= 360 }
            if turn < -180 { turn += 360 }
            longitude += max(-32, min(32, turn * 0.32))
            latitude += max(-14, min(14, (here.latitude - latitude) * 0.3))
        }
        // What is covered below is no place to look at.
        let hidden = asin(max(0, min(0.7, 1 - (free.upperBound - free.lowerBound) / 2 / base)))
        goal = SIMD2(max(-1.0, min(1.0, latitude * .pi / 180 - hidden)), longitude * .pi / 180)
    }

    func drag(by all: CGSize) {
        let step = CGSize(width: all.width - dragged.width, height: all.height - dragged.height)
        dragged = all
        if pinched != nil { isStray = true } else if !held { isStray = false }
        held = true
        stay()
        if !isStray { push(by: step) }
    }

    func release(with velocity: CGSize) {
        (held, dragged) = (false, .zero)
        if !isStray { speed = SIMD2(velocity.height / radius, -velocity.width / radius) * 0.6 }
    }

    func pinch(by much: Double, at point: CGPoint) {
        let start = pinched ?? near
        pinched = start
        stay()
        come(to: max(0.6, min(4, start * much)), at: point)
        nearGoal = near
    }

    func letGo() { pinched = nil }

    var isClose: Bool { nearGoal > 1.5 }

    /// Without two fingers: closer to a point, or back to the whole earth.
    func look(closer: Bool, at point: CGPoint? = nil) {
        stay()
        (nearGoal, nearAt) = closer ? (2.6, point) : (1, nil)
    }

    func `where`(is place: Place) -> CGPoint? {
        spots.first { $0.place == place }.map { project($0.at) }.map { CGPoint(x: $0.x, y: $0.y) }
    }

    /// Somebody has the globe in the hand: it does not turn by itself.
    private func stay() {
        touched = now
        goal = nil
        speed = .zero
    }

    private func push(by step: CGSize) {
        turn.y -= step.width / radius
        turn.x = max(-1.2, min(1.2, turn.x + step.height / radius))
    }

    /// What lies under the point stays there.
    private func come(to new: Double, at point: CGPoint?) {
        let k = new / near
        near = new
        center.y = middle.y + (center.y - middle.y) * k
        radius *= k
        if let point { push(by: CGSize(width: (point.x - middle.x) * (1 - k) / max(0.3, cos(turn.x)), height: (point.y - middle.y) * (1 - k))) }
    }

    func step(to time: Double) {
        let dt = min(0.05, max(0, time - now))
        now = time
        let isGoing = phase == .connecting || phase == .moving
        let isOn = phase == .on || phase == .moving
        func follow(_ value: inout Double, _ goal: Double, _ pace: Double) { value += (goal - value) * (1 - exp(-pace * dt)) }
        follow(&zoom, isOn || isGoing ? 1.06 : 1, 2.4)
        if var top { follow(&top, free.lowerBound, 5); self.top = top } else { top = free.lowerBound }
        follow(&warmth, isOn ? 1 : isGoing ? 0.45 : 0, 2.2)
        if isOn || isGoing { way = min(1, way + dt / (still ? 0.1 : 1.3)) } else { way = max(0, way - dt * 2.5) }
        sparks += dt * (0.18 + min(0.5, flow / 12_000_000))
        if pinched == nil, abs(nearGoal - near) > 0.001 {
            var next = near
            follow(&next, nearGoal, 6)
            come(to: next, at: nearAt)
        }
        if !held, pinched == nil, isLeft { (nearGoal, nearAt) = (1, nil) }
        isCalm = !held && pinched == nil && abs(nearGoal - near) < 0.01 && abs(speed.x) + abs(speed.y) < 0.03
        if held || pinched != nil { return }
        if isIdle { return turn = SIMD2(turn.x + (0.35 - turn.x) * dt, turn.y + (still ? 0 : 0.09 * dt)) }
        if goal == nil, isLeft { face() }
        if let goal {
            // A soft spring, over the shorter way round.
            var gap = SIMD2(goal.x - turn.x, (goal.y + (still ? 0 : 0.05 * sin(now * 0.3)) - turn.y).truncatingRemainder(dividingBy: 2 * .pi))
            if gap.y > .pi { gap.y -= 2 * .pi }
            if gap.y < -.pi { gap.y += 2 * .pi }
            if still { turn += gap; speed = .zero } else {
                speed += (gap * 9 - speed * 6) * dt
                turn += speed * dt
            }
        } else {
            turn += speed * dt
            turn.x = max(-1.2, min(1.2, turn.x))
            speed *= exp(-1.8 * dt)
        }
    }

    func place(at point: CGPoint) -> Place? {
        spots.compactMap { spot -> (Place, Double)? in
            let p = project(spot.at)
            let gap = hypot(p.x - point.x, p.y - point.y)
            return p.z > 0.05 && gap < 30 ? (spot.place, gap) : nil
        }.min { $0.1 < $1.1 }?.0
    }

    /// A picture that does not move, for the widget.
    func stand(over point: Point, light: Place?) {
        turn = SIMD2(point.latitude * 0.7, point.longitude) * .pi / 180
        now = Date.now.timeIntervalSinceReferenceDate
        still = true
        warmth = light == nil ? 0 : 1
        chosen = light
        spots = light.map { [Spot(place: $0, at: Self.onEarth(point.latitude, point.longitude))] } ?? []
    }

    // MARK: the picture

    private static func onEarth(_ latitude: Double, _ longitude: Double) -> SIMD3<Double> {
        let (a, b) = (latitude * .pi / 180, longitude * .pi / 180)
        return SIMD3(cos(a) * cos(b), cos(a) * sin(b), sin(a))
    }

    /// x and y on the screen, z towards the eye. More than 1 from the middle is above the ground.
    private func project(_ p: SIMD3<Double>) -> SIMD3<Double> {
        let near = p.x * aim.cosY + p.y * aim.sinY
        let right = p.y * aim.cosY - p.x * aim.sinY
        let up = p.z * aim.cosX - near * aim.sinX
        return SIMD3(center.x + right * radius, center.y - up * radius, p.z * aim.sinX + near * aim.cosX)
    }

    func draw(in context: GraphicsContext, size: CGSize) {
        base = size.width * 0.54 * zoom
        middle = CGPoint(x: size.width / 2, y: (free.lowerBound + free.upperBound) / 2)
        draw(in: context, center: CGPoint(x: middle.x, y: middle.y + ((top ?? free.lowerBound) + base - middle.y) * near), radius: base * near)
        names(in: context)
    }

    func draw(in context: GraphicsContext, center: CGPoint, radius: Double) {
        (self.center, self.radius) = (center, radius)
        aim = (cos(turn.x), sin(turn.x), cos(turn.y), sin(turn.y))
        let disc = Path(ellipseIn: CGRect(x: center.x - radius, y: center.y - radius, width: 2 * radius, height: 2 * radius))
        let glow = Color.glow(warmth)

        // The air around it.
        let air = CGRect(x: center.x - radius * 1.45, y: center.y - radius * 1.45, width: radius * 2.9, height: radius * 2.9)
        context.fill(Path(ellipseIn: air), with: .radialGradient(
            Gradient(stops: [.init(color: glow.opacity(0.26), location: 0.66), .init(color: glow.opacity(0.07), location: 0.8), .init(color: .clear, location: 1)]),
            center: center, startRadius: 0, endRadius: radius * 1.45))
        context.fill(disc, with: .radialGradient(
            Gradient(colors: [Look.now.earthNear, Look.now.earthFar]),
            center: CGPoint(x: center.x - radius * 0.35, y: center.y - radius * 0.45), startRadius: 0, endRadius: radius * 1.7))

        land(in: context)
        context.stroke(disc, with: .linearGradient(
            Gradient(colors: [glow.opacity(0.75), glow.opacity(0.08)]),
            startPoint: CGPoint(x: center.x, y: center.y - radius), endPoint: CGPoint(x: center.x, y: center.y + radius)), lineWidth: 1)
        lights(in: context)
        if way > 0 { journey(in: context) }
        home(in: context)
    }

    /// The continents, brighter where it is day at this moment.
    private func land(in context: GraphicsContext) {
        let sun = Self.sun(at: now)
        var shades = Array(repeating: Path(), count: 6)
        let dot = max(1.4, radius * 0.0215 / max(1, near).squareRoot())
        for point in Self.land {
            let p = project(point)
            guard p.z > 0.02 else { continue }
            let day = max(0, (point * sun).sum())
            let light = (0.2 + 0.8 * p.z) * (0.5 + 0.5 * min(1, day * 2.2))
            let d = dot * (0.45 + 0.55 * p.z)
            shades[min(5, Int(light * 6))].addEllipse(in: CGRect(x: p.x - d / 2, y: p.y - d / 2, width: d, height: d))
        }
        for (i, path) in shades.enumerated() {
            context.fill(path, with: .color(.ice.opacity(0.12 + 0.105 * Double(i))))
        }
    }

    private func lights(in context: GraphicsContext) {
        for (i, spot) in spots.enumerated() {
            let p = project(spot.at)
            guard p.z > 0 else { continue }
            let isChosen = spot.place == chosen
            let breath = still ? 0.5 : 0.5 + 0.5 * sin(now * 1.6 + Double(i) * 1.9)
            let size = isChosen ? 5.0 : 2.6
            let halo = isChosen ? 24 + 8 * breath : 8 + 3 * breath
            let edge = min(1, p.z * 3)
            let at = CGPoint(x: p.x, y: p.y)
            context.fill(circle(at, halo), with: .radialGradient(
                Gradient(colors: [.lamp.opacity((isChosen ? 0.6 : 0.42) * edge), .clear]), center: at, startRadius: 0, endRadius: halo))
            context.fill(circle(at, size), with: .color((isChosen ? Color.spark : Look.now.isLight ? .lamp : .lampLight).opacity(edge)))
            if isChosen, !still, phase == .connecting || phase == .moving {
                let wave = (now * 0.9).truncatingRemainder(dividingBy: 1)
                context.stroke(circle(at, 6 + 34 * wave), with: .color(.lamp.opacity((1 - wave) * edge)), lineWidth: 1.5)
            }
        }
    }

    /// Close up, every light says which place it is.
    private func names(in context: GraphicsContext) {
        guard near > 1.5 else { return }
        var context = context
        context.opacity = min(1, (near - 1.5) * 2)
        var taken: [CGRect] = []
        for spot in spots.filter({ $0.place == chosen }) + spots.filter({ $0.place != chosen }) {
            let p = project(spot.at)
            guard p.z > 0.2, free.contains(p.y), context.clipBoundingRect.minX...context.clipBoundingRect.maxX ~= p.x else { continue }
            let text = context.resolve(Text(spot.place.name).font(.footnote.weight(spot.place == chosen ? .semibold : .medium)).foregroundStyle(Color.ink))
            let size = text.measure(in: CGSize(width: 180, height: 40))
            let beside = CGRect(x: p.x + 9, y: p.y - size.height / 2, width: size.width, height: size.height)
            guard let box = [beside, beside.offsetBy(dx: -size.width - 18, dy: 0)].first(where: { box in !taken.contains { $0.intersects(box) } }) else { continue }
            taken.append(box)
            context.draw(text, in: box)
        }
    }

    private func home(in context: GraphicsContext) {
        guard let here else { return }
        let p = project(Self.onEarth(here.latitude, here.longitude))
        guard p.z > 0 else { return }
        let at = CGPoint(x: p.x, y: p.y)
        context.stroke(circle(at, 5), with: .color(Color.spark.opacity(min(1, p.z * 3))), lineWidth: 1.5)
        context.fill(circle(at, 2), with: .color(Color.spark.opacity(min(1, p.z * 3))))
    }

    /// One arc above the ground.
    private struct Leg {
        let from, to: SIMD3<Double>
        let angle, height: Double

        init?(from: SIMD3<Double>, to: SIMD3<Double>) {
            angle = acos(max(-1, min(1, (from * to).sum())))
            guard angle > 0.02 else { return nil }
            (self.from, self.to) = (from, to)
            // A way around the earth stays low: a high one would run through the words above the globe.
            height = angle < 1.6 ? 0.07 + angle * 0.1 : max(0.035, 0.23 - (angle - 1.6) * 0.4)
        }

        func at(_ t: Double) -> SIMD3<Double> {
            (from * sin((1 - t) * angle) + to * sin(t * angle)) / sin(angle) * (1 + height * sin(.pi * t))
        }
    }

    /// The way from the phone to the place, above the ground, with a spark for what is under way.
    private func journey(in context: GraphicsContext) {
        guard let here, let there = chosen.flatMap({ World.point(of: $0) }) else { return }
        let stops = [here, over?.point, there].compactMap { $0 }.map { Self.onEarth($0.latitude, $0.longitude) }
        let legs = zip(stops, stops.dropFirst()).compactMap { Leg(from: $0, to: $1) }
        guard !legs.isEmpty else { return }
        func on(_ t: Double) -> SIMD3<Double> {
            let i = min(legs.count - 1, Int(t * Double(legs.count)))
            return project(legs[i].at(t * Double(legs.count) - Double(i)))
        }
        func isSeen(_ p: SIMD3<Double>) -> Bool { p.z > 0 || hypot(p.x - center.x, p.y - center.y) > radius }
        let steps = 72
        var line = Path()
        var isDown = false
        for i in 0...Int(Double(steps) * way) {
            let p = on(Double(i) / Double(steps))
            let at = CGPoint(x: p.x, y: p.y)
            if isSeen(p) {
                if isDown { line.addLine(to: at) } else { line.move(to: at) }
                isDown = true
            } else { isDown = false }
        }
        let (from, to) = (on(0), on(1))
        let shade = GraphicsContext.Shading.linearGradient(
            Gradient(colors: [Color.spark.opacity(0.75), .lamp]), startPoint: CGPoint(x: from.x, y: from.y), endPoint: CGPoint(x: to.x, y: to.y))
        context.stroke(line, with: .color(.lamp.opacity(0.22)), style: StrokeStyle(lineWidth: 7, lineCap: .round, lineJoin: .round))
        context.stroke(line, with: shade, style: StrokeStyle(lineWidth: 2, lineCap: .round, lineJoin: .round))
        guard phase == .on, way >= 1, !still else { return }
        for i in 0..<4 {
            var t = (sparks + Double(i) / 4).truncatingRemainder(dividingBy: 1)
            if i % 2 == 1 { t = 1 - t }
            let p = on(t)
            guard isSeen(p) else { continue }
            let at = CGPoint(x: p.x, y: p.y)
            context.fill(circle(at, 7), with: .radialGradient(Gradient(colors: [Color.spark.opacity(0.8), .clear]), center: at, startRadius: 0, endRadius: 7))
            context.fill(circle(at, 1.8), with: .color(.spark))
        }
    }

    private func circle(_ at: CGPoint, _ r: Double) -> Path { Path(ellipseIn: CGRect(x: at.x - r, y: at.y - r, width: 2 * r, height: 2 * r)) }

    /// Where the sun stands, good to about a degree.
    static func sun(at time: Double) -> SIMD3<Double> {
        let date = Date(timeIntervalSinceReferenceDate: time)
        let days = date.timeIntervalSince1970 / 86400
        let year = 2 * Double.pi * (days - 79.3).truncatingRemainder(dividingBy: 365.2422) / 365.2422
        return onEarth(23.44 * sin(year), 180 - days.truncatingRemainder(dividingBy: 1) * 360)
    }
}
