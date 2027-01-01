package io.iogrid.vpn.core

import java.security.MessageDigest

/** The number that stands for a phone. It has made it up itself: no name, no mail, no phone number. */
object Numbers {
    /** 16 digits out of 8 bytes. */
    fun number(bytes: ByteArray): String {
        val whole = bytes.take(8).fold(0UL) { sum, b -> (sum shl 8) or (b.toInt() and 0xff).toULong() }
        return (whole % 10_000_000_000_000_000UL).toString().padStart(16, '0')
    }

    /** As our server makes it from the number (billing-svc, deriveConsumerWorkspaceID): a UUID of version 5 (RFC 4122). */
    fun customer(number: String): String {
        val space = "6f3b27aa9b415f108d6e1c2a90b4e8d3".chunked(2).map { it.toInt(16).toByte() }.toByteArray()
        val b = MessageDigest.getInstance("SHA-1").digest(space + number.toByteArray()).copyOf(16)
        b[6] = (b[6].toInt() and 0x0f or 0x50).toByte()
        b[8] = (b[8].toInt() and 0x3f or 0x80).toByte()
        val hex = b.joinToString("") { "%02x".format(it) }
        return listOf(0 to 8, 8 to 12, 12 to 16, 16 to 20, 20 to 32).joinToString("-") { (from, to) -> hex.substring(from, to) }
    }

    fun shown(number: String): String = number.chunked(4).joinToString(" ")
}
