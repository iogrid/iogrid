package io.iogrid.vpn.core

import kotlin.math.PI
import kotlin.math.acos
import kotlin.math.cos
import kotlin.math.max
import kotlin.math.sin

/** A point in space; the earth has the radius 1. */
data class Space(val x: Double, val y: Double, val z: Double) {
    operator fun plus(other: Space) = Space(x + other.x, y + other.y, z + other.z)
    operator fun times(by: Double) = Space(x * by, y * by, z * by)
    fun dot(other: Space): Double = x * other.x + y * other.y + z * other.z
}

fun Point.onEarth(): Space {
    val a = latitude * PI / 180
    val b = longitude * PI / 180
    return Space(cos(a) * cos(b), cos(a) * sin(b), sin(a))
}

/** Where the sun stands, good to about a degree. [time] is in seconds since 1970. */
fun sun(time: Double): Space {
    val days = time / 86_400
    val year = 2 * PI * ((days - 79.3) % 365.2422) / 365.2422
    return Point(23.44 * sin(year), 180 - (days % 1) * 360).onEarth()
}

/** One arc above the ground. */
class Leg private constructor(private val from: Space, private val to: Space, private val angle: Double) {
    // A way around the earth stays low: a high one would run through the words above the globe.
    private val height = if (angle < 1.6) 0.07 + angle * 0.1 else max(0.035, 0.23 - (angle - 1.6) * 0.4)

    fun at(t: Double): Space = (from * sin((1 - t) * angle) + to * sin(t * angle)) * ((1 + height * sin(PI * t)) / sin(angle))

    companion object {
        /** null: the two are as good as one. */
        fun of(from: Space, to: Space): Leg? {
            val angle = acos(from.dot(to).coerceIn(-1.0, 1.0))
            return if (angle > 0.02 && sin(angle) > 1e-6) Leg(from, to, angle) else null
        }
    }
}

/** The whole way over its stops, with t from 0 to 1. */
class Arcs(stops: List<Point>) {
    private val legs = stops.map { it.onEarth() }.zipWithNext().mapNotNull { (from, to) -> Leg.of(from, to) }
    val isEmpty: Boolean get() = legs.isEmpty()

    fun at(t: Double): Space {
        val i = (t * legs.size).toInt().coerceIn(0, legs.size - 1)
        return legs[i].at(t * legs.size - i)
    }
}
