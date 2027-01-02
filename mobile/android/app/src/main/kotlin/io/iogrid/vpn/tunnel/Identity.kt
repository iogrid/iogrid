package io.iogrid.vpn.tunnel

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Log
import io.iogrid.vpn.core.Device
import io.iogrid.vpn.core.Keys
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.core.Trouble
import java.security.KeyStore
import java.util.Base64
import javax.crypto.AEADBadTagException
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/** Who this phone is for our server: the key that it got when somebody signed in, and its keys of WireGuard. */
class Identity private constructor(private val device: Device, val alone: Keys, val entry: Keys, val exit: Keys) {
    val key: String get() = device.key
    val customer: String get() = device.customer

    companion object {
        private var known: Identity? = null

        /** Nobody is signed in: then there is none, and nothing takes its place. Call it where waiting is allowed. */
        @Synchronized
        fun mine(context: Context): Identity {
            val vault = Vault(context)
            val device = Device.of(vault.read(Vault.DEVICE)) ?: throw Trouble(Problem.SIGN_IN)
            known?.takeIf { it.key == device.key }?.let { return it }
            fun keys(name: String): Keys {
                val private = vault.read(name) ?: (Engine.newKey() ?: throw Trouble(Problem.BROKEN)).also { vault.write(name, it) }
                return Keys(private, Engine.publicKey(private) ?: throw Trouble(Problem.BROKEN))
            }
            // For the way through two computers one for each: the first cannot tell the second whom it has, and the second
            // cannot tell that it has had this phone without the first one between.
            return Identity(device, keys("alone"), keys("entry"), keys("exit")).also { known = it }
        }
    }
}

/** Small texts, sealed with a key that never leaves the Keystore of Android. They are in no backup: nobody else could open them. */
internal class Vault(context: Context) {
    private val place = context.applicationContext.getSharedPreferences("vault", Context.MODE_PRIVATE)

    /** Also when nobody can open it any more. */
    fun has(name: String): Boolean = place.contains(name)

    /** null: there is none, or its key has gone for good. Any other fault may pass. */
    fun read(name: String): String? {
        val sealed = place.getString(name, null) ?: return null
        return keystore {
            val bytes = Base64.getDecoder().decode(sealed)
            val key = key() ?: return@keystore null
            val cipher = Cipher.getInstance(FORM).apply { init(Cipher.DECRYPT_MODE, key, GCMParameterSpec(128, bytes, 0, 12)) }
            cipher.updateAAD(name.toByteArray())
            try {
                String(cipher.doFinal(bytes, 12, bytes.size - 12))
            } catch (_: AEADBadTagException) {
                null
            }
        }
    }

    fun write(name: String, text: String) = change(mapOf(name to text))

    /** All of it or nothing. null: that one goes. */
    fun change(what: Map<String, String?>) {
        val sealed = what.mapValues { (name, text) -> text?.let { seal(name, it) } }
        val all = place.edit()
        sealed.forEach { (name, text) -> all.putString(name, text) }
        if (!all.commit()) throw Trouble(Problem.BROKEN)
    }

    private fun seal(name: String, text: String): String = keystore {
        val cipher = Cipher.getInstance(FORM).apply { init(Cipher.ENCRYPT_MODE, key() ?: make(KEY)) }
        cipher.updateAAD(name.toByteArray())
        Base64.getEncoder().encodeToString(cipher.iv + cipher.doFinal(text.toByteArray()))
    }

    /** null: Android has it no more, or never had. */
    private fun key(): SecretKey? {
        find()?.let { return it }
        if (place.all.isEmpty()) return null
        // An old Android says so too when its Keystore does not answer at all. Then it makes no key either, and that is a fault
        // that may pass: a new key in this place would end the old one.
        make("probe")
        return find()
    }

    private fun find() = KeyStore.getInstance(STORE).apply { load(null) }.getKey(KEY, null) as? SecretKey

    private fun make(name: String): SecretKey {
        val how = KeyGenParameterSpec.Builder(name, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM).setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE).setKeySize(256).build()
        return KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, STORE).apply { init(how) }.generateKey()
    }

    /** The Keystores of the makers fall in ways that Android does not promise, also with a RuntimeException. */
    private fun <T> keystore(what: () -> T): T = try {
        what()
    } catch (error: Exception) {
        Log.w("ioGrid", "the Keystore", error)
        throw Trouble(Problem.NO_KEY)
    }

    companion object {
        /** The key of this phone, and the sign-in of the person. */
        const val DEVICE = "device"
        const val SIGN_IN = "sign-in"

        /** The name of a key of this phone that is still to be ended. */
        const val LEFT = "left"

        /** What belongs to one sign-in alone. Nobody can tell by it that it is the same phone as before. */
        val OF_BEFORE = listOf("alone", "entry", "exit", "number", "codes")

        private const val STORE = "AndroidKeyStore"
        private const val KEY = "iogrid"
        private const val FORM = "AES/GCM/NoPadding"
    }
}
