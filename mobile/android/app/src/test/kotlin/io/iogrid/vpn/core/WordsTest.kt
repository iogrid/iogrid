package io.iogrid.vpn.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import java.time.Instant
import kotlin.math.abs

/** The same questions as in mobile/iphone/tests/main.swift: both apps understand our server alike. */
class WordsTest {
    private val zurich = Place("ch-zurich")
    private val dubai = Point(25.3, 55.3)

    // Places

    @Test fun `a known place has its city, country and point`() {
        assertEquals("Zurich", zurich.city)
        assertEquals("CH", zurich.country)
        assertTrue(abs(dubai.distance(zurich.point!!) - 4760) < 30)
        assertTrue(dubai.distance(dubai) < 1)
    }

    @Test fun `a place that is younger than the app has a name, a flag and no point`() {
        val young = Place("pt-vila-nova")
        assertEquals("Vila Nova", young.name)
        assertEquals("\uD83C\uDDF5\uD83C\uDDF9", young.flag)
        assertNull(young.point)
    }

    @Test fun `every large crossing is a known place`() = assertTrue(Place.HUBS.all { Place.isKnown(it) && Place.of(it) != null })

    /** Whoever runs a computer writes its place himself, and a website says T1 for an address of the network Tor. */
    @Test fun `a country that is none ends nothing`() {
        for (none in listOf("T1", "1X", "", "xx1", "Ç1", "--")) {
            assertEquals(none, Place.countryName(none))
            assertEquals("\uD83C\uDF10", Place.flag(none))
        }
        val odd = listOf("1x-hello", "ch_zurich", "CH-Zurich", "c", "", "ch-", "ch-zürich", "ch-zurich\n", "zz-" + "a".repeat(80)).map(::Place)
        assertEquals(odd.size, odd.sortedWith(compareBy({ it.countryName }, { it.name })).size)
        assertEquals("", odd.first().country)
    }

    @Test fun `both apps know the same places`() {
        val swift = File("../../iphone").walk().filter { it.extension == "swift" }.map { it.readText() }.first { "static let known" in it }
        val theirs = Regex("\"([a-z]{2}-[a-z-]+)\": *\\(?").findAll(swift.substringAfter("static let known")).map { it.groupValues[1] }.toSet()
        assertTrue("found ${theirs.size}", theirs.size > 30)
        assertEquals(emptyList<String>(), theirs.filterNot(Place.isKnown))
    }

    private val near = listOf("it-milan", "de-frankfurt", "jp-tokyo", "ch-zurich", "sg-singapore", "zz-nowhere").map(::Place)
    private val muscat = Point(23.6, 58.6)

    @Test fun `in at large crossings near the phone, and never in the country where one goes out`() {
        val ohio = Place.entries(near, Place("us-ohio"), muscat).map { it.id }
        assertEquals(listOf("it-milan", "de-frankfurt", "sg-singapore", "jp-tokyo", "se-stockholm", "fr-paris"), ohio)
        assertEquals(6, Place.entries(emptyList(), Place("us-ohio"), muscat).size)
        assertFalse(Place.entries(near, Place("it-milan"), muscat).any { it.country == "IT" })
        assertEquals("jp-tokyo", Place.entries(near, Place("kr-seoul"), null).first().id)
    }

    @Test fun `it suggests the nearest large crossing`() {
        assertEquals("it-milan", near.suggested(muscat)?.id)
        assertEquals("de-frankfurt", near.suggested(muscat, besides = Place("it-milan"))?.id)
        assertNull(emptyList<Place>().suggested(muscat))
    }

    @Test fun `a search finds cities without accents, and countries by two letters`() {
        val all = listOf("br-sao-paulo", "ch-zurich", "us-ohio").map(::Place)
        assertEquals(listOf("br-sao-paulo"), all.search("sao").map { it.id })
        assertEquals(listOf("ch-zurich"), all.search(" CH ").map { it.id })
        assertEquals(all, all.search(" "))
        assertTrue(all.search("xyz").isEmpty())
    }

    @Test fun `the clock says roughly where the phone is`() {
        val zones = Zones(File("../../iphone/Common/zones.txt").readText())
        assertEquals(Point(23.6, 58.6), zones.here("Asia/Muscat", ""))
        assertTrue(zones.here("Nowhere/City", "CH")!!.distance(zurich.point!!) < 100)
        assertNull(zones.here("Nowhere/City", "??"))
    }

    // Our server

    private val yes = """{"session_id":"s","peer_public_key":"k","peer_endpoint":"203.0.113.7:51820","customer_inner_cidr":"10.66.1.2/32","region":"ch-zurich"}"""

    private fun problem(text: String, status: Int) = runCatching { Coordinator.session(Answer(status, text)) }.exceptionOrNull()?.let(Problem::of)

    @Test fun `it reads the way that our server names`() {
        assertEquals(Session("k", "203.0.113.7:51820", "10.66.1.2/32", "ch-zurich", ""), Coordinator.session(Answer(201, yes)))
        assertEquals("198.51.100.4", Coordinator.session(Answer(201, yes.replace("{", """{"your_address":"198.51.100.4","""))).origin)
        assertEquals(Problem.NOBODY_THERE, problem(yes.replace("203.0.113.7:51820", ""), 201))
    }

    @Test fun `an answer writes no line of its own into the settings of the engine`() {
        assertEquals(Problem.SERVICE_DOWN, problem(yes.replace("51820", """51820\nlisten_port=9"""), 201))
        assertEquals(Problem.SERVICE_DOWN, problem(yes.replace("/32", """/32\nlisten_port=9"""), 201))
    }

    @Test fun `an answer that makes no sense is an answer like any other`() {
        val texts = listOf(
            "", "null", "[]", "<html>", "{", """{"regions":5}""", """{"regions":[5,null,{"region":5,"healthy_providers":"x"}]}""",
            """{"peer_public_key":{},"peer_endpoint":[],"customer_inner_cidr":7}""",
        )
        for (text in texts) for (status in listOf(200, 301, 403, 429, 503)) {
            for (read in listOf<(Answer) -> Any?>(Coordinator::session, Coordinator::places, Coordinator::plan)) {
                val error = runCatching { read(Answer(status, text)) }.exceptionOrNull()
                assertTrue("$status $text: $error", error == null || error is Trouble)
            }
        }
    }

    private val MANY = """{"code":"too_many_new","message":"x"}"""

    @Test fun `every no of our server has its words`() {
        assertEquals(Problem.NOBODY_THERE, problem("""{"code":"no_provider","message":"x"}""", 503))
        assertEquals(Problem.NOBODY_THERE, problem("""{"error":"no_peer_available","retry_after_sec":5}""", 503))
        assertEquals(Problem.SERVICE_DOWN, problem("""{"code":"unavailable","message":"x"}""", 503))
        assertEquals(Problem.SERVICE_DOWN, problem("no available server", 503))
        assertEquals(Problem.MANY_NEW, problem(MANY, 503))
        assertEquals(Problem.MANY_NEW, runCatching { Coordinator.month(Answer(503, MANY)) }.exceptionOrNull()?.let(Problem::of))
        assertEquals(Problem.SERVICE_DOWN, runCatching { Coordinator.month(Answer(503, "")) }.exceptionOrNull()?.let(Problem::of))
        assertEquals(Problem.SHARE_USED, problem("{}", 429))
        assertEquals(Problem.STOPPED, problem("""{"code":"vpn_stopped","error":"x"}""", 403))
        assertEquals(Problem.NETWORK_STOPPED, problem("""{"code":"network_stopped","message":"x"}""", 403))
        assertEquals(Problem.SERVICE_DOWN, problem("""{"code":"forbidden"}""", 403))
        assertEquals(setOf(Problem.SHARE_USED, Problem.NETWORK_STOPPED), Problem.entries.filter { it.endsWithAMonth }.toSet())
        assertEquals(Problem.SERVICE_DOWN, problem("", 500))
    }

    @Test fun `places without a computer are not shown`() {
        val text = """{"regions":[{"region":"ch-zurich","healthy_providers":2},{"region":"fr-paris","healthy_providers":0}]}"""
        assertEquals(setOf(zurich), Coordinator.places(Answer(200, text)).keys)
        assertEquals(Problem.SERVICE_DOWN, runCatching { Coordinator.places(Answer(502, "")) }.exceptionOrNull()?.let(Problem::of))
    }

    @Test fun `homes and data centers, and nothing where our server does not know it`() {
        fun kind(kinds: String) = Coordinator.places(Answer(200, """{"regions":[{"region":"ch-zurich","healthy_providers":3$kinds}]}""")).getValue(zurich)
        fun row(kind: String, computers: Int) = """{"kind":"$kind","computers":$computers}"""
        assertEquals(Kind.HOME, kind(""","kinds":[${row("home", 2)},${row("datacenter", 0)}]"""))
        assertEquals(Kind.DATACENTER, kind(""","kinds":[${row("unknown", 1)},${row("datacenter", 2)}]"""))
        assertEquals(Kind.BOTH, kind(""","kinds":[${row("home", 1)},${row("datacenter", 2)}]"""))
        for (none in listOf("", ""","kinds":null""", ""","kinds":5""", ""","kinds":[]""", ""","kinds":[5,null,{}]""", ""","kinds":[${row("unknown", 3)}]""")) assertNull(none, kind(none))
        assertFalse(listOf(Kind.DATACENTER, Kind.DATACENTER).hasBoth())
        assertFalse(emptyList<Kind>().hasBoth())
        assertTrue(listOf(Kind.DATACENTER, Kind.HOME).hasBoth())
        assertTrue(listOf(Kind.BOTH).hasBoth())
    }

    @Test fun `a place that the app does not understand is left out, and the others stay`() {
        val odd = listOf("1x-hello", "ch_zurich", "CH-Zurich", "auto", "", "ch-", "ch-zürich", "ch-zurich\\n", "<b>", "zz-" + "a".repeat(80))
        val rows = (odd + listOf("ch-zurich", "pt-vila-nova", "us")).joinToString { """{"region":"$it","healthy_providers":1}""" }
        assertEquals(listOf("ch-zurich", "pt-vila-nova", "us"), Coordinator.places(Answer(200, """{"regions":[5,null,$rows]}""")).keys.map { it.id })
    }

    @Test fun `answers that make no sense are a problem and never an end`() {
        for (text in listOf("", "null", "[]", "<html>", "{", """{"regions":5}""", """{"regions":[5,null,{"region":5,"healthy_providers":"x"}]}""", """{"peer_public_key":{},"peer_endpoint":[],"customer_inner_cidr":7}""")) {
            for (status in listOf(200, 301, 403, 429, 503)) {
                for (read in listOf<() -> Any?>({ Coordinator.session(Answer(status, text)) }, { Coordinator.places(Answer(status, text)) }, { Coordinator.plan(Answer(status, text)) })) {
                    val error = runCatching { read() }.exceptionOrNull()
                    assertTrue("$status $text: $error", error == null || error is Trouble)
                }
            }
        }
    }

    @Test fun `what is left of the free part`() {
        val plan = Coordinator.plan(Answer(200, """{"used_bytes":1610612736,"free_bytes":2147483648,"paid_until":null}"""))!!
        assertEquals(0.25, plan.share, 0.0)
        assertFalse(plan.isPaid(Instant.EPOCH))
        assertEquals(0, Plan(usedBytes = 9, freeBytes = 5).left)
        assertEquals(Plan.UNUSED, Coordinator.plan(Answer(401, "")))
        assertNull(Coordinator.plan(Answer(500, "")))
        assertTrue(Plan(0, 5, paidUntil = "2999-02-01T00:00:00Z").isPaid(Instant.now()))
        assertEquals("Spam.", Coordinator.plan(Answer(200, """{"stopped":{"reason":"Spam."}}"""))?.stopped)
    }

    @Test fun `what a website sees`() {
        assertEquals(Seen("203.0.113.7", "CH", 46), Seen.of("fl=1\nip=203.0.113.7\nts=1\nloc=CH\ntls=TLSv1.3\n", 46))
        assertNull(Seen.of("<html>", null))
    }

    // Who one is

    @Test fun `the customer follows from the number, as at our server`() {
        // billing-svc, TestRegisterConsumerAccount_DeterministicWorkspace.
        assertEquals("0da7d6fc-a82e-588b-98a0-fcc73b46fcfb", Numbers.customer("1234567890123456"))
        assertEquals("0000000000000007", Numbers.number(byteArrayOf(0, 0, 0, 0, 0, 0, 0, 7)))
        assertEquals(16, Numbers.number(ByteArray(8) { -1 }).length)
        assertEquals("1234 5678 9012 3456", Numbers.shown("1234567890123456"))
    }

    // The words of the engine

    private val key = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
    private val hex = "01".repeat(32)
    private val order = Order("jp-tokyo", Shield.OFF, "1", "c", Keys(key, "out"), entry = Order.Entry(listOf("it-milan"), Keys(key, "in")))
    private fun hop(order: Order, address: String, second: String? = null) =
        Hop(order, Session(key, "203.0.113.7:51820", "$address/32", order.place, ""), second)

    @Test fun `the first computer gets a key of its own and no word of the second`() {
        val first = order.into("it-milan", order.entry!!)
        assertEquals("it-milan", first.place)
        assertEquals("in", first.keys.publicKey)
        assertNull(first.entry)
        assertNotEquals(order.keys, first.keys)
    }

    @Test fun `only the way to the first computer is in disguise`() {
        val one = Way(order, null, hop(order, "10.66.0.2", key), 0).settings(true)
        assertTrue("disguise=$hex\nentry=\n" in one)
        assertTrue("preshared_key=$hex\n" in one)
        assertTrue("allowed_ip=0.0.0.0/0\nallowed_ip=::/0\n" in one)
        val two = Way(order, hop(order, "10.66.0.9"), hop(order, "10.66.0.2"), 0)
        val (last, first) = two.settings(true).split("entry=10.66.0.9\n")
        assertTrue(last.startsWith("address=10.66.1.1 10.66.0.2\nprivate_key="))
        assertFalse("address=" in first)
        assertTrue("disguise=\n" in last)
        assertTrue("disguise=$hex\n" in first)
    }

    @Test fun `a key that is none goes no further`() {
        val bad = Way(order, null, hop(order.copy(keys = Keys("x", "")), "10.66.0.2"), 0)
        assertEquals(Problem.BROKEN, runCatching { bad.settings(false) }.exceptionOrNull()?.let(Problem::of))
    }

    // Does somebody answer?

    private fun counters(received: Long, sent: Long) = Counters(received, sent, 1)
    private fun Pulse.at(seconds: Int, received: Long, sent: Long) = isLost(counters(received, sent), seconds * 1000L)

    @Test fun `counters are the sum of both computers, and no handshake is none`() {
        assertEquals(Counters(3, 30, 7), Counters.of("rx_bytes=1\ntx_bytes=10\nlast_handshake_time_sec=7\nrx_bytes=2\ntx_bytes=20\n"))
        assertNull(Counters.of("last_handshake_time_sec=0\nrx_bytes=1\n")!!.handshake)
        // Nobody is named, or the engine is closed.
        assertNull(Counters.of(""))
    }

    @Test fun `quiet is not lost, nor are empty words that nobody answers`() {
        val quiet = Pulse()
        assertTrue((0 until 60).none { quiet.at(it * 5, 1000, 1000) })
        val empty = Pulse()
        assertTrue((0 until 60).none { empty.at(it * 5, 1000, 1000L + it / 5 * 32) })
        val talk = Pulse()
        assertTrue((1 until 60).none { talk.at(it * 5, it * 1000L, it * 1000L) })
    }

    @Test fun `20 seconds of questions without an answer are enough`() {
        val lost = Pulse().apply { at(0, 59_000, 59_000) }
        assertEquals(5, (1 until 20).first { lost.at(it * 5, 59_000, 59_000L + it * 148) })
        val deaf = Pulse().apply { at(0, 59_000, 59_000) }
        assertEquals(5, (1 until 20).first { deaf.at(it * 5, 59_000L + it * 148, 59_000L + it * 500) })
    }

    @Test fun `a phone that has slept, and another computer, begin to count anew`() {
        val slept = Pulse().apply { at(0, 1000, 1000); at(5, 1000, 2000) }
        assertFalse(slept.at(4000, 1000, 3000))
        assertFalse(slept.at(4005, 1000, 4000))
        assertFalse(slept.at(4010, 92, 148))
    }
}
