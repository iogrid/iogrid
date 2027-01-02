package io.iogrid.vpn.core

import java.util.Base64

/** A pair of keys of WireGuard, in base64. */
data class Keys(val privateKey: String, val publicKey: String) {
    override fun toString() = "Keys"
}

/** What the tunnel is to do. It may have to do it without the app, so it holds everything. */
data class Order(
    val place: String,
    val shield: Shield,
    /** The key of this phone at our server. The sign-in of the person is not in here. */
    val account: String,
    val customer: String,
    val keys: Keys,
    /** Through two countries: in at one of these, the nearest first, and out at the place. */
    val entry: Entry? = null,
    /** In disguise from the start (docs/adr/0028). Without it the tunnel does that only where nobody answers otherwise. */
    val isDisguised: Boolean = false,
) {
    /**
     * The keys are of its own, so that the two computers cannot tell that it is the same phone. Those of the order itself are
     * not the ones of a way through one computer either.
     */
    data class Entry(val places: List<String>, val keys: Keys)

    /** The order for the first computer on the way. */
    fun into(place: String, by: Entry) = copy(place = place, keys = by.keys, entry = null)

    /** Its keys belong into no log and no text of an error. */
    override fun toString() = "Order($place)"
}

/** The way through one computer of the network, for one phone, as our server has named it. */
data class Session(
    val peerKey: String,
    val peerEndpoint: String,
    /** The address of the phone inside the tunnel, with its length: 10.66.1.2/32. */
    val address: String,
    val place: String,
    /** The answer to the question for a second key. Empty when the other end has none. */
    val secondKey: String,
    /** The address that our server sees beside the tunnel. Empty: it has not said it. */
    val origin: String = "",
    /** Its name at our server. */
    val id: String = "",
)

/** One computer on the way. */
data class Hop(val order: Order, val session: Session, val secondKey: String?)

/**
 * The address of the phone in the tunnel, always the same one. Each computer gives it another, and the engine changes that
 * (card.go): with another address Android needs another tunnel, and between two of them the phone is open for a moment.
 * Our server gives none that begins like this one, and the computers have 10.66.0.1: what comes from there has to arrive too.
 */
const val HERE = "10.66.1.1"

/**
 * Everything for one order: the computer to go out at, and the one to go in at when there are two. [instead]: our server gave
 * no new one for this reason, and this is the one of before.
 */
data class Way(val order: Order, val first: Hop?, val last: Hop, val ends: Long, val instead: Problem? = null) {
    /**
     * The words of the engine (main.go, entry.go). Of two computers only the way to the first one is in the network of the
     * phone, so that one alone is in disguise.
     */
    fun settings(isDisguised: Boolean): String = buildString {
        append("address=").append(HERE).append(' ').append(last.session.address.substringBefore('/')).append('\n')
        append(part(last, isDisguised && first == null))
        if (first == null) {
            append("entry=\n")
        } else {
            append("entry=").append(first.session.address.substringBefore('/')).append('\n')
            append(part(first, isDisguised))
        }
    }

    private fun part(hop: Hop, isDisguised: Boolean) = buildString {
        val peer = hex(hop.session.peerKey)
        append("private_key=").append(hex(hop.order.keys.privateKey)).append('\n')
        append("replace_peers=true\n")
        append("public_key=").append(peer).append('\n')
        hop.secondKey?.let { append("preshared_key=").append(hex(it)).append('\n') }
        append("endpoint=").append(hop.session.peerEndpoint).append('\n')
        append("persistent_keepalive_interval=25\n")
        append("replace_allowed_ips=true\n")
        // Both kinds of addresses. The way has IPv4 alone; what a phone sends over IPv6 ends in the tunnel and does not pass
        // beside it.
        append("allowed_ip=0.0.0.0/0\nallowed_ip=::/0\n")
        append("disguise=").append(if (isDisguised) peer else "").append('\n')
    }

    private fun hex(key: String): String {
        val bytes = runCatching { Base64.getDecoder().decode(key) }.getOrNull()
        if (bytes?.size != 32) throw Trouble(Problem.BROKEN)
        return bytes.joinToString("") { "%02x".format(it) }
    }
}
