package io.iogrid.vpn.core

import org.json.JSONException
import org.json.JSONObject

// What the two classes here hold is secret, so they are no data classes: those would print it in the text of an error.

/** The sign-in of a person, as the phone keeps it. The tunnel never gets any of it. */
class SignIn(
    val address: String,
    /** While the digits are on their way. They count only together with it, so nobody else can use them. */
    val secret: String = "",
    /** Good for a quarter of an hour, until [ends], in milliseconds since 1970. */
    val access: String = "",
    val ends: Long = 0,
    /** Makes the next ones, once. */
    val refresh: String = "",
) {
    val isWaiting: Boolean get() = secret.isNotEmpty()

    fun text(): String =
        JSONObject().put("address", address).put("secret", secret).put("access", access).put("ends", ends).put("refresh", refresh).toString()

    companion object {
        fun of(text: String?): SignIn? = json(text)?.run {
            SignIn(optString("address"), optString("secret"), optString("access"), optLong("ends"), optString("refresh"))
        }
    }
}

/** The key of this phone at our server. It is all that the tunnel knows of an account. */
class Device(val id: String, val key: String, val customer: String) {
    fun text(): String = JSONObject().put("id", id).put("key", key).put("customer", customer).toString()

    companion object {
        fun of(text: String?): Device? = json(text)?.run { Device(optString("id"), optString("key"), optString("customer")) }?.takeIf { it.key.isNotEmpty() }
    }
}

private fun json(text: String?) = try { text?.let(::JSONObject) } catch (_: JSONException) { null }

/** What there is to pay with, in billionths of a GRID, and what a GB costs. */
data class Purse(val available: Long, val price: Long) {
    /** As our server counts: it takes hundredths of a GB. */
    val isEmpty: Boolean get() = available < price / 100
}

/** What our server says of an account. */
data class Balance(
    val purse: Purse,
    /** The GRID that each person gets once have not come yet. */
    val isGiftWaiting: Boolean,
) {
    val isUsedUp: Boolean get() = purse.isEmpty && !isGiftWaiting
}

/** Only whether it can be one: whether it is, the mail says. */
fun isAddress(text: String): Boolean = Regex("""[^@\s]+@[^@\s]+""").matches(text)
