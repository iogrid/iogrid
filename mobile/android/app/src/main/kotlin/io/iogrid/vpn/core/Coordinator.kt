package io.iogrid.vpn.core

import org.json.JSONArray
import org.json.JSONException
import org.json.JSONObject

/** An answer of a server: its number and its text. */
data class Answer(val status: Int, val text: String)

/** What the app asks our server, and how it reads the answers. Who carries the question is Android's part (Web). */
object Coordinator {
    const val BASE = "https://api.iogrid.org/v1/vpn/"
    private val address = Regex("""\d{1,3}(\.\d{1,3}){3}(/32)?""")

    fun sessionBody(order: Order, question: String): String = JSONObject().apply {
        put("api_key", order.account)
        put("customer_id", order.customer)
        put("region", order.place)
        put("client_public_key", order.keys.publicKey)
        if (question.isNotEmpty()) put("mlkem768_key", question)
    }.toString()

    fun session(answer: Answer): Session {
        val json = read(answer.text)
        when (answer.status) {
            in 200..299 -> {
                val session = Session(
                    peerKey = json.optString("peer_public_key"), peerEndpoint = json.optString("peer_endpoint"),
                    address = json.optString("customer_inner_cidr"), place = json.optString("region"),
                    secondKey = json.optString("mlkem768_answer"), origin = json.optString("your_address"),
                )
                if (session.peerKey.isEmpty() || session.peerEndpoint.isEmpty() || session.address.isEmpty()) throw Trouble(Problem.NOBODY_THERE)
                // The engine reads one setting in each line.
                if (session.peerEndpoint.any(Char::isISOControl) || !address.matches(session.address)) throw Trouble(Problem.SERVICE_DOWN)
                return session
            }
            403 -> throw Trouble(
                when (json.optString("code")) {
                    "vpn_stopped" -> Problem.STOPPED
                    "network_stopped" -> Problem.NETWORK_STOPPED
                    else -> Problem.SERVICE_DOWN
                },
            )
            429 -> throw Trouble(Problem.SHARE_USED)
            // Any other 503 is about our server, or comes from what stands before it. The second is what the server said before
            // it had a code.
            503 -> throw Trouble(
                if (json.optString("code") == "no_provider" || json.optString("error") == "no_peer_available") Problem.NOBODY_THERE
                else noAnswer(json),
            )
            else -> throw Trouble(Problem.SERVICE_DOWN)
        }
    }

    /** Every place where a computer is on, and what the computers there are. */
    fun places(answer: Answer): Map<Place, Kind?> {
        if (answer.status != 200) throw Trouble(Problem.SERVICE_DOWN)
        val rows = read(answer.text).optJSONArray("regions") ?: throw Trouble(Problem.SERVICE_DOWN)
        val places = LinkedHashMap<Place, Kind?>()
        for (row in rows.objects()) {
            val place = Place.of(row.optString("region")) ?: continue
            if (row.optInt("healthy_providers") > 0) places[place] = kind(row.optJSONArray("kinds")?.objects().orEmpty())
        }
        return places
    }

    private fun kind(rows: List<JSONObject>): Kind? {
        fun has(name: String) = rows.any { it.optString("kind") == name && it.optInt("computers") > 0 }
        return Kind.of(has("home"), has("datacenter"))
    }

    /** null: there is no answer that says it. */
    fun plan(answer: Answer): Plan? = when (answer.status) {
        200 -> plan(read(answer.text))
        // A phone that has never connected: our server does not know it yet.
        401 -> Plan.UNUSED
        else -> null
    }

    private fun plan(json: JSONObject) = Plan(
        usedBytes = json.optLong("used_bytes"), freeBytes = json.optLong("free_bytes"),
        paidUntil = if (json.isNull("paid_until")) null else json.optString("paid_until").ifEmpty { null },
        stopped = json.optJSONObject("stopped")?.optString("reason"), isComplete = json.optBoolean("complete"),
    )

    /** [isBack]: a person has entered the code, so a phone that was taken off comes back. [off]: who is to go. */
    fun monthBody(number: String, code: MonthCode, isBack: Boolean = false, off: Device? = null): String = JSONObject().apply {
        put("api_key", number)
        put("secret", code.secret)
        put("kind", "android")
        if (isBack) put("back", true)
        if (off != null) put("device", off.id)
    }.toString()

    /** What this phone has with the month of a code. */
    fun month(answer: Answer): Plan {
        val json = read(answer.text)
        if (answer.status == 200) return plan(json)
        if (answer.status != 404 && answer.status != 409) throw Trouble(noAnswer(json))
        val why = when (json.optString("code")) {
            "month_full" -> Refusal.Why.FULL
            "month_worn_out" -> Refusal.Why.WORN_OUT
            "taken_off" -> Refusal.Why.TAKEN_OFF
            else -> Refusal.Why.UNKNOWN
        }
        throw Refusal(why, json.optJSONArray("devices")?.objects().orEmpty().map { Device(it.optString("device"), it.optString("kind")) })
    }

    fun takenOff(answer: Answer) {
        // 404: another one was faster.
        if (answer.status != 204 && answer.status != 404) throw Trouble(Problem.SERVICE_DOWN)
    }

    /** Our server takes only so many new numbers at once from one network, and each phone begins with one. */
    private fun noAnswer(json: JSONObject) = if (json.optString("code") == "too_many_new") Problem.MANY_NEW else Problem.SERVICE_DOWN

    private fun read(text: String) = try { JSONObject(text) } catch (_: JSONException) { JSONObject() }

    private fun JSONArray.objects() = (0 until length()).mapNotNull(::optJSONObject)
}

/** What this phone has: a part of what is free, or a month without a limit that somebody has paid elsewhere. */
data class Plan(
    val usedBytes: Long, val freeBytes: Long, val paidUntil: String? = null, val stopped: String? = null,
    /** With a code: nobody has paid another month of it that our server does not know yet. */
    val isComplete: Boolean = false,
) {
    val left: Long get() = (freeBytes - usedBytes).coerceAtLeast(0)
    val share: Double get() = if (freeBytes <= 0) 0.0 else left.toDouble() / freeBytes

    fun isPaid(now: java.time.Instant): Boolean =
        paidUntil?.let { runCatching { java.time.OffsetDateTime.parse(it).toInstant() }.getOrNull() }?.isAfter(now) == true

    companion object {
        val UNUSED = Plan(usedBytes = 0, freeBytes = 2_147_483_648)
    }
}

/** What a website sees of somebody. */
data class Seen(
    val address: String,
    /** Two letters. */
    val country: String,
    /** Milliseconds to the internet and back. */
    val delay: Int?,
    /** The tunnel has grown by the answer. */
    val isCarried: Boolean = true,
    /** When it was asked, of the clock of the phone that counts sleep. */
    val at: Long = 0,
) {
    companion object {
        fun of(text: String, delay: Int?): Seen? {
            val lines = text.lineSequence().associate { it.substringBefore('=') to it.substringAfter('=', "") }
            val address = lines["ip"].orEmpty()
            val country = lines["loc"].orEmpty()
            return if (address.isEmpty() || country.isEmpty()) null else Seen(address, country, delay)
        }
    }
}
