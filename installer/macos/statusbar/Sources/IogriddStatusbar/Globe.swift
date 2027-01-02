// The earth at night, as the iPhone app shows it (mobile/iphone/Common/Globe.swift), smaller: it turns to the place,
// lights up and draws the way. Every light is a place where one can go out. land.bin is the same file as there.

import SwiftUI

struct Globe: View {
    let places: [Place]
    let chosen: Place?
    let here: Point?
    let isOn: Bool
    let isGoing: Bool
    let look: Look
    /// For a picture: everything is where it ends.
    var stands = false
    let pick: (Place) -> Void

    @State private var scene = GlobeScene()
    @Environment(\.accessibilityReduceMotion) private var still

    var body: some View {
        TimelineView(.animation(minimumInterval: 1 / 30, paused: stands)) { time in
            Canvas { context, size in
                scene.places = places
                scene.look = look
                scene.aim(at: chosen, from: here, isOn: isOn, isGoing: isGoing)
                scene.step(to: time.date.timeIntervalSinceReferenceDate, atOnce: stands || still)
                scene.draw(in: context, size: size)
            }
        }
        .contentShape(Rectangle())
        .gesture(SpatialTapGesture().onEnded { click in
            if let place = scene.place(at: click.location) { pick(place) }
        })
        // The list below has the same places.
        .accessibilityHidden(true)
    }
}

/// What the globe remembers from one picture to the next.
final class GlobeScene {
    private static let land: [SIMD3<Double>] = {
        let bytes = PackageResources.land_bin
        func number(_ i: Int) -> Double { Double(Int16(truncatingIfNeeded: Int(bytes[i]) | Int(bytes[i + 1]) << 8)) / 100 }
        return stride(from: 0, to: bytes.count - 3, by: 4).map { onEarth(Point(latitude: number($0), longitude: number($0 + 2))) }
    }()

    var places: [Place] = []
    var look = Look.dark
    private var chosen: Place?
    private var here: Point?
    private var isOn = false
    private var isGoing = false

    private var now = 0.0
    /// The middle of the picture, in radians.
    private var turn = SIMD2(0.4, 0.3)
    private var speed = SIMD2(0.0, 0.0)
    private var warmth = 0.0
    /// How much of the way is drawn.
    private var way = 0.0
    private var sparks = 0.0

    private var center = CGPoint.zero
    private var radius = 1.0
    private var facing = (cosX: 1.0, sinX: 0.0, cosY: 1.0, sinY: 0.0)

    func aim(at chosen: Place?, from here: Point?, isOn: Bool, isGoing: Bool) {
        if chosen != self.chosen { way = 0 }
        (self.chosen, self.here, self.isOn, self.isGoing) = (chosen, here, isOn, isGoing)
    }

    /// Towards the place, and on the way a little towards home, so that the way is in the picture.
    private var goal: SIMD2<Double>? {
        guard let there = chosen?.point ?? here else { return nil }
        var (north, east) = (there.latitude, there.longitude)
        if let here, isOn || isGoing {
            let gap = (here.longitude - east + 540).truncatingRemainder(dividingBy: 360) - 180
            east += max(-32, min(32, gap * 0.32))
            north += max(-14, min(14, (here.latitude - north) * 0.3))
        }
        // Only the upper half is to be seen.
        return SIMD2(max(-1, min(1, north * .pi / 180 - 0.5)), east * .pi / 180)
    }

    func step(to time: Double, atOnce: Bool) {
        let dt = min(0.05, max(0, time - now))
        now = time
        func follow(_ value: inout Double, _ goal: Double, _ pace: Double) { value = atOnce ? goal : value + (goal - value) * (1 - exp(-pace * dt)) }
        follow(&warmth, isOn ? 1 : isGoing ? 0.45 : 0, 2.2)
        way = isOn || isGoing ? (atOnce ? 1 : min(1, way + dt / 1.3)) : (atOnce ? 0 : max(0, way - dt * 2.5))
        sparks += dt * 0.2
        guard let goal else { return turn.y += atOnce ? 0 : 0.09 * dt }
        if atOnce { return turn = goal }
        // A soft spring, over the shorter way round.
        var gap = SIMD2(goal.x - turn.x, (goal.y + 0.05 * sin(now * 0.3) - turn.y).truncatingRemainder(dividingBy: 2 * .pi))
        if gap.y > .pi { gap.y -= 2 * .pi }
        if gap.y < -.pi { gap.y += 2 * .pi }
        speed += (gap * 9 - speed * 6) * dt
        turn += speed * dt
    }

    func place(at point: CGPoint) -> Place? {
        places.compactMap { place -> (Place, Double)? in
            guard let on = place.point else { return nil }
            let p = project(Self.onEarth(on))
            let gap = hypot(p.x - point.x, p.y - point.y)
            return p.z > 0.05 && gap < 16 ? (place, gap) : nil
        }.min { $0.1 < $1.1 }?.0
    }

    private static func onEarth(_ point: Point) -> SIMD3<Double> {
        let (a, b) = (point.latitude * .pi / 180, point.longitude * .pi / 180)
        return SIMD3(cos(a) * cos(b), cos(a) * sin(b), sin(a))
    }

    /// x and y in the picture, z towards the eye. More than 1 from the middle is above the ground.
    private func project(_ p: SIMD3<Double>) -> SIMD3<Double> {
        let near = p.x * facing.cosY + p.y * facing.sinY
        let right = p.y * facing.cosY - p.x * facing.sinY
        let up = p.z * facing.cosX - near * facing.sinX
        return SIMD3(center.x + right * radius, center.y - up * radius, p.z * facing.sinX + near * facing.cosX)
    }

    func draw(in context: GraphicsContext, size: CGSize) {
        radius = min(size.width * 0.56, size.height * 0.62)
        center = CGPoint(x: size.width / 2, y: radius + 46)
        facing = (cos(turn.x), sin(turn.x), cos(turn.y), sin(turn.y))
        let disc = Path(ellipseIn: CGRect(x: center.x - radius, y: center.y - radius, width: 2 * radius, height: 2 * radius))
        let glow = look.glow(warmth)

        // The air around it.
        context.fill(circle(center, radius * 1.45), with: .radialGradient(
            Gradient(stops: [.init(color: glow.opacity(0.3), location: 0.66), .init(color: glow.opacity(0.08), location: 0.8), .init(color: glow.opacity(0), location: 1)]),
            center: center, startRadius: 0, endRadius: radius * 1.45))
        context.fill(disc, with: .radialGradient(
            Gradient(colors: [look.earthNear, look.earthFar]),
            center: CGPoint(x: center.x - radius * 0.35, y: center.y - radius * 0.45), startRadius: 0, endRadius: radius * 1.7))
        ground(in: context)
        context.stroke(disc, with: .linearGradient(
            Gradient(colors: [glow.opacity(0.75), glow.opacity(0.08)]),
            startPoint: CGPoint(x: center.x, y: center.y - radius), endPoint: CGPoint(x: center.x, y: center.y + radius)), lineWidth: 1)
        lights(in: context)
        if way > 0 { journey(in: context) }
        if let here {
            let p = project(Self.onEarth(here))
            if p.z > 0 {
                let at = CGPoint(x: p.x, y: p.y)
                context.stroke(circle(at, 4.5), with: .color(look.spark.opacity(min(1, p.z * 3))), lineWidth: 1.5)
                context.fill(circle(at, 1.8), with: .color(look.spark.opacity(min(1, p.z * 3))))
            }
        }
    }

    private func ground(in context: GraphicsContext) {
        var shades = Array(repeating: Path(), count: 6)
        let dot = max(1.3, radius * 0.0215)
        for point in Self.land {
            let p = project(point)
            guard p.z > 0.02 else { continue }
            let d = dot * (0.45 + 0.55 * p.z)
            shades[min(5, Int((0.2 + 0.7 * p.z) * 6))].addEllipse(in: CGRect(x: p.x - d / 2, y: p.y - d / 2, width: d, height: d))
        }
        for (i, path) in shades.enumerated() {
            context.fill(path, with: .color(look.ice.opacity(0.12 + 0.105 * Double(i))))
        }
    }

    private func lights(in context: GraphicsContext) {
        for (i, place) in places.enumerated() {
            guard let point = place.point else { continue }
            let p = project(Self.onEarth(point))
            guard p.z > 0 else { continue }
            let isChosen = place == chosen
            let breath = 0.5 + 0.5 * sin(now * 1.6 + Double(i) * 1.9)
            let halo = isChosen ? 20 + 6 * breath : 7 + 2.5 * breath
            let edge = min(1, p.z * 3)
            let at = CGPoint(x: p.x, y: p.y)
            context.fill(circle(at, halo), with: .radialGradient(
                Gradient(colors: [look.lamp.opacity((isChosen ? 0.6 : 0.42) * edge), look.lamp.opacity(0)]), center: at, startRadius: 0, endRadius: halo))
            context.fill(circle(at, isChosen ? 4 : 2.2), with: .color((isChosen ? look.spark : look.lampLight).opacity(edge)))
            if isChosen, isGoing {
                let wave = (now * 0.9).truncatingRemainder(dividingBy: 1)
                context.stroke(circle(at, 5 + 28 * wave), with: .color(look.lamp.opacity((1 - wave) * edge)), lineWidth: 1.5)
            }
        }
    }

    /// The way to the place, above the ground, with a spark for what is under way.
    private func journey(in context: GraphicsContext) {
        guard let here, let there = chosen?.point else { return }
        let (from, to) = (Self.onEarth(here), Self.onEarth(there))
        let angle = acos(max(-1, min(1, (from * to).sum())))
        guard angle > 0.02 else { return }
        let height = angle < 1.6 ? 0.07 + angle * 0.1 : max(0.035, 0.23 - (angle - 1.6) * 0.4)
        func on(_ t: Double) -> SIMD3<Double> {
            project((from * sin((1 - t) * angle) + to * sin(t * angle)) / sin(angle) * (1 + height * sin(.pi * t)))
        }
        func isSeen(_ p: SIMD3<Double>) -> Bool { p.z > 0 || hypot(p.x - center.x, p.y - center.y) > radius }
        var line = Path()
        var isDown = false
        for i in 0...Int(64 * way) {
            let p = on(Double(i) / 64)
            guard isSeen(p) else { isDown = false; continue }
            let at = CGPoint(x: p.x, y: p.y)
            if isDown { line.addLine(to: at) } else { line.move(to: at) }
            isDown = true
        }
        let (start, end) = (on(0), on(1))
        let shade = GraphicsContext.Shading.linearGradient(
            Gradient(colors: [look.spark.opacity(0.75), look.lamp]), startPoint: CGPoint(x: start.x, y: start.y), endPoint: CGPoint(x: end.x, y: end.y))
        context.stroke(line, with: .color(look.lamp.opacity(0.22)), style: StrokeStyle(lineWidth: 6, lineCap: .round, lineJoin: .round))
        context.stroke(line, with: shade, style: StrokeStyle(lineWidth: 2, lineCap: .round, lineJoin: .round))
        guard isOn, way >= 1 else { return }
        for i in 0..<4 {
            var t = (sparks + Double(i) / 4).truncatingRemainder(dividingBy: 1)
            if i % 2 == 1 { t = 1 - t }
            let p = on(t)
            guard isSeen(p) else { continue }
            context.fill(circle(CGPoint(x: p.x, y: p.y), 1.7), with: .color(look.spark))
        }
    }

    private func circle(_ at: CGPoint, _ r: Double) -> Path { Path(ellipseIn: CGRect(x: at.x - r, y: at.y - r, width: 2 * r, height: 2 * r)) }
}
