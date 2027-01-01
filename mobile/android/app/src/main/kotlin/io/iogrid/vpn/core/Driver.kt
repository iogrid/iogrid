package io.iogrid.vpn.core

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

/** The engine, as the library gives it. A number less than 0 and null say that something did not work. */
interface Wire {
    fun start(descriptor: Int): Int
    fun prepare(number: Int, settings: String): IntArray?
    fun set(number: Int, settings: String): Int
    fun moved(number: Int)
    fun counters(number: Int): String?
    fun stop(number: Int)
    /** The seed that stays here, and the half that our server gets. */
    fun question(): String?
    fun secondKey(seed: String, sealed: String, theirs: String, mine: String): String?
}

/** What the driver needs of the phone. */
interface Ground {
    /** A tunnel that takes everything of the phone. A new one takes the place of the one before without a gap. */
    fun open(address: String, servers: List<String>): Int
    /** Lets a socket pass beside the tunnel. */
    fun protect(socket: Int): Boolean
    suspend fun ask(order: Order, question: String): Session
    /** Nothing of the VPN is left. */
    fun ended()
    val isOnline: Boolean
    /** Milliseconds, also while the phone sleeps. */
    fun clock(): Long
    /** Seconds since 1970. */
    fun time(): Long
}

enum class Phase { OFF, CONNECTING, ON, MOVING }

/** How the tunnel is. */
data class Report(
    val phase: Phase = Phase.OFF,
    val place: String = "",
    /** The first computer, where there are two. */
    val entry: String? = null,
    /** Of the clock of the phone that counts sleep. */
    val since: Long = 0,
    /** Bytes since the start, over every place. */
    val received: Long = 0,
    val sent: Long = 0,
    /** Somebody has asked for another place. Without that, a tunnel that moves has lost its computer. */
    val isAsked: Boolean = false,
    /** Both ends have mixed in a second key that a quantum computer does not open. */
    val hasSecondKey: Boolean = false,
    /** The network of the phone cannot tell that this is a VPN. */
    val isDisguised: Boolean = false,
    /** Grows with each arrival, so that what a website sees is asked anew. */
    val arrivals: Int = 0,
    val problem: Problem? = null,
)

/**
 * Holds WireGuard, and sees to it that there is always somebody at the other end. It does what the tunnel of the iPhone does
 * (mobile/iphone/Tunnel/PacketTunnelProvider.swift), and runs on one thread.
 */
class Driver(private val ground: Ground, private val wire: Wire, private val scope: CoroutineScope) {
    private val told = MutableStateFlow(Report())
    val report: StateFlow<Report> = told

    private var work: Job? = null
    private var watch: Job? = null

    private var order: Order? = null
    private var number = 0
    /** What the tunnel of Android has now: another address or another name server needs a new one. */
    private var opened: Pair<String, List<String>>? = null
    /** What was counted before WireGuard began anew. */
    private var before = Counters()
    private var ends = Long.MAX_VALUE
    /** The old way is gone, and nobody has answered on a new one. */
    private var isLost = false
    /** The way that WireGuard has and that has not answered yet. It may still do so. */
    private var untried: Way? = null
    /** The last way through one computer alone. While our server gives none, it is the way back from two computers. */
    private var single: Way? = null
    /** WireGuard has that way now. */
    private var isStraight = false
    private var isDisguised = false
    /** The first of two computers may be the one that has gone, so another try takes the next one. */
    private var turn = 0

    /**
     * The last order counts: the one before gives up. [stubborn]: nobody is there to press the button again, because Android has
     * switched the VPN on by itself. Then the driver goes on until somebody answers.
     */
    fun go(to: Order, stubborn: Boolean = false) {
        val earlier = work
        work = scope.launch {
            earlier?.cancelAndJoin()
            if (watch == null) begin(to, stubborn) else move(to, isAsked = true)
        }
    }

    /** Afterwards nothing of the VPN is left. [why] is what the person reads, if there is something to say. */
    fun stop(why: Problem? = null) {
        val earlier = work
        work = scope.launch {
            earlier?.cancelAndJoin()
            halt(why)
        }
    }

    /** The phone has another network. */
    fun moved() {
        scope.launch { if (number > 0) wire.moved(number) }
    }

    private suspend fun begin(to: Order, stubborn: Boolean) {
        told.value = Report(phase = Phase.CONNECTING, place = to.place, isAsked = true, arrivals = told.value.arrivals)
        var pause = 3_000L
        while (true) {
            try {
                connect(to)
                break
            } catch (error: Trouble) {
                if (!stubborn || error.problem.isFinal) return halt(error.problem)
                told.update { it.copy(problem = error.problem) }
                close()
                delay(pause)
                pause = (pause * 2).coerceAtMost(60_000)
            }
        }
        told.update { it.copy(since = ground.clock()) }
        watch = scope.launch { keepWatch() }
    }

    private suspend fun connect(to: Order) {
        // Our server may still name a first computer that has gone a moment ago.
        var others = (to.entry?.places?.size ?: 1).coerceAtMost(3) - 1
        while (true) {
            val way = search(to)
            take(way)
            try {
                handshake(way, if (to.entry == null) 20_000 else 10_000)
                return arrived(way)
            } catch (error: Trouble) {
                if (error.problem != Problem.NO_ANSWER || others <= 0) throw error
                others--
                turn++
                isLost = true
            }
        }
    }

    /** From one place to another. The tunnel stays up the whole time, so nothing leaves the phone beside it. */
    private suspend fun move(to: Order, isAsked: Boolean) {
        told.update { it.copy(phase = Phase.MOVING, isAsked = isAsked, problem = if (isAsked) null else it.problem) }
        try {
            if (to.entry != null && isStraight) {
                // Whoever asks for two computers does not want one any more, also when no way through two is found. So this is
                // the order from now on, and nobody is at the other end until there are two.
                order = to
                isLost = true
                untried = null
                single?.let { wire.prepare(number, it.settings(false)) }
                isStraight = false
            }
            val old = order
            // Nor does anybody want two after this. They go on until there is a way through one, and do not come back.
            if (to.entry == null && old?.entry != null && old.place == to.place) order = to
            // The switch is off again. It comes back by itself where it is needed.
            if (old?.isDisguised == true && !to.isDisguised) isDisguised = false
            val way = search(to)
            take(way)
            isLost = true
            untried = way
            handshake(way, 20_000)
            arrived(way)
        } catch (error: Trouble) {
            if (!isAsked) throw error
            // It is still where it was, or looks for a way back there.
            told.update { it.copy(problem = error.problem) }
        } finally {
            told.update { it.copy(phase = if (isLost) Phase.MOVING else Phase.ON, isAsked = false) }
        }
    }

    private suspend fun search(to: Order): Way {
        if (!ground.isOnline) throw Trouble(Problem.OFFLINE)
        isDisguised = isDisguised || to.isDisguised
        try {
            return way(to)
        } catch (error: Trouble) {
            // Back from two computers to the one of before: our server need not agree to that once more.
            return single?.takeIf { isLost && it.order == to && it.ends > ground.clock() } ?: throw error
        }
    }

    private suspend fun way(to: Order): Way {
        val entry = to.entry ?: return Way(to, null, hop(to), ground.clock() + LASTS)
        return coroutineScope {
            val last = async { runCatching { hop(to) } }
            val start = turn
            for (i in entry.places.indices) {
                try {
                    val first = hop(to.into(entry.places[(start + i) % entry.places.size], entry))
                    // The next try goes on behind this one, also when others before it were not there.
                    turn = start + i
                    return@coroutineScope Way(to, first, last.await().getOrThrow(), ground.clock() + LASTS)
                } catch (error: Trouble) {
                    if (error.problem != Problem.NOBODY_THERE) throw error
                    // When nobody is at the place itself, that is what there is to say.
                    last.await().getOrThrow()
                }
            }
            last.await().getOrThrow()
            // Not straight on: then the last computer would see the phone.
            throw Trouble(Problem.NO_ENTRY)
        }
    }

    private suspend fun hop(order: Order): Hop {
        val (seed, question) = wire.question()?.split(' ')?.takeIf { it.size == 2 } ?: listOf("", "")
        val session = ground.ask(order, question)
        if (session.secondKey.isEmpty()) return Hop(order, session, null)
        // The other end has mixed it in already and lets nobody in without it.
        val key = wire.secondKey(seed, session.secondKey, session.peerKey, order.keys.publicKey) ?: throw Trouble(Problem.BROKEN)
        return Hop(order, session, key)
    }

    /** Gives WireGuard another way. First nobody is named: only when Android has let its sockets out does it speak. */
    private fun take(way: Way) {
        val settings = way.settings(isDisguised)
        val needs = way.address to way.order.shield.servers
        if (number <= 0 || opened != needs) {
            val descriptor = ground.open(way.address, way.order.shield.servers)
            count()
            val fresh = if (descriptor < 0) -1 else wire.start(descriptor)
            if (fresh <= 0) {
                isLost = true
                throw Trouble(Problem.BROKEN)
            }
            val old = number
            number = fresh
            opened = needs
            before = Counters(told.value.received, told.value.sent)
            if (old > 0) wire.stop(old)
        } else {
            count()
            before = Counters(told.value.received, told.value.sent)
        }
        val sockets = wire.prepare(number, settings)
        if (sockets == null || !sockets.all(ground::protect) || wire.set(number, settings) < 0) {
            // The way before has gone all the same.
            isLost = true
            untried = null
            throw Trouble(Problem.BROKEN)
        }
        isStraight = way.first == null
        if (isStraight) single = way
    }

    /**
     * Waits until the other side has proved who it is: only then the VPN is on. A computer hears of a new phone a moment after
     * the phone does, and WireGuard repeats its first word only after five seconds. So the phone begins anew sooner, and each
     * time leaves the answer more time than before. Every second time in disguise, because the network may stop a VPN; a
     * computer with an old version does not answer that.
     */
    private suspend fun handshake(way: Way, within: Long) {
        val begun = ground.clock()
        val since = ground.time() - 2
        var spoken = begun
        var pause = 1_500L
        while (ground.clock() - begun < within) {
            if ((counters()?.handshake ?: 0) > since) return
            if (ground.clock() - spoken > pause) {
                if (!way.order.isDisguised) isDisguised = !isDisguised
                if (wire.set(number, way.settings(isDisguised)) < 0) throw Trouble(Problem.BROKEN)
                spoken = ground.clock()
                pause = (pause * 8 / 5).coerceAtMost(6_000)
            }
            delay(150)
        }
        throw Trouble(if (ground.isOnline) Problem.NO_ANSWER else Problem.OFFLINE)
    }

    private fun arrived(way: Way) {
        order = way.order
        isLost = false
        untried = null
        ends = way.ends
        told.update {
            it.copy(
                phase = Phase.ON, place = way.last.session.place.ifEmpty { way.order.place }, entry = way.first?.let { f -> f.session.place.ifEmpty { f.order.place } },
                isAsked = false, hasSecondKey = way.last.secondKey != null, isDisguised = isDisguised, arrivals = it.arrivals + 1, problem = null,
            )
        }
    }

    /** Always somebody at the other end. */
    private suspend fun keepWatch() {
        var pulse = Pulse()
        var pause = 5_000L
        var tick = 0
        while (scope.isActive) {
            delay(1_000)
            count()
            if (++tick % 5 != 0) continue
            // An order is being carried out, or the phone itself has no internet.
            if (work?.isActive == true || !ground.isOnline) continue
            val now = counters() ?: continue
            val order = order ?: continue
            val late = untried
            if (isLost && now.handshake != null && late != null) {
                arrived(late)
                pulse = Pulse()
            } else if (pulse.isLost(now, ground.clock())) {
                isLost = true
            }
            if (isLost) told.update { it.copy(phase = Phase.MOVING) }
            // Two computers that nobody wants any more: our server had no answer when somebody switched them off.
            if (!isLost && ground.clock() <= ends && (order.entry != null || told.value.entry == null)) continue
            if (isLost) turn++
            val search = scope.launch {
                pause = try {
                    move(order, isAsked = false)
                    pulse = Pulse()
                    5_000L
                } catch (_: Trouble) {
                    delay(pause)
                    (pause * 2).coerceAtMost(20_000)
                }
            }
            work = search
            search.join()
        }
    }

    private fun count() {
        val now = counters() ?: return
        told.update { it.copy(received = before.received + now.received, sent = before.sent + now.sent) }
    }

    private fun counters(): Counters? = if (number > 0) wire.counters(number)?.let(Counters::of) else null

    private fun close() {
        if (number > 0) wire.stop(number)
        number = 0
        opened = null
        before = Counters()
    }

    private fun halt(why: Problem?) {
        watch?.cancel()
        watch = null
        close()
        order = null
        single = null
        untried = null
        isStraight = false
        isLost = false
        isDisguised = false
        told.update { Report(place = it.place, arrivals = it.arrivals, problem = why) }
        ground.ended()
    }

    private companion object {
        /** A way is good for 24 hours at our server. */
        const val LASTS = 23 * 3_600_000L
    }
}
