package io.iogrid.vpn.core

import org.json.JSONArray
import org.json.JSONException
import org.json.JSONObject
import java.time.OffsetDateTime

/** An answer of a server: its number and its text. */
data class Answer(val status: Int, val text: String)

/** What the app asks our server, and how it reads the answers (docs/contracts/account-app-v1.md). Who carries the question is Android's part (Web). */
object Coordinator {
    const val BASE = "https://api.iogrid.org/"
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
                    secondKey = json.optString("mlkem768_answer"), origin = json.optString("your_address"), id = json.optString("session_id"),
                )
                if (session.peerKey.isEmpty() || session.peerEndpoint.isEmpty() || session.address.isEmpty()) throw Trouble(Problem.NOBODY_THERE)
                // The engine reads one setting in each line.
                if (session.peerEndpoint.any(Char::isISOControl) || !address.matches(session.address)) throw Trouble(Problem.SERVICE_DOWN)
                return session
            }
            401 -> throw Trouble(Problem.SIGNED_OUT)
            402 -> throw Trouble(Problem.USED_UP)
            403 -> throw Trouble(if (json.optString("code") in STOPS) Problem.STOPPED else Problem.SERVICE_DOWN)
            // Any other 503 is about our server, or comes from what stands before it. The second is what the server said before
            // it had a code.
            503 -> throw Trouble(
                if (json.optString("code") == "no_provider" || json.optString("error") == "no_peer_available") Problem.NOBODY_THERE else Problem.SERVICE_DOWN,
            )
            else -> throw Trouble(Problem.SERVICE_DOWN)
        }
    }

    /** Why a connection that is on has to end. null: it goes on, also when nobody has answered. */
    fun end(answer: Answer): Problem? = when (answer.status) {
        200 -> when (read(answer.text).optString("ended")) {
            "balance_empty" -> Problem.USED_UP
            "account_frozen" -> Problem.STOPPED
            else -> null
        }
        401 -> Problem.SIGNED_OUT
        else -> null
    }

    /** What an answer to the key of this phone says of the balance. null: nothing. */
    fun purse(answer: Answer): Purse? = read(answer.text).optJSONObject("balance")?.let(::purse)

    /** What the sign-in of the person is told of it. */
    fun balance(answer: Answer): Balance {
        val json = read(answer.text)
        val purse = purse(json)
        if (answer.status != 200 || purse == null) throw Trouble(Problem.SERVICE_DOWN)
        return Balance(purse, isGiftWaiting = json.optString("gift") == "waiting")
    }

    private fun purse(json: JSONObject): Purse? {
        return Purse(json.optString("available").toLongOrNull() ?: return null, json.optString("price_per_gb").toLongOrNull() ?: 0)
    }

    /** Who has proved an address, or has renewed it. null: the answer is none. */
    fun signIn(answer: Answer, address: String): SignIn? {
        val json = read(answer.text)
        val access = json.optString("access_token")
        val refresh = json.optString("refresh_token")
        if (answer.status != 200 || access.isEmpty() || refresh.isEmpty()) return null
        val ends = runCatching { OffsetDateTime.parse(json.optString("access_token_expires_at")).toInstant().toEpochMilli() }.getOrDefault(0)
        return SignIn(json.optJSONObject("user")?.optString("primary_email").orEmpty().ifEmpty { address }, access = access, ends = ends, refresh = refresh)
    }

    /** null: the answer is none. */
    fun device(answer: Answer): Device? {
        if (answer.status !in 200..299) return null
        return read(answer.text).run { Device(optString("id"), optString("key"), optString("customer_id")) }
            .takeIf { it.id.isNotEmpty() && it.key.isNotEmpty() && it.customer.isNotEmpty() }
    }

    /** What our server itself has to say. Only where a person is to read it. */
    fun message(answer: Answer): String? = read(answer.text).optString("message").ifEmpty { null }

    fun body(vararg what: Pair<String, String>): String = JSONObject(what.toMap()).toString()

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

    private fun read(text: String) = try { JSONObject(text) } catch (_: JSONException) { JSONObject() }

    private fun JSONArray.objects() = (0 until length()).mapNotNull(::optJSONObject)

    private val STOPS = setOf("account_frozen", "vpn_stopped")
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
