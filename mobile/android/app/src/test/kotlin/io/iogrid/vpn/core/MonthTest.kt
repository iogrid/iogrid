package io.iogrid.vpn.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/** The same numbers as in the tests of our server and of the iPhone app (docs/contracts/vpn-month-v1.md). */
class MonthTest {
    private val code = MonthCode.of("0123456789ABCDEFGHJK")!!
    private val other = MonthCode.of("7K3M9QWX2ABT4HNRZ5E8")!!

    @Test fun asOurServerKnowsIt() = assertEquals("86e286c9f691e82c03ff0058b133cf503db7865f552633f83fbf2caa1bcdae0e", code.secret)

    @Test fun asSomebodyTypesIt() {
        for (said in listOf(" 0123 4567 89ab cdef ghjk\n", "oi23-4567-89AB-CDEF-GHJK", "OL23456789ABCDEFGHJK", "iogrid-month:0123456789ABCDEFGHJK")) assertEquals(said, code, MonthCode.of(said))
        for (said in listOf("", "0123456789ABCDEFGHJ", "0123456789ABCDEFGHJKM", "0123456789ABCDEFGHJU", "https://iogrid.org/vpn")) assertNull(said, MonthCode.of(said))
    }

    @Test fun theOneBeforeStays() {
        assertEquals(MonthCodes(), MonthCodes.of(null))
        val both = MonthCodes().with(code).with(other)
        assertEquals(MonthCodes(other, listOf(code)), both)
        assertEquals(both, MonthCodes.of(both.text))
        assertEquals(MonthCodes(code, listOf(other)), both.with(code))
        assertEquals(MonthCodes(null, listOf(code)), MonthCodes.of(both.without(other).text))
    }
}
