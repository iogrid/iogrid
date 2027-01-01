package io.iogrid.vpn.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import kotlin.math.PI
import kotlin.math.abs
import kotlin.math.hypot

class MotionTest {
    private val free = Free(0f, 300f, 1080f, 1400f)
    private val home = Point(41.0, 29.0)
    private val zurich = Place("ch-zurich")
    private val tokyo = Place("jp-tokyo")
    private var time = 0.0

    private fun Motion.show(place: Place?, phase: Phase, isIdle: Boolean = false, still: Boolean = false) = show(place, null, home, phase, 0.0, isIdle, still)

    private fun Motion.run(seconds: Double) {
        repeat((seconds * 60).toInt()) {
            time += 1 / 60.0
            step(time)
        }
        aim()
    }

    private fun motion(place: Place?, phase: Phase = Phase.OFF, still: Boolean = false) = Motion().apply {
        fit(free)
        show(place, phase, still = still)
        run(6.0)
    }

    private fun Motion.at(place: Place) = place.point!!.onEarth().let { Spot(x(it), y(it)) }

    @Test
    fun `the globe lies in the free part from the first picture on`() {
        val motion = Motion()
        motion.step(1.0) // before the screen has been measured
        motion.fit(Free(0f, 357f, 1078f, 1795f))
        motion.aim()
        assertEquals(357.0, motion.centerY - motion.radius, 0.5)
    }

    @Test
    fun `the chosen place comes to the front, inside the part that nothing covers`() {
        for (place in listOf(zurich, tokyo, Place("au-sydney"), Place("us-california"))) {
            val motion = motion(place)
            val at = motion.at(place)
            assertTrue(place.id, motion.z(place.point!!.onEarth()) > 0.6)
            assertTrue("${place.id} $at", at.x in 300.0..780.0 && at.y in free.top..free.bottom)
        }
    }

    @Test
    fun `it takes the shorter way round`() {
        val motion = motion(tokyo)
        val before = motion.turnY
        motion.show(Place("us-california"), Phase.OFF)
        motion.run(6.0)
        // Over the Pacific it is less than half a turn.
        assertTrue(motion.turnY - before in 0.5..PI)
    }

    @Test
    fun `while it is on, the way home comes into the picture`() {
        val away = motion(zurich)
        val on = motion(zurich, Phase.ON)
        assertTrue(on.z(home.onEarth()) > away.z(home.onEarth()))
        assertEquals(1.0, on.way, 0.0)
        assertEquals(1.0, on.warmth, 0.01)
        on.show(zurich, Phase.OFF)
        on.run(3.0)
        assertEquals(0.0, on.way, 0.0)
        assertEquals(0.0, on.warmth, 0.01)
    }

    @Test
    fun `a finger finds the light under it and no other`() {
        val motion = motion(zurich)
        val auckland = Place("nz-auckland")
        val all = listOf(zurich, auckland, Place("gb-london"))
        val at = motion.at(zurich)
        assertEquals(zurich, motion.place(all, Spot(at.x + 20, at.y - 20), 90.0))
        assertNull(motion.place(all, Spot(at.x, at.y + 400), 90.0))
        // That one is on the far side: nobody can tap it through the earth.
        assertNull(motion.place(listOf(auckland), motion.at(auckland), 90.0))
    }

    @Test
    fun `the ground stays under the finger`() {
        val motion = motion(zurich)
        val before = motion.at(zurich)
        motion.drag(60.0, 40.0)
        motion.aim()
        val after = motion.at(zurich)
        assertEquals(60.0, after.x - before.x, 25.0)
        assertEquals(40.0, after.y - before.y, 15.0)
    }

    @Test
    fun `what one lets go rolls on, and after a while the globe looks at the place again`() {
        val motion = motion(zurich)
        motion.drag(200.0, 0.0)
        motion.release(1_500.0, 0.0)
        val thrown = motion.turnY
        motion.run(1.0)
        assertTrue(motion.turnY < thrown - 0.1)
        motion.run(20.0)
        assertTrue(motion.z(zurich.point!!.onEarth()) > 0.6)
        assertTrue(motion.isCalm)
    }

    @Test
    fun `closer, and back to the whole earth`() {
        val motion = motion(zurich)
        val at = motion.at(zurich)
        motion.look(closer = true, at = at)
        motion.run(2.0)
        assertTrue(motion.isClose)
        assertEquals(2.6, motion.near, 0.02)
        val now = motion.at(zurich)
        assertTrue("$at $now", hypot(now.x - at.x, now.y - at.y) < 120)
        motion.look(closer = false)
        motion.run(2.0)
        assertEquals(1.0, motion.near, 0.02)
        assertFalse(motion.isClose)
    }

    @Test
    fun `two fingers cannot go further than that`() {
        val motion = motion(zurich)
        repeat(50) { motion.pinch(1.5, Spot(540.0, 800.0)) }
        assertEquals(4.0, motion.near, 0.0)
        repeat(50) { motion.pinch(0.5, Spot(540.0, 800.0)) }
        assertEquals(0.6, motion.near, 0.0)
    }

    @Test
    fun `without movement it is there at once`() {
        val motion = Motion()
        motion.fit(free)
        motion.show(tokyo, Phase.OFF, still = true)
        motion.step(1.0)
        motion.step(1.02)
        motion.aim()
        assertTrue(motion.z(tokyo.point!!.onEarth()) > 0.6)
        val turn = motion.turnY
        motion.step(1.04)
        assertEquals(turn, motion.turnY, 1e-9)
    }

    @Test
    fun `before anybody has chosen it turns slowly`() {
        val motion = Motion()
        motion.fit(free)
        motion.show(null, Phase.OFF, isIdle = true)
        val begun = motion.turnY
        motion.run(10.0)
        assertEquals(0.9, motion.turnY - begun, 0.05)
    }
}

class SphereTest {
    @Test
    fun `the sun stands over the middle of the day`() {
        // 21 June 2026, 12:00 UTC: over the tropic, at Greenwich.
        assertTrue(sun(1_782_043_200.0).dot(Point(23.44, 0.0).onEarth()) > 0.999)
        // 21 December 2026, 00:00 UTC: on the other side.
        assertTrue(sun(1_797_811_200.0).dot(Point(-23.44, 180.0).onEarth()) > 0.999)
    }

    @Test
    fun `an arc begins and ends on the ground and runs above it between`() {
        val from = Point(41.0, 29.0)
        val to = Point(47.4, 8.5)
        val leg = Leg.of(from.onEarth(), to.onEarth())!!
        assertEquals(1.0, leg.at(0.0).dot(from.onEarth()), 1e-9)
        assertEquals(1.0, leg.at(1.0).dot(to.onEarth()), 1e-9)
        assertTrue(length(leg.at(0.5)) > 1.07)
        // The far way around the earth stays low.
        val far = Leg.of(Point(0.0, 0.0).onEarth(), Point(0.0, 170.0).onEarth())!!
        assertEquals(1.035, length(far.at(0.5)), 1e-9)
    }

    @Test
    fun `from a place to itself there is no arc`() {
        assertNull(Leg.of(Point(50.1, 8.7).onEarth(), Point(50.1, 8.7).onEarth()))
        assertTrue(Arcs(listOf(Point(50.1, 8.7), Point(50.1, 8.7))).isEmpty)
        assertTrue(Arcs(emptyList()).isEmpty)
    }

    @Test
    fun `a way through two countries passes the first one`() {
        val stops = listOf(Point(41.0, 29.0), Point(50.1, 8.7), Point(40.0, -83.0))
        val arcs = Arcs(stops)
        listOf(0.0, 0.5, 1.0).forEachIndexed { i, t -> assertTrue(abs(arcs.at(t).dot(stops[i].onEarth()) - 1) < 1e-9) }
    }

    private fun length(p: Space) = kotlin.math.sqrt(p.dot(p))
}

class MeterTest {
    @Test
    fun `two counters become speeds`() {
        val meter = Meter()
        assertTrue(meter.add(1_000, 100, 0).isEmpty())
        assertEquals(listOf(Speed(2_000.0, 50.0)), meter.add(3_000, 150, 1_000))
        assertEquals(Speed(500.0, 0.0), meter.add(4_000, 150, 3_000).last())
    }

    @Test
    fun `a counter that begins anew is no speed below nothing`() {
        val meter = Meter()
        meter.add(5_000, 5_000, 0)
        assertEquals(Speed(), meter.add(10, 10, 1_000).last())
    }

    @Test
    fun `it keeps one minute`() {
        val meter = Meter()
        repeat(200) { meter.add(it * 100L, 0, it * 1_000L) }
        assertEquals(Meter.LENGTH, meter.history.size)
        assertTrue(meter.clear().isEmpty())
    }
}
