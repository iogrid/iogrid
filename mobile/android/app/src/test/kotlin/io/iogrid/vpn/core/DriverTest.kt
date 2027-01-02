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
import java.util.Base64

/** What happens on the way, without a phone, without a server and without waiting. */
@OptIn(ExperimentalCoroutinesApi::class)
class DriverTest {
    private val key = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="

    /** A phone, our server, and the computers at the other end. */
    private inner class World(val test: TestScope) : Ground, Wire {
        /** Everything that happened, in order. */
        val diary = mutableListOf<String>()
        /** Computers that answer. */
        val awake = mutableSetOf("ch-zurich", "fr-paris", "it-milan", "de-frankfurt")
        /** Places for which our server has a computer. */
        val named = mutableSetOf("ch-zurich", "fr-paris", "it-milan", "de-frankfurt")
        /** They answer only what does not look like a VPN. */
        var needsDisguise = false
        /** What our server calls the place, when that is not what it was asked for. */
        var says: String? = null
        var refusal: Problem? = null
        var lets = true
        /** Somebody has allowed the VPN. */
        var isAllowed = true
        /** How often our server was asked. */
        var asked = 0
        /** Why our server ends a connection that is on, and how often it was asked about one. */
        var end: Problem? = null
        var followed = 0
        override var isOnline = true
        /** Here our server names the computer of Zurich. */
        val sameAsZurich = mutableSetOf("ch-zurich")

        private val engines = mutableMapOf<Int, String>()
        private val begun = mutableMapOf<Int, Long>()
        val running get() = engines.keys.toSet()
        val settings get() = engines.values.single()

        override fun open(servers: List<String>): Int {
            if (!isAllowed) throw Trouble(Problem.NOT_ALLOWED)
            diary += "open"
            return 50
        }
        override fun protect(socket: Int): Boolean = lets.also { diary += "protect $socket" }
        override suspend fun ask(order: Order, question: String): Session {
            asked++
            refusal?.let { throw Trouble(it) }
            if (order.place !in named) throw Trouble(Problem.NOBODY_THERE)
            val number = listOf("ch-zurich", "fr-paris", "it-milan", "de-frankfurt").indexOf(order.place)
            // Another place, another computer; the same key keeps its address, as at our server.
            val place = says ?: order.place
            val theirs = if (order.place in sameAsZurich) key else Base64.getEncoder().encodeToString(ByteArray(32) { (number + 1).toByte() })
            val address = mapOf("alone" to "10.66.0.2/32", "out" to "10.66.0.3/32", "in" to "10.66.0.9/32").getValue(order.keys.publicKey)
            return Session(theirs, "203.0.113.$number:51820", address, place, if (order.place == "ch-zurich") "sealed" else "", "198.51.100.4")
        }
        override suspend fun follow(hop: Hop): Problem? = end.also { followed++ }
        override fun ended() { diary += "ended" }
        override fun clock() = test.testScheduler.currentTime
        override fun time() = 1_800_000_000 + clock() / 1000

        override fun start(descriptor: Int): Int = (running.maxOrNull() ?: 0).plus(1).also { engines[it] = ""; diary += "start $it" }
        override fun prepare(number: Int, settings: String): IntArray { engines[number] = ""; diary += "prepare"; return intArrayOf(7, 8) }
        override fun set(number: Int, settings: String): Int {
            engines[number] = settings
            begun[number] = time()
            diary += "set"
            return 0
        }
        override fun moved(number: Int) { diary += "moved" }
        override fun counters(number: Int): String {
            val settings = engines.getValue(number)
            val places = Regex("endpoint=203\\.0\\.113\\.(\\d)").findAll(settings).map { listOf("ch-zurich", "fr-paris", "it-milan", "de-frankfurt")[it.groupValues[1].toInt()] }.toList()
            val isHidden = Regex("disguise=.").containsMatchIn(settings)
            val answers = places.isNotEmpty() && places.all { it in awake } && (isHidden || !needsDisguise)
            val seconds = clock() / 1000
            // Everybody asks for something each second; only whoever is awake answers.
            if (answers) got += 1000
            sent += 500
            return "rx_bytes=$got\ntx_bytes=$sent\nlast_handshake_time_sec=${if (answers) 1_800_000_000 + seconds else 0}\n"
        }
        private var got = 0L
        private var sent = 0L
        override fun stop(number: Int) { engines.remove(number); diary += "stop $number" }
        override fun question() = "seed public"
        override fun secondKey(seed: String, sealed: String, theirs: String, mine: String): String = key.also { diary += "second $seed $sealed $mine" }
    }

    private fun order(place: String, entries: List<String>? = null, shield: Shield = Shield.OFF, isDisguised: Boolean = false) = Order(
        place, shield, "1", "c", Keys(key, if (entries == null) "alone" else "out"),
        entries?.let { Order.Entry(it, Keys(key, "in")) }, isDisguised,
    )

    private fun trial(what: suspend TestScope.(World, Driver) -> Unit) = runTest {
        val world = World(this)
        val driver = Driver(world, world, backgroundScope)
        what(world, driver)
    }

    private fun TestScope.pass(seconds: Int) {
        advanceTimeBy(seconds * 1000L)
        runCurrent()
    }

    @Test fun `it is on only when the other side has answered, and every socket is let out first`() = trial { world, driver ->
        world.awake.clear()
        driver.go(order("ch-zurich"))
        pass(1)
        assertEquals(Phase.CONNECTING, driver.report.value.phase)
        assertEquals(listOf("second seed sealed alone", "open", "start 1", "prepare", "protect 7", "protect 8", "set"), world.diary)
        world.awake += "ch-zurich"
        pass(1)
        val now = driver.report.value
        assertEquals(Phase.ON, now.phase)
        assertEquals("ch-zurich", now.place)
        assertTrue(now.hasSecondKey)
        assertNull(now.entry)
    }

    @Test fun `it keeps in mind what was asked for, whatever our server says`() = trial { world, driver ->
        world.says = "fr-paris"
        driver.go(order("ch-zurich"))
        pass(3)
        val now = driver.report.value
        assertEquals(listOf("fr-paris", "ch-zurich", "198.51.100.4"), listOf(now.place, now.goal, now.origin))
        assertEquals(Proof.FAILED, Proof.of(now, Seen("203.0.113.9", "FR", 5)))
        assertEquals(Proof.GOOD, Proof.of(now, Seen("203.0.113.9", "CH", 5)))
    }

    @Test fun `a move that fails leads back, and then the old place is what was asked for`() = trial { world, driver ->
        driver.go(order("ch-zurich"))
        pass(3)
        world.awake -= "it-milan"
        driver.go(order("it-milan"))
        pass(1)
        assertEquals(listOf(Phase.MOVING, "it-milan"), driver.report.value.run { listOf(phase, goal) })
        pass(60)
        assertEquals(listOf(Phase.ON, "ch-zurich", "ch-zurich"), driver.report.value.run { listOf(phase, goal, place) })
    }

    @Test fun `nobody speaks when Android does not let a socket out`() = trial { world, driver ->
        world.lets = false
        driver.go(order("ch-zurich"))
        pass(1)
        assertFalse("set" in world.diary)
        assertEquals(Problem.BROKEN, driver.report.value.problem)
        assertEquals(Phase.OFF, driver.report.value.phase)
    }

    @Test fun `a computer that does not answer ends the try and leaves nothing behind`() = trial { world, driver ->
        world.awake.clear()
        driver.go(order("ch-zurich"))
        pass(25)
        assertEquals(Report(place = "ch-zurich", problem = Problem.NO_ANSWER), driver.report.value)
        assertTrue(world.running.isEmpty())
        assertEquals("ended", world.diary.last())
    }

    @Test fun `offline says so at once`() = trial { world, driver ->
        world.isOnline = false
        driver.go(order("ch-zurich"))
        pass(1)
        assertEquals(Problem.OFFLINE, driver.report.value.problem)
        assertEquals(listOf("ended"), world.diary)
    }

    @Test fun `always-on goes on until somebody answers`() = trial { world, driver ->
        world.isOnline = false
        driver.go(order("ch-zurich"), stubborn = true)
        pass(20)
        assertEquals(Phase.CONNECTING, driver.report.value.phase)
        world.isOnline = true
        pass(3)
        assertEquals(Phase.ON, driver.report.value.phase)
        assertNull(driver.report.value.problem)
    }

    @Test fun `always-on begins with the nearest first computer`() = trial { world, driver ->
        driver.go(order("ch-zurich", entries = listOf("it-milan", "de-frankfurt")), stubborn = true)
        pass(3)
        assertEquals("it-milan", driver.report.value.entry)
    }

    @Test fun `it hides where the network stops a VPN`() = trial { world, driver ->
        world.needsDisguise = true
        driver.go(order("fr-paris"))
        pass(4)
        assertEquals(Phase.ON, driver.report.value.phase)
        assertTrue(driver.report.value.isDisguised)
    }

    @Test fun `to another place the tunnel stays open`() = trial { world, driver ->
        driver.go(order("ch-zurich"))
        pass(3)
        world.diary.clear()
        driver.go(order("fr-paris"))
        pass(2)
        assertEquals("fr-paris", driver.report.value.place)
        assertEquals(Phase.ON, driver.report.value.phase)
        assertEquals(listOf("prepare", "protect 7", "protect 8", "set"), world.diary)
        assertEquals(1, world.running.size)
    }

    /** Two computers give another address than one. Between two tunnels Android lets everything past for a moment. */
    @Test fun `to two computers and back the tunnel stays open, also after a kill`() = trial { world, driver ->
        driver.go(order("ch-zurich"), stubborn = true)
        pass(3)
        assertEquals(1, world.diary.count { it == "open" })
        world.diary.clear()
        for ((to, address) in listOf(order("ch-zurich", entries = listOf("de-frankfurt")) to "10.66.0.3", order("ch-zurich") to "10.66.0.2")) {
            driver.go(to)
            pass(3)
            assertEquals(Phase.ON, driver.report.value.phase)
            assertEquals(to.entry?.places?.first(), driver.report.value.entry)
            assertTrue(world.settings.startsWith("address=10.66.1.1 $address\n"))
        }
        assertFalse("open" in world.diary)
        assertEquals(1, world.running.size)
    }

    @Test fun `another name server needs a new tunnel, and the old one ends after it`() = trial { world, driver ->
        driver.go(order("ch-zurich"))
        pass(3)
        val before = driver.report.value
        world.diary.clear()
        driver.go(order("ch-zurich", shield = Shield.ADS))
        pass(2)
        assertEquals(listOf("second seed sealed alone", "open", "start 2", "stop 1", "prepare", "protect 7", "protect 8", "set"), world.diary)
        assertEquals(setOf(2), world.running)
        assertTrue(driver.report.value.received >= before.received)
        assertEquals(before.since, driver.report.value.since)
    }

    @Test fun `a place without a computer leaves everything as it was`() = trial { world, driver ->
        driver.go(order("ch-zurich"))
        pass(3)
        val settings = world.settings
        driver.go(order("us-ohio"))
        pass(1)
        val now = driver.report.value
        assertEquals(Phase.ON, now.phase)
        assertEquals("ch-zurich", now.place)
        assertEquals(Problem.NOBODY_THERE, now.problem)
        assertEquals(settings, world.settings)
    }

    @Test fun `when the computer goes away it finds another way by itself, and nothing ends`() = trial { world, driver ->
        driver.go(order("ch-zurich"))
        pass(10)
        world.awake.clear()
        pass(40)
        assertEquals(Phase.MOVING, driver.report.value.phase)
        assertFalse(driver.report.value.isAsked)
        assertEquals(1, world.running.size)
        world.awake += "ch-zurich"
        pass(40)
        assertEquals(Phase.ON, driver.report.value.phase)
        assertFalse("ended" in world.diary)
    }

    private val finals = listOf(Problem.USED_UP, Problem.STOPPED, Problem.SIGNED_OUT)

    @Test fun `used up, stopped or signed out while it is on, it goes off within a minute, says so and asks no more`() = trial { world, driver ->
        for (why in finals) {
            world.end = null
            driver.go(order("ch-zurich"))
            pass(10)
            assertEquals(Phase.ON, driver.report.value.phase)
            world.end = why
            pass(60)
            assertEquals(Report(place = "ch-zurich", arrivals = driver.report.value.arrivals, problem = why), driver.report.value)
            assertTrue(world.running.isEmpty())
            assertEquals("ended", world.diary.last())
            val asked = world.asked + world.followed
            pass(1200)
            assertEquals(asked, world.asked + world.followed)
        }
    }

    @Test fun `the same when our server says it to the search for another way`() = trial { world, driver ->
        for (why in finals) {
            world.awake += "ch-zurich"
            world.refusal = null
            driver.go(order("ch-zurich"))
            pass(10)
            world.awake.clear()
            world.refusal = why
            pass(60)
            assertEquals(listOf(Phase.OFF, why), driver.report.value.run { listOf(phase, problem) })
            assertTrue(world.running.isEmpty())
            val asked = world.asked
            pass(1200)
            assertEquals(asked, world.asked)
        }
    }

    @Test fun `our server is asked about a connection once a minute, and not while it is off`() = trial { world, driver ->
        pass(600)
        assertEquals(0, world.followed)
        driver.go(order("ch-zurich"))
        pass(600)
        assertTrue("${world.followed} times", world.followed in 9..10)
        assertEquals(Phase.ON, driver.report.value.phase)
    }

    @Test fun `when our server is silent too, that is the reason, and it goes on trying`() = trial { world, driver ->
        driver.go(order("ch-zurich"))
        pass(10)
        world.awake.clear()
        world.refusal = Problem.SERVICE_DOWN
        pass(60)
        assertEquals(Problem.SERVICE_DOWN, driver.report.value.problem)
        assertEquals(Standing.CLOSED, Standing.of(driver.report.value, null))
        // The computer is back, and our server is not: the way of before is good enough.
        world.awake += "ch-zurich"
        pass(40)
        assertEquals(Phase.ON, driver.report.value.phase)
        assertNull(driver.report.value.problem)
    }

    @Test fun `without a tunnel that Android allows there is nothing to hold`() = trial { world, driver ->
        driver.go(order("ch-zurich"))
        pass(10)
        world.isAllowed = false
        driver.torn()
        pass(30)
        assertEquals(Report(place = "ch-zurich", arrivals = 1, problem = Problem.NOT_ALLOWED), driver.report.value)
        assertEquals("ended", world.diary.last())
    }

    @Test fun `offline it says so, asks nobody and goes on by itself`() = trial { world, driver ->
        driver.go(order("ch-zurich"))
        pass(10)
        world.isOnline = false
        world.awake.clear()
        pass(1)
        // From one network to the next.
        assertNull(driver.report.value.problem)
        pass(4)
        assertEquals(Standing.OFFLINE, Standing.of(driver.report.value, null))
        val asked = world.asked
        pass(1200)
        assertEquals(asked, world.asked)
        assertEquals(Phase.ON, driver.report.value.phase)
        world.isOnline = true
        world.awake += "ch-zurich"
        pass(2)
        assertEquals(Phase.ON, driver.report.value.phase)
        assertNull(driver.report.value.problem)
        assertFalse("ended" in world.diary)
    }

    @Test fun `two countries, and the next first computer when one does not answer`() = trial { world, driver ->
        world.awake -= "it-milan"
        driver.go(order("ch-zurich", entries = listOf("us-ohio", "it-milan", "de-frankfurt")))
        pass(15)
        val now = driver.report.value
        assertEquals(Phase.ON, now.phase)
        assertEquals("de-frankfurt", now.entry)
        assertEquals("ch-zurich", now.place)
        assertTrue("second seed sealed out" in world.diary)
    }

    @Test fun `two countries are two computers`() = trial { world, driver ->
        world.sameAsZurich += "it-milan"
        driver.go(order("ch-zurich", entries = listOf("it-milan", "de-frankfurt")))
        pass(3)
        assertEquals(Phase.ON, driver.report.value.phase)
        assertEquals("de-frankfurt", driver.report.value.entry)
        world.sameAsZurich += "de-frankfurt"
        driver.go(order("ch-zurich", entries = listOf("de-frankfurt", "it-milan")))
        pass(3)
        assertEquals(Problem.NO_ENTRY, driver.report.value.problem)
    }

    @Test fun `it never goes straight on when no first computer is there`() = trial { world, driver ->
        driver.go(order("ch-zurich"))
        pass(3)
        world.named -= setOf("it-milan", "de-frankfurt")
        driver.go(order("ch-zurich", entries = listOf("it-milan", "de-frankfurt")))
        pass(3)
        assertEquals(Phase.MOVING, driver.report.value.phase)
        assertEquals(Problem.NO_ENTRY, driver.report.value.problem)
        // Nobody is at the other end, so the last computer does not see the phone.
        assertEquals("", world.settings)
        // Switched off again, and our server has no answer just then: the way of before is good enough.
        world.refusal = Problem.SERVICE_DOWN
        driver.go(order("ch-zurich"))
        pass(3)
        assertEquals(Phase.ON, driver.report.value.phase)
        assertNull(driver.report.value.entry)
    }

    @Test fun `the last order counts`() = trial { world, driver ->
        driver.go(order("ch-zurich"))
        driver.go(order("it-milan"))
        driver.go(order("fr-paris"))
        pass(3)
        assertEquals("fr-paris", driver.report.value.place)
        driver.stop()
        driver.go(order("it-milan"))
        pass(3)
        assertEquals("it-milan", driver.report.value.place)
        assertEquals(1, world.running.size)
    }

    @Test fun `a cancelled try says nothing`() = trial { world, driver ->
        world.awake.clear()
        driver.go(order("ch-zurich"))
        pass(2)
        driver.stop()
        pass(1)
        assertEquals(Report(place = "ch-zurich"), driver.report.value)
        assertTrue(world.running.isEmpty())
    }

    @Test fun `another VPN ends it cleanly`() = trial { world, driver ->
        driver.go(order("ch-zurich"))
        pass(3)
        driver.stop(Problem.TAKEN)
        pass(60)
        assertEquals(Problem.TAKEN, driver.report.value.problem)
        assertEquals(Phase.OFF, driver.report.value.phase)
        assertEquals("ended", world.diary.last())
    }

    @Test fun `another network is told to the engine`() = trial { world, driver ->
        driver.moved()
        driver.go(order("ch-zurich"))
        pass(3)
        assertFalse("moved" in world.diary)
        driver.moved()
        pass(1)
        assertTrue("moved" in world.diary)
    }

    @Test fun `after 23 hours it takes a new way before the old one ends`() = trial { world, driver ->
        driver.go(order("ch-zurich"))
        pass(3)
        world.diary.clear()
        pass(22 * 3600)
        assertFalse("set" in world.diary)
        pass(2 * 3600)
        assertEquals(1, world.diary.count { it == "set" })
        assertEquals(Phase.ON, driver.report.value.phase)
    }
}
