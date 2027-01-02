package io.iogrid.vpn.tunnel

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.core.Trouble
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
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

/** What the phone keeps, when the Keystore of Android loses its key or falls. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class KeystoreTest {
    private val vault = Vault(RuntimeEnvironment.getApplication())

    @Before fun begin() {
        Security.addProvider(SafeProvider())
    }

    @After fun clean() {
        Security.removeProvider("AndroidKeyStore")
        Safe.keys.clear()
        Safe.falls = false
    }

    private fun faultOfReading() = assertThrows(Trouble::class.java) { vault.read(Vault.DEVICE) }.problem

    @Test fun aTextStaysAndIsNotTheOneOfAnotherName() {
        vault.write(Vault.DEVICE, "a key")
        assertEquals("a key", vault.read(Vault.DEVICE))
        val place = RuntimeEnvironment.getApplication().getSharedPreferences("vault", Context.MODE_PRIVATE)
        val sealed = place.getString(Vault.DEVICE, null)!!
        assertFalse("a key" in sealed)
        place.edit().putString(Vault.LEFT, sealed).commit()
        assertNull(vault.read(Vault.LEFT))
    }

    @Test fun aLostKeyOfAndroidIsNoFaultAndTheNextTextStaysAgain() {
        vault.write(Vault.DEVICE, "a key")
        Safe.keys.clear()
        assertNull(vault.read(Vault.DEVICE))
        assertTrue(vault.has(Vault.DEVICE))
        vault.write(Vault.DEVICE, "another")
        assertEquals("another", vault.read(Vault.DEVICE))
    }

    /** An old Android then says that it has no key. */
    @Test fun aKeystoreThatDoesNotAnswerTakesNothingAway() {
        vault.write(Vault.DEVICE, "a key")
        val keys = HashMap(Safe.keys)
        Safe.keys.clear()
        Safe.falls = true
        assertEquals(Problem.NO_KEY, faultOfReading())
        assertEquals(Problem.NO_KEY, assertThrows(Trouble::class.java) { vault.change(mapOf(Vault.DEVICE to null, Vault.SIGN_IN to "x")) }.problem)
        Safe.keys.putAll(keys)
        Safe.falls = false
        assertEquals("a key", vault.read(Vault.DEVICE))
    }

    @Test fun noFaultOfAKeystoreGetsOut() {
        vault.write(Vault.DEVICE, "a key")
        Security.removeProvider("AndroidKeyStore")
        assertEquals(Problem.NO_KEY, faultOfReading())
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
