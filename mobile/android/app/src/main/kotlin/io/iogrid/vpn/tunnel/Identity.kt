package io.iogrid.vpn.tunnel

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyPermanentlyInvalidatedException
import android.security.keystore.KeyProperties
import androidx.core.content.edit
import io.iogrid.vpn.core.Keys
import io.iogrid.vpn.core.Numbers
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.core.Trouble
import java.security.GeneralSecurityException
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
            val number = vault.keep("number") { Numbers.number(ByteArray(8).also(SecureRandom()::nextBytes)) }
            fun keys(name: String): Keys {
                val private = vault.keep(name) { Engine.newKey() ?: throw Trouble(Problem.BROKEN) }
                return Keys(private, Engine.publicKey(private) ?: throw Trouble(Problem.BROKEN))
            }
            // For the way through two computers one for each: the first cannot tell the second whom it has, and the second
            // cannot tell that it has had this phone without the first one between.
            return Identity(number, keys("alone"), keys("entry"), keys("exit")).also { known = it }
        }
    }
}

/** Small texts, sealed with a key that never leaves the Keystore of Android. They are in no backup: nobody else could open them. */
private class Vault(context: Context) {
    private val place = context.applicationContext.getSharedPreferences("vault", Context.MODE_PRIVATE)

    fun keep(name: String, make: () -> String): String {
        place.getString(name, null)?.let { sealed -> open(name, sealed)?.let { return it } }
        val text = make()
        val cipher = Cipher.getInstance(FORM).apply { init(Cipher.ENCRYPT_MODE, key()) }
        cipher.updateAAD(name.toByteArray())
        val sealed = cipher.iv + cipher.doFinal(text.toByteArray())
        place.edit(commit = true) { putString(name, Base64.getEncoder().encodeToString(sealed)) }
        return text
    }

    /** null: its key has gone for good, so nobody opens it any more. Any other fault may pass, and then nobody makes up a new number. */
    private fun open(name: String, sealed: String): String? = try {
        val bytes = Base64.getDecoder().decode(sealed)
        val cipher = Cipher.getInstance(FORM).apply { init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(128, bytes, 0, 12)) }
        cipher.updateAAD(name.toByteArray())
        String(cipher.doFinal(bytes, 12, bytes.size - 12))
    } catch (_: AEADBadTagException) {
        null
    } catch (_: KeyPermanentlyInvalidatedException) {
        null
    } catch (_: GeneralSecurityException) {
        throw Trouble(Problem.BROKEN)
    }

    private fun key(): SecretKey {
        val store = KeyStore.getInstance(STORE).apply { load(null) }
        (store.getKey(KEY, null) as? SecretKey)?.let { return it }
        val how = KeyGenParameterSpec.Builder(KEY, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM).setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE).setKeySize(256).build()
        return KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, STORE).apply { init(how) }.generateKey()
    }

    private companion object {
        const val STORE = "AndroidKeyStore"
        const val KEY = "iogrid"
        const val FORM = "AES/GCM/NoPadding"
    }
}
