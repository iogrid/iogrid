package io.iogrid.vpn.core

import java.security.MessageDigest

/** What a person carries from one device to the other, so that both have the month (docs/contracts/vpn-month-v1.md). */
@JvmInline
value class MonthCode private constructor(val text: String) {
    /** All that our server gets of it. Nobody finds the code by it. */
    val secret: String
        get() = MessageDigest.getInstance("SHA-256").digest("ioGrid VPN month, code\n$text".toByteArray()).joinToString("") { "%02x".format(it) }

    companion object {
        private const val LETTERS = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
        private const val START = "iogrid-month:"

        /** As somebody types it, or as a camera reads it. null: it is none. */
        fun of(said: String): MonthCode? {
            val letters = said.trim().removePrefix(START).uppercase().filter { !it.isWhitespace() && it != '-' }
                .replace('I', '1').replace('L', '1').replace('O', '0')
            return if (letters.length == 20 && letters.all { it in LETTERS }) MonthCode(letters) else null
        }
    }
}

/**
 * The codes that this phone keeps. A month may have been paid with the one before, and the answer was lost: so that one stays
 * too, until our server says that nothing is left in it.
 */
data class MonthCodes(val now: MonthCode? = null, val before: List<MonthCode> = emptyList()) {
    /** One text, so that it is always kept whole. The first word is the code of now. */
    val text: String get() = (listOf(now?.text ?: "-") + before.map { it.text }).joinToString(" ")

    fun with(code: MonthCode) = MonthCodes(code, (before + listOfNotNull(now)).filter { it != code })

    fun without(code: MonthCode) = MonthCodes(now.takeIf { it != code }, before.filter { it != code })

    companion object {
        fun of(kept: String?): MonthCodes {
            val words = kept.orEmpty().split(' ').map(MonthCode::of)
            return MonthCodes(words.first(), words.drop(1).filterNotNull())
        }
    }
}

/** One of the devices of a month. */
data class Device(val id: String, val kind: String) {
    val name: String
        get() = when (kind) {
            "iphone" -> "iPhone"
            "ipad" -> "iPad"
            "mac" -> "Mac"
            "windows" -> "Windows"
            "android" -> "Android"
            "linux" -> "Linux"
            else -> "ioGrid"
        }

    /** Tells two phones apart: both show the same of each other. */
    val mark: String get() = id.take(4).uppercase()
}

/** Our server gives this phone no month for a code. [devices]: who is on it, when there is no place left. */
class Refusal(val why: Why, val devices: List<Device> = emptyList()) : Exception(why.name) {
    enum class Why { UNKNOWN, FULL, WORN_OUT, TAKEN_OFF }
}

/** What has happened to this phone without the person, who reads it once. */
enum class News { NEW_NUMBER, TAKEN_OFF }
