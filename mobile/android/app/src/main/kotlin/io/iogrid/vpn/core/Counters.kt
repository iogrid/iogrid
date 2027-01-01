package io.iogrid.vpn.core

/** WireGuard's own counters, out of the text in which the engine gives them. */
data class Counters(val received: Long = 0, val sent: Long = 0, val handshake: Long? = null) {
    companion object {
        /**
         * [handshake] is in seconds since 1970: when the other side last proved who it is. Never: null.
         * No counters at all: nobody is at the other end, or the engine is closed.
         */
        fun of(text: String): Counters? {
            if ("rx_bytes=" !in text) return null
            var received = 0L
            var sent = 0L
            var handshake: Long? = null
            for (line in text.lineSequence()) {
                val value = line.substringAfter('=', "").toLongOrNull() ?: continue
                when (line.substringBefore('=')) {
                    "rx_bytes" -> received += value
                    "tx_bytes" -> sent += value
                    "last_handshake_time_sec" -> if (value > 0) handshake = value
                }
            }
            return Counters(received, sent, handshake)
        }
    }
}

/**
 * Watches whether answers still come back. A computer that somebody switches off takes the packets of a phone with it, and
 * WireGuard itself says nothing. While it is on it answers everything within ten seconds, if need be with an empty word;
 * only an empty word gets no answer. Times are in milliseconds of a clock that also counts sleep.
 */
class Pulse {
    private var last = Counters()
    private var looked: Long? = null
    private var unanswered: Long? = null

    /** True as soon as another computer has to be found. */
    fun isLost(now: Counters, at: Long): Boolean {
        val before = last
        val lookedBefore = looked
        last = now
        looked = at
        val isAnswered = now.received < before.received || (now.received - before.received) % BEGINNING != 0L
        if (isAnswered || now.sent < before.sent) unanswered = null
        if (lookedBefore != null && at - lookedBefore > NAP) {
            unanswered = null
            return false
        }
        if (!isAnswered && now.sent > before.sent + EMPTY && unanswered == null) unanswered = at
        return at - (unanswered ?: return false) >= PATIENCE
    }

    companion object {
        /** So long may a phone send without an answer. */
        const val PATIENCE = 20_000L

        /** Bytes of an empty word. */
        const val EMPTY = 32L

        /** Bytes of a first word. A computer that has lost the phone begins anew every five seconds: that is no answer. */
        const val BEGINNING = 148L

        /** Nobody has looked for so long: the phone has slept, and what was before says nothing. */
        const val NAP = 15_000L
    }
}
