package io.iogrid.vpn.core

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** When something falls: how long the phone is in the open, and what the app says of it. */
@OptIn(ExperimentalCoroutinesApi::class)
class HoldTest {
    private val key = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="

    private inner class World(val test: TestScope) : Ground, Wire {
        /** What happened, with the second. */
        val diary = mutableListOf<String>()
        /** The computers at the other end answer. */
        var isAwake = true
        var refusal: Problem? = null
        /** The engine has closed itself: the number is still there, and its report names nobody. */
        var isDead = false
        var starts = true
        /** Android has a tunnel. */
        var isOpen = false
        private var open = 0L
        private var at = 0L
        private val engines = mutableMapOf<Int, String>()
        private var count = 0
        private var got = 0L
        private var sent = 0L

        fun times(what: String) = diary.count { it.endsWith(what) }
        private fun note(what: String) { diary += "${clock() / 1000}s $what" }
        fun tunnel(now: Boolean) {
            if (!isOpen) open += clock() - at
            at = clock()
            isOpen = now
        }
        /** Seconds without a tunnel. */
        fun inTheOpen(): Long { tunnel(isOpen); return open / 1000 }

        override fun open(address: String, servers: List<String>): Int { note("open"); tunnel(true); isDead = false; return 50 }
        override fun protect(socket: Int) = true
        override suspend fun ask(order: Order, question: String): Session {
            refusal?.let { throw Trouble(it) }
            return Session(key, "203.0.113.1:51820", if (order.keys.publicKey == "alone") "10.66.0.2/32" else "10.66.0.9/32", order.place, "")
        }
        override fun ended() { note("ended") }
        override var isOnline = true
        override fun clock() = test.testScheduler.currentTime
        override fun time() = 1_800_000_000 + clock() / 1000
        override fun start(descriptor: Int): Int {
            // The descriptor belongs to the engine, also when it fails: it closes it, and Android takes the tunnel away.
            if (!starts) { note("start fails"); tunnel(false); return -1 }
            engines[++count] = ""
            return count
        }
        override fun prepare(number: Int, settings: String): IntArray? { engines[number] = ""; return if (isDead) null else intArrayOf(7) }
        override fun set(number: Int, settings: String): Int { engines[number] = settings; return 0 }
        override fun moved(number: Int) = Unit
        override fun counters(number: Int): String {
            if (isDead || engines[number].isNullOrEmpty()) return ""
            if (isAwake) got += 1000
            sent += 500
            return "rx_bytes=$got\ntx_bytes=$sent\nlast_handshake_time_sec=${if (isAwake) time() else 0}\n"
        }
        override fun stop(number: Int) { engines.remove(number); note("stop"); if (engines.isEmpty()) tunnel(false) }
        override fun question() = "seed public"
        override fun secondKey(seed: String, sealed: String, theirs: String, mine: String) = key
    }

    private fun order(place: String, entries: List<String>? = null) =
        Order(place, Shield.OFF, "1", "c", Keys(key, if (entries == null) "alone" else "out"), entries?.let { Order.Entry(it, Keys(key, "in")) })

    private fun trial(what: suspend TestScope.(World, Driver) -> Unit) = runTest {
        val world = World(this)
        what(world, Driver(world, world, backgroundScope))
    }

    private fun TestScope.pass(seconds: Int) { advanceTimeBy(seconds * 1000L); runCurrent() }

    /** On, and the clock of the open seconds begins. */
    private fun TestScope.on(world: World, driver: Driver): Long {
        driver.go(order("ch-zurich"))
        pass(10)
        assertEquals(Phase.ON, driver.report.value.phase)
        assertTrue(driver.report.value.holds)
        world.diary.clear()
        return world.inTheOpen()
    }

    // The tunnel is gone under WireGuard.

    @Test fun `an engine that has closed itself is missed within a second`() = trial { world, driver ->
        val before = on(world, driver)
        world.tunnel(false)
        world.isDead = true
        pass(2)
        assertTrue(world.isOpen)
        assertTrue(world.inTheOpen() - before <= 1)
        pass(10)
        assertEquals(Phase.ON, driver.report.value.phase)
        assertEquals(1, world.times("open"))
    }

    @Test fun `it does not say that it is on while the tunnel cannot be opened again`() = trial { world, driver ->
        on(world, driver)
        world.tunnel(false)
        world.isDead = true
        world.starts = false
        pass(60)
        assertEquals(Phase.MOVING, driver.report.value.phase)
        assertFalse(driver.report.value.holds)
        world.starts = true
        // The phone is closed first. The next look for a way has its pause.
        pass(5)
        assertTrue(driver.report.value.holds)
        assertTrue(world.isOpen)
        pass(25)
        assertEquals(Phase.ON, driver.report.value.phase)
    }

    @Test fun `a tunnel that Android has taken away is opened again at once`() = trial { world, driver ->
        on(world, driver)
        world.tunnel(false)
        // WireGuard itself notices nothing: its sockets are outside, and the computer answers them.
        driver.torn()
        pass(0)
        assertTrue(world.isOpen)
        assertEquals(Phase.MOVING, driver.report.value.phase)
        pass(10)
        assertEquals(Phase.ON, driver.report.value.phase)
    }

    @Test fun `it is opened again also while nobody is at the other end`() = trial { world, driver ->
        on(world, driver)
        world.isAwake = false
        world.refusal = Problem.SERVICE_DOWN
        pass(40)
        assertEquals(Phase.MOVING, driver.report.value.phase)
        world.tunnel(false)
        driver.torn()
        pass(0)
        assertTrue(world.isOpen)
    }

    @Test fun `a change whose engine does not start leaves no open phone behind`() = trial { world, driver ->
        val before = on(world, driver)
        // "Extra privacy" has another address, so another tunnel. Android takes the old one away as soon as there is the new one.
        world.starts = false
        driver.go(order("ch-zurich", entries = listOf("de-frankfurt")))
        pass(1)
        assertEquals(Phase.MOVING, driver.report.value.phase)
        assertEquals(Problem.BROKEN, driver.report.value.problem)
        assertFalse(driver.report.value.holds)
        world.starts = true
        pass(5)
        assertTrue(world.isOpen)
        assertTrue(world.inTheOpen() - before <= 5)
        driver.go(order("ch-zurich"))
        pass(5)
        assertEquals(Phase.ON, driver.report.value.phase)
        assertNull(driver.report.value.problem)
        assertTrue(world.isOpen)
    }
}
