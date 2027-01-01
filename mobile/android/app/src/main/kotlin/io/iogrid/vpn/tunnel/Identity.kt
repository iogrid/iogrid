package io.iogrid.vpn.tunnel

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Log
import androidx.core.content.edit
import io.iogrid.vpn.core.Keys
import io.iogrid.vpn.core.News
import io.iogrid.vpn.core.Numbers
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.core.Trouble
import java.security.KeyStore
import java.security.SecureRandom
import java.util.Base64
import javax.crypto.AEADBadTagException
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/** Who this phone is for our server: a number that it has made up itself. */
class Identity private constructor(val number: String, val alone: Keys, val entry: Keys, val exit: Keys) {
    val customer = Numbers.customer(number)

    companion object {
        private var known: Identity? = null

        /** The one of this phone. Call it where waiting is allowed. */
        @Synchronized
        fun mine(context: Context): Identity {
            known?.let { return it }
            val vault = Vault(context)
            fun keys(name: String): Keys {
                val private = vault.read(name) ?: (Engine.newKey() ?: throw Trouble(Problem.BROKEN)).also { vault.write(name, it) }
                return Keys(private, Engine.publicKey(private) ?: throw Trouble(Problem.BROKEN))
            }
            // For the way through two computers one for each: the first cannot tell the second whom it has, and the second
            // cannot tell that it has had this phone without the first one between.
            return Identity(number(context), keys("alone"), keys("entry"), keys("exit")).also { known = it }
        }

        /** A new one is never made without a word, because a paid month belongs to the one before. */
        @Synchronized
        fun number(context: Context): String {
            val vault = Vault(context)
            vault.read(NUMBER)?.let { return it }
            val isLost = vault.has(NUMBER)
            return Numbers.number(ByteArray(8).also(SecureRandom()::nextBytes)).also { vault.write(NUMBER, it, if (isLost) News.NEW_NUMBER else null) }
        }

        private const val NUMBER = "number"
    }
}

/** Small texts, sealed with a key that never leaves the Keystore of Android. They are in no backup: nobody else could open them. */
internal class Vault(context: Context) {
    private val place = context.applicationContext.getSharedPreferences("vault", Context.MODE_PRIVATE)

    /** Nothing secret, and here so that it is written together with the new number. */
    var news: News?
        get() = place.getString(NEWS, null)?.let { kept -> News.entries.firstOrNull { it.name == kept } }
        set(value) = place.edit { putString(NEWS, value?.name) }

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

    fun write(name: String, text: String, news: News? = null) {
        val sealed = keystore {
            val cipher = Cipher.getInstance(FORM).apply { init(Cipher.ENCRYPT_MODE, key() ?: make(KEY)) }
            cipher.updateAAD(name.toByteArray())
            Base64.getEncoder().encodeToString(cipher.iv + cipher.doFinal(text.toByteArray()))
        }
        val isKept = place.edit().putString(name, sealed).apply { if (news != null) putString(NEWS, news.name) }.commit()
        if (!isKept) throw Trouble(Problem.BROKEN)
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

    private companion object {
        const val STORE = "AndroidKeyStore"
        const val KEY = "iogrid"
        const val FORM = "AES/GCM/NoPadding"
        const val NEWS = "news"
    }
}
