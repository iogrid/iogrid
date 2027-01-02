package io.iogrid.vpn.core

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.Job
import kotlinx.coroutines.cancel
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.util.Base64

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

        override fun open(servers: List<String>): Int { note("open"); tunnel(true); isDead = false; return 50 }
        override fun protect(socket: Int) = true
        override suspend fun ask(order: Order, question: String): Session {
            refusal?.let { throw Trouble(it) }
            val theirs = Base64.getEncoder().encodeToString(ByteArray(32) { order.place[0].code.toByte() })
            return Session(theirs, "203.0.113.1:51820", if (order.keys.publicKey == "alone") "10.66.0.2/32" else "10.66.0.9/32", order.place, "")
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

    // After a kill nobody is there to press the button.

    @Test fun `while our server is silent the phone is closed after a kill`() = trial { world, driver ->
        world.refusal = Problem.SERVICE_DOWN
        driver.go(order("ch-zurich"), stubborn = true)
        pass(600)
        assertEquals(0, world.inTheOpen())
        assertEquals(1, world.times("open"))
        assertEquals(Report(Phase.CONNECTING, "ch-zurich", "ch-zurich", holds = true, problem = Problem.SERVICE_DOWN), driver.report.value)
        world.refusal = null
        pass(25)
        assertEquals(Phase.ON, driver.report.value.phase)
        assertEquals(0, world.inTheOpen())
    }

    @Test fun `a computer that does not answer does not open the phone`() = trial { world, driver ->
        world.isAwake = false
        driver.go(order("ch-zurich"), stubborn = true)
        pass(600)
        assertEquals(0, world.inTheOpen())
        assertEquals(Problem.NO_ANSWER, driver.report.value.problem)
    }

    @Test fun `another order after a kill does not open the phone either`() = trial { world, driver ->
        world.isAwake = false
        driver.go(order("ch-zurich"), stubborn = true)
        pass(30)
        driver.go(order("fr-paris"))
        pass(60)
        assertEquals(0, world.inTheOpen())
        driver.stop()
        pass(1)
        assertFalse(world.isOpen)
        assertEquals(Phase.OFF, driver.report.value.phase)
    }

    @Test fun `after a kill a used up share is said, and the phone stays closed until somebody ends it`() = trial { world, driver ->
        world.refusal = Problem.SHARE_USED
        driver.go(order("ch-zurich"), stubborn = true)
        pass(600)
        assertEquals(Report(Phase.CONNECTING, "ch-zurich", "ch-zurich", holds = true, problem = Problem.SHARE_USED), driver.report.value)
        assertEquals(0, world.inTheOpen())
        driver.stop()
        pass(1)
        assertFalse(world.isOpen)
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

    @Test fun `who changes what is blocked reads that the phone is open for a moment, and who changes the place does not`() = trial { world, driver ->
        on(world, driver)
        world.isAwake = false
        driver.go(order("it-milan"))
        pass(1)
        assertEquals(Standing.MOVING, Standing.of(driver.report.value, null))
        world.isAwake = true
        pass(5)
        world.isAwake = false
        driver.go(order("it-milan").copy(shield = Shield.ADS))
        pass(1)
        assertEquals(Standing.CHANGING, Standing.of(driver.report.value, null))
        world.isAwake = true
        pass(5)
        assertEquals(Standing.CHECKING, Standing.of(driver.report.value, null))
    }

    /** Android can end the service between an order to stop and the thread that carries it out. */
    @Test fun `no engine goes on when the service has ended`() = runTest {
        val world = World(this)
        val service = CoroutineScope(coroutineContext + Job())
        val driver = Driver(world, world, service)
        on(world, driver)
        driver.stop()
        service.cancel()
        driver.end()
        pass(1)
        assertEquals(1, world.times("stop"))
        assertFalse(world.isOpen)
    }

    @Test fun `a change whose engine does not start leaves no open phone behind`() = trial { world, driver ->
        val before = on(world, driver)
        // Other name servers need another tunnel. Android takes the old one away as soon as there is the new one.
        world.starts = false
        driver.go(order("ch-zurich").copy(shield = Shield.ADS))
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
