package io.iogrid.vpn.core

/** Bytes in a second. */
data class Speed(val down: Double = 0.0, val up: Double = 0.0)

/** Makes speeds out of two counters that only grow: the last minute, one for each second. */
class Meter {
    private var received = 0L
    private var sent = 0L
    private var at: Long? = null

    var history: List<Speed> = emptyList()
        private set

    /** [time] in milliseconds. */
    fun add(received: Long, sent: Long, time: Long): List<Speed> {
        val before = at
        val isNew = received < this.received || sent < this.sent
        if (before != null && time > before) {
            val seconds = (time - before) / 1000.0
            val speed = if (isNew) Speed() else Speed((received - this.received) / seconds, (sent - this.sent) / seconds)
            history = (history + speed).takeLast(LENGTH)
        }
        this.received = received
        this.sent = sent
        at = time
        return history
    }

    fun clear(): List<Speed> {
        received = 0
        sent = 0
        at = null
        history = emptyList()
        return history
    }

    companion object {
        const val LENGTH = 60
    }
}
