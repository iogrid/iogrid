package io.iogrid.vpn.tunnel

import io.iogrid.vpn.core.Answer
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.IOException
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.URL

class WebTest {
    private fun said(answer: () -> InputStream) = runCatching {
        runBlocking {
            Web.carry(null) {
                object : HttpURLConnection(URL("https://example.com")) {
                    override fun connect() = Unit
                    override fun disconnect() = Unit
                    override fun usingProxy() = false
                    override fun getResponseCode() = 200
                    override fun getInputStream() = answer()
                }
            }
        }
    }

    @Test fun anAnswerComesWhole() {
        val text = "ü".repeat(20_000)
        assertEquals(Answer(200, text), said { text.byteInputStream() }.getOrThrow())
    }

    @Test fun nothingIsAskedOverAConnectionOfBefore() {
        val asked = object : HttpURLConnection(URL("https://example.com")) {
            override fun connect() = Unit
            override fun disconnect() = Unit
            override fun usingProxy() = false
            override fun getResponseCode() = 200
            override fun getInputStream() = "".byteInputStream()
        }
        runBlocking { Web.carry(null) { asked } }
        assertEquals("close", asked.getRequestProperty("Connection"))
    }

    @Test fun anAnswerWithoutAnEndEnds() {
        var read = 0L
        val endless = object : InputStream() {
            override fun read() = 'x'.code
            override fun read(into: ByteArray, from: Int, most: Int) = most.also { read += it }
        }
        assertTrue(said { endless }.exceptionOrNull() is IOException)
        assertTrue(read < 2 * Web.LONGEST)
    }

    @Test fun nothingThatGoesWrongThereEndsTheApp() {
        assertTrue(said { throw IllegalStateException("no such thing") }.exceptionOrNull() is IOException)
    }
}
