package io.iogrid.vpn.core

import kotlin.math.PI
import kotlin.math.abs
import kotlin.math.asin
import kotlin.math.cos
import kotlin.math.exp
import kotlin.math.hypot
import kotlin.math.max
import kotlin.math.min
import kotlin.math.sin

/** The part of the screen that nothing covers, in pixels. */
data class Free(val left: Float, val top: Float, val right: Float, val bottom: Float) {
    val width: Float get() = right - left
    val height: Float get() = bottom - top
}

/** Two numbers that belong together, such as a place on the screen. */
data class Spot(val x: Double, val y: Double)

/**
 * How the globe turns, comes closer and looks at a place: what it remembers from one picture to the next. The numbers are those of
 * the iPhone (mobile/iphone/Common/Globe.swift), so both move alike. Lengths are pixels, times seconds.
 */
class Motion {
    private var chosen: Point? = null
    private var chosenId: String? = null
    private var here: Point? = null
    private var over: Point? = null
    private var phase = Phase.OFF
    private var flow = 0.0
    private var free = Free(0f, 0f, 1f, 1f)
    private var isIdle = false
    private var still = false

    var now = 0.0
        private set

    /** The middle of the picture, in radians, and how fast it moves. */
    var turnX = 0.35
        private set
    var turnY = 0.6
        private set
    private var speedX = 0.0
    private var speedY = 0.0
    private var goal: Spot? = null
    private var zoom = 0.94

    /** How close somebody has come with two fingers: 1 is the whole earth. */
    var near = 1.0
        private set
    private var nearGoal = 1.0
    private var nearAt: Spot? = null
    private var isHeld = false
    private var isPinched = false

    /** From ice (0) to sun (1): the glow of the air. */
    var warmth = 0.0
        private set

    /** How much of the way is drawn. */
    var way = 0.0
        private set
    var sparks = 0.0
        private set

    /** Nothing moves fast: fewer pictures do, and the battery lasts longer. */
    var isCalm = false
        private set
    private var top: Double? = null
    private var touched = -100.0

    // Of the turn, for the picture that is drawn now.
    private var cosX = 1.0
    private var sinX = 0.0
    private var cosY = 1.0
    private var sinY = 0.0
    var centerX = 0.0
        private set
    var centerY = 0.0
        private set
    var radius = 1.0
        private set

    /** The radius for the whole earth, and the point of the screen that stays when somebody comes closer. */
    private val base: Double get() = max(1.0, free.width * 0.54 * zoom)
    private var middleX = 0.0
    private var middleY = 0.0

    /** Whoever looks around close up is left alone for longer. */
    private val isLeft: Boolean get() = now - touched > if (abs(near - 1) > 0.15) 40 else 9
    val isClose: Boolean get() = nearGoal > 1.5

    fun show(place: Place?, over: Place?, here: Point?, phase: Phase, flow: Double, isIdle: Boolean, still: Boolean) {
        if (place?.id != chosenId || phase != this.phase) {
            if (place?.id != chosenId) way = 0.0
            touched = -100.0
            chosenId = place?.id
            chosen = place?.point
            this.phase = phase
            face()
        }
        if (over?.point != this.over) {
            this.over = over?.point
            way = 0.0
        }
        if (here != this.here || isIdle != this.isIdle) {
            this.here = here
            this.isIdle = isIdle
            face()
        }
        this.flow = flow
        this.still = still
    }

    fun fit(free: Free) {
        if (free == this.free) return
        // The first time it lies there at once, and does not slide down from the edge.
        if (this.free.width <= 1) top = null
        this.free = free
        if (isLeft) face()
    }

    /** Looks at the chosen place; while the VPN is on, a little towards home, so that the way is in the picture. */
    private fun face() {
        val there = chosen ?: here
        if (isIdle || there == null) {
            goal = null
            return
        }
        var latitude = there.latitude
        var longitude = there.longitude
        val here = here
        if (here != null && phase != Phase.OFF) {
            var turn = here.longitude - longitude
            if (turn > 180) turn -= 360
            if (turn < -180) turn += 360
            longitude += (turn * 0.32).coerceIn(-32.0, 32.0)
            latitude += ((here.latitude - latitude) * 0.3).coerceIn(-14.0, 14.0)
        }
        // What is covered below is no place to look at.
        val hidden = asin((1 - free.height / 2 / base).coerceIn(0.0, 0.7))
        goal = Spot((latitude * PI / 180 - hidden).coerceIn(-1.0, 1.0), longitude * PI / 180)
    }

    // What fingers do.

    fun drag(x: Double, y: Double) {
        isHeld = true
        stay()
        push(x, y)
    }

    /** With the speed of the finger, in pixels a second. */
    fun release(x: Double, y: Double) {
        isHeld = false
        isPinched = false
        speedX = y / radius * 0.6
        speedY = -x / radius * 0.6
    }

    fun pinch(by: Double, at: Spot) {
        isPinched = true
        stay()
        come((near * by).coerceIn(0.6, 4.0), at)
        nearGoal = near
    }

    /** Without two fingers: closer to a point, or back to the whole earth. */
    fun look(closer: Boolean, at: Spot? = null) {
        stay()
        nearGoal = if (closer) 2.6 else 1.0
        nearAt = if (closer) at else null
    }

    /** Somebody has the globe in the hand: it does not turn by itself. */
    private fun stay() {
        touched = now
        goal = null
        speedX = 0.0
        speedY = 0.0
    }

    private fun push(x: Double, y: Double) {
        turnY -= x / radius
        turnX = (turnX + y / radius).coerceIn(-1.2, 1.2)
    }

    /** What lies under the point stays there. */
    private fun come(to: Double, at: Spot?) {
        val k = to / near
        near = to
        centerY = middleY + (centerY - middleY) * k
        radius *= k
        if (at != null) push((at.x - middleX) * (1 - k) / max(0.3, cos(turnX)), (at.y - middleY) * (1 - k))
    }

    fun step(time: Double) {
        val dt = (time - now).coerceIn(0.0, 0.05)
        now = time
        fun follow(value: Double, goal: Double, pace: Double) = value + (goal - value) * (1 - exp(-pace * dt))
        val isGoing = phase == Phase.CONNECTING || phase == Phase.MOVING
        val isOn = phase == Phase.ON || phase == Phase.MOVING
        zoom = follow(zoom, if (isOn || isGoing) 1.06 else 1.0, 2.4)
        top = top?.let { follow(it, free.top.toDouble(), 5.0) } ?: free.top.toDouble()
        warmth = follow(warmth, if (isOn) 1.0 else if (isGoing) 0.45 else 0.0, 2.2)
        way = if (isOn || isGoing) min(1.0, way + dt / if (still) 0.1 else 1.3) else max(0.0, way - dt * 2.5)
        sparks += dt * (0.18 + min(0.5, flow / 12_000_000))
        if (!isPinched && abs(nearGoal - near) > 0.001) come(follow(near, nearGoal, 6.0), nearAt)
        if (!isHeld && !isPinched && isLeft) {
            nearGoal = 1.0
            nearAt = null
        }
        isCalm = !isHeld && !isPinched && abs(nearGoal - near) < 0.01 && abs(speedX) + abs(speedY) < 0.03
        if (isHeld || isPinched) return
        if (isIdle) {
            turnX += (0.35 - turnX) * dt
            if (!still) turnY += 0.09 * dt
            return
        }
        if (goal == null && isLeft) face()
        val goal = goal
        if (goal != null) {
            // A soft spring, over the shorter way round.
            val gapX = goal.x - turnX
            var gapY = (goal.y + (if (still) 0.0 else 0.05 * sin(now * 0.3)) - turnY) % (2 * PI)
            if (gapY > PI) gapY -= 2 * PI
            if (gapY < -PI) gapY += 2 * PI
            if (still) {
                turnX += gapX
                turnY += gapY
                speedX = 0.0
                speedY = 0.0
            } else {
                speedX += (gapX * 9 - speedX * 6) * dt
                speedY += (gapY * 9 - speedY * 6) * dt
                turnX += speedX * dt
                turnY += speedY * dt
            }
        } else {
            turnX = (turnX + speedX * dt).coerceIn(-1.2, 1.2)
            turnY += speedY * dt
            val slower = exp(-1.8 * dt)
            speedX *= slower
            speedY *= slower
        }
    }

    /** Call it before a picture is drawn. */
    fun aim() {
        middleX = (free.left + free.right) / 2.0
        middleY = (free.top + free.bottom) / 2.0
        radius = base * near
        centerX = middleX
        centerY = middleY + ((top ?: free.top.toDouble()) + base - middleY) * near
        cosX = cos(turnX)
        sinX = sin(turnX)
        cosY = cos(turnY)
        sinY = sin(turnY)
    }

    // Three small calls and no object, because there are four thousand points of land in every picture.

    fun x(p: Space): Double = centerX + (p.y * cosY - p.x * sinY) * radius

    fun y(p: Space): Double = centerY - (p.z * cosX - (p.x * cosY + p.y * sinY) * sinX) * radius

    /** Towards the eye: above 0 it is on the side that one sees. */
    fun z(p: Space): Double = p.z * sinX + (p.x * cosY + p.y * sinY) * cosX

    /** The light under a finger. [reach]: how far beside it still counts. */
    fun place(among: List<Place>, at: Spot, reach: Double): Place? = among.mapNotNull { place ->
        val p = place.point?.onEarth() ?: return@mapNotNull null
        val gap = hypot(x(p) - at.x, y(p) - at.y)
        if (z(p) > 0.05 && gap < reach) place to gap else null
    }.minByOrNull { it.second }?.first
}
