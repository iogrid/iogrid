package io.iogrid.vpn.tunnel

import android.security.keystore.KeyGenParameterSpec
import io.iogrid.vpn.core.Answer
import io.iogrid.vpn.core.Device
import io.iogrid.vpn.core.MonthCode
import io.iogrid.vpn.core.MonthCodes
import io.iogrid.vpn.core.News
import io.iogrid.vpn.core.Plan
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.core.Refusal
import io.iogrid.vpn.core.Trouble
import kotlinx.coroutines.test.runTest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import java.io.InputStream
import java.io.OutputStream
import java.security.Key
import java.security.KeyStoreSpi
import java.security.Provider
import java.security.ProviderException
import java.security.SecureRandom
import java.security.Security
import java.security.cert.Certificate
import java.security.spec.AlgorithmParameterSpec
import java.util.Collections
import java.util.Date
import java.util.Enumeration
import javax.crypto.KeyGeneratorSpi
import javax.crypto.SecretKey
import javax.crypto.spec.SecretKeySpec

/** The number of the phone, and a paid month with it, when the Keystore of Android loses its key or falls. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class KeystoreTest {
    private val app = RuntimeEnvironment.getApplication()
    private val code = MonthCode.of("0123456789ABCDEFGHJK")!!
    private val asked = mutableListOf<String>()
    private val month = Answer(200, """{"paid_until":"2099-01-31T00:00:00Z","used_bytes":1,"free_bytes":2147483648,"months":1,"complete":true,"devices":[]}""")
    private val free = Answer(200, """{"used_bytes":1,"free_bytes":2147483648}""")

    @Before fun begin() {
        Security.addProvider(SafeProvider())
    }

    @After fun clean() {
        Security.removeProvider("AndroidKeyStore")
        Safe.keys.clear()
        Safe.falls = false
    }

    private fun pass(answer: (String) -> Answer) = Pass(Vault(app), { Identity.number(app) }) { path, body, _ ->
        asked += path + body?.let { if ("\"back\":true" in it) " back" else "" }.orEmpty()
        answer(path)
    }

    @Test fun theNumberStays() {
        val number = Identity.number(app)
        assertEquals(number, Identity.number(app))
        assertNull(Vault(app).news)
    }

    @Test fun aLostKeyMakesANewNumberAndSaysSo() {
        val number = Identity.number(app)
        Safe.keys.clear()
        val now = Identity.number(app)
        assertNotEquals(number, now)
        assertEquals(now, Identity.number(app))
        assertEquals(News.NEW_NUMBER, Vault(app).news)
    }

    /** An old Android then says that it has no key. */
    @Test fun aKeystoreThatDoesNotAnswerTakesNoNumberAway() {
        val number = Identity.number(app)
        val keys = HashMap(Safe.keys)
        Safe.keys.clear()
        Safe.falls = true
        assertEquals(Problem.NO_KEY, assertThrows(Trouble::class.java) { Identity.number(app) }.problem)
        Safe.keys.putAll(keys)
        Safe.falls = false
        assertEquals(number, Identity.number(app))
        assertNull(Vault(app).news)
    }

    @Test fun noFaultOfAKeystoreGetsOut() {
        Safe.falls = true
        assertEquals(Problem.NO_KEY, assertThrows(Trouble::class.java) { Identity.number(app) }.problem)
        Security.removeProvider("AndroidKeyStore")
        assertEquals(Problem.NO_KEY, assertThrows(Trouble::class.java) { Identity.number(app) }.problem)
    }

    @Test fun aPhoneWithANewNumberHasItsMonthAgainByTheCode() = runTest {
        Identity.number(app)
        Safe.keys.clear()
        val pass = pass { if (it == "months") month else free }
        pass.refresh()
        assertEquals(News.NEW_NUMBER, pass.news.value)
        assertNull(pass.plan.value?.paidUntil)
        pass.enter(code)
        assertNull(pass.news.value)
        assertEquals("2099-01-31T00:00:00Z", pass.plan.value?.paidUntil)
        // And at every start, so that the month after this one is found.
        pass(asked.also { it.clear() }.let { { month } }).refresh()
        assertEquals(listOf("months"), asked)
    }

    @Test fun anotherDeviceGivesItsPlace() = runTest {
        var isFree = false
        val pass = pass { path ->
            when {
                path == "months/take-off" -> Answer(204, "").also { isFree = true }
                isFree -> month
                else -> Answer(409, """{"code":"month_full","message":"","devices":[{"device":"b41c9","kind":"iphone","this":false}]}""")
            }
        }
        val refusal = runCatching { pass.enter(code) }.exceptionOrNull() as Refusal
        assertEquals(Refusal.Why.FULL, refusal.why)
        assertEquals(listOf("iPhone B41C"), refusal.devices.map { "${it.name} ${it.mark}" })
        assertEquals(MonthCodes(), MonthCodes.of(Vault(app).read("codes")))
        pass.enter(code, insteadOf = refusal.devices.first())
        assertEquals(listOf("months back", "months/take-off", "months back"), asked)
        assertEquals(MonthCodes(code), MonthCodes.of(Vault(app).read("codes")))
    }

    @Test fun whoWasTakenOffReadsIt() = runTest {
        pass { month }.enter(code)
        val pass = pass { if (it == "months") Answer(409, """{"code":"taken_off","message":""}""") else free }
        pass.refresh()
        assertEquals(News.TAKEN_OFF, pass.news.value)
        assertEquals(Plan(1, 2_147_483_648), pass.plan.value)
        pass.forget()
        asked.clear()
        pass.refresh()
        assertEquals(listOf(true), asked.map { it.startsWith("customers/") })
        assertNull(pass.news.value)
    }

    @Test fun nothingIsLostWithoutAnAnswer() = runTest {
        val pass = pass { month }
        pass.enter(code)
        val later = pass { Answer(503, "") }
        later.refresh()
        assertNull(later.plan.value)
        assertNull(later.news.value)
        assertEquals(Problem.SERVICE_DOWN, (runCatching { later.enter(code, Device("b41c9", "iphone")) }.exceptionOrNull() as Trouble).problem)
        assertEquals(MonthCodes(code), MonthCodes.of(Vault(app).read("codes")))
    }
}

/** A Keystore of Android that can lose its keys, or fall. */
internal object Safe {
    val keys = HashMap<String, Key>()
    var falls = false
}

private class SafeStore : KeyStoreSpi() {
    override fun engineGetKey(alias: String, password: CharArray?): Key? = Safe.keys[alias]
    override fun engineGetCertificateChain(alias: String): Array<Certificate>? = null
    override fun engineGetCertificate(alias: String): Certificate? = null
    override fun engineGetCreationDate(alias: String) = Date()
    override fun engineSetKeyEntry(alias: String, key: Key, password: CharArray?, chain: Array<out Certificate>?) = Unit
    override fun engineSetKeyEntry(alias: String, key: ByteArray, chain: Array<out Certificate>?) = Unit
    override fun engineSetCertificateEntry(alias: String, cert: Certificate?) = Unit
    override fun engineDeleteEntry(alias: String) = Unit
    override fun engineAliases(): Enumeration<String> = Collections.enumeration(Safe.keys.keys)
    override fun engineContainsAlias(alias: String) = alias in Safe.keys
    override fun engineSize() = Safe.keys.size
    override fun engineIsKeyEntry(alias: String) = true
    override fun engineIsCertificateEntry(alias: String) = false
    override fun engineGetCertificateAlias(cert: Certificate?): String? = null
    override fun engineStore(stream: OutputStream?, password: CharArray?) = Unit
    override fun engineLoad(stream: InputStream?, password: CharArray?) = Unit
}

private class SafeKeys : KeyGeneratorSpi() {
    private var alias = ""
    override fun engineInit(random: SecureRandom?) = Unit
    override fun engineInit(params: AlgorithmParameterSpec?, random: SecureRandom?) {
        alias = (params as KeyGenParameterSpec).keystoreAlias
    }
    override fun engineInit(size: Int, random: SecureRandom?) = Unit
    override fun engineGenerateKey(): SecretKey {
        // As Android says it.
        if (Safe.falls) throw ProviderException("Keystore key generation failed")
        return SecretKeySpec(ByteArray(32).also(SecureRandom()::nextBytes), "AES").also { Safe.keys[alias] = it }
    }
}

@Suppress("DEPRECATION")
internal class SafeProvider : Provider("AndroidKeyStore", 1.0, "") {
    override fun getService(type: String, algorithm: String): Service? = when (type to algorithm) {
        "KeyStore" to "AndroidKeyStore" -> object : Service(this, type, algorithm, SafeStore::class.java.name, null, null) {
            override fun newInstance(parameter: Any?): Any = SafeStore()
        }
        "KeyGenerator" to "AES" -> object : Service(this, type, algorithm, SafeKeys::class.java.name, null, null) {
            override fun newInstance(parameter: Any?): Any = SafeKeys()
        }
        else -> null
    }
}
