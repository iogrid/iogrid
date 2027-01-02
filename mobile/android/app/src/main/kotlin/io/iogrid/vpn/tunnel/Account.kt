package io.iogrid.vpn.tunnel

import android.content.Context
import android.os.Build
import android.provider.Settings
import androidx.annotation.StringRes
import io.iogrid.vpn.R
import io.iogrid.vpn.core.Answer
import io.iogrid.vpn.core.Balance
import io.iogrid.vpn.core.Coordinator
import io.iogrid.vpn.core.Device
import io.iogrid.vpn.core.Hop
import io.iogrid.vpn.core.Order
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.core.Session
import io.iogrid.vpn.core.SignIn
import io.iogrid.vpn.core.Trouble
import io.iogrid.vpn.core.isAddress
import io.iogrid.vpn.ui.title
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import java.security.SecureRandom
import java.util.Base64

/** How far somebody is with the sign-in. */
sealed interface Step {
    data object Address : Step

    /** Six digits are on their way to this address. */
    data class Code(val address: String) : Step
    data class In(val address: String) : Step
}

/** What is wrong: words of the app, or what our server itself says. */
data class Wrong(@StringRes val words: Int = R.string.nothing_lost, val said: String? = null)

/**
 * Who is signed in on this phone (docs/contracts/account-app-v1.md). The sign-in of the person stays in here; the tunnel gets the
 * key of this phone and nothing else. So the VPN goes on when the sign-in has run out, and ends within a minute when the person
 * ends the key on another device.
 */
class Account internal constructor(
    private val vault: Vault, private val name: () -> String, private val ask: suspend (Question) -> Answer,
    private val leave: () -> Unit, private val now: () -> Long = System::currentTimeMillis,
) {
    private val turn = Mutex()
    private val random = SecureRandom()

    private val toldStep = MutableStateFlow(
        when {
            vault.has(Vault.DEVICE) -> Step.In("")
            vault.has(Vault.SIGN_IN) -> null
            else -> Step.Address
        },
    )

    /** null: not read yet. */
    val step: StateFlow<Step?> = toldStep

    private val toldWrong = MutableStateFlow<Wrong?>(null)
    val wrong: StateFlow<Wrong?> = toldWrong

    private val toldBusy = MutableStateFlow(false)
    val isBusy: StateFlow<Boolean> = toldBusy

    private val toldBalance = MutableStateFlow<Balance?>(null)

    /** null: not known yet. */
    val balance: StateFlow<Balance?> = toldBalance

    val isIn: Boolean get() = step.value is Step.In

    suspend fun askForCode(typed: String): Boolean = doing {
        val address = typed.trim()
        if (!isAddress(address)) throw Refused(R.string.no_address)
        // Asked once more for the same address, the secret stays: a mail whose answer was lost on the way counts too.
        val secret = signIn()?.takeIf { it.isWaiting && it.address == address }?.secret
            ?: Base64.getEncoder().encodeToString(ByteArray(32).also(random::nextBytes))
        val answer = ask(Question("POST", "v1/auth/code", Coordinator.body("email" to address, "browser" to secret)))
        when (answer.status) {
            in 200..299 -> Unit
            400 -> throw Refused(R.string.no_address)
            429 -> throw Refused(R.string.many_tries)
            else -> throw Trouble(Problem.SERVICE_DOWN)
        }
        // The phone may end the app while the person reads the mail.
        vault.write(Vault.SIGN_IN, SignIn(address, secret).text())
        toldStep.value = Step.Code(address)
    }

    suspend fun useCode(code: String): Boolean = doing {
        val asked = signIn()?.takeIf { it.isWaiting } ?: return@doing
        val answer = ask(Question("POST", "v1/auth/code/use", Coordinator.body("email" to asked.address, "browser" to asked.secret, "code" to code)))
        val fresh = Coordinator.signIn(answer, asked.address) ?: when (answer.status) {
            400, 403 -> throw Refused(R.string.wrong_code)
            401 -> throw Refused(R.string.not_invited)
            410 -> throw Refused(R.string.old_code)
            429 -> throw Refused(R.string.many_wrong)
            else -> throw Trouble(Problem.SERVICE_DOWN)
        }
        vault.write(Vault.SIGN_IN, fresh.text())
        toldStep.value = Step.In(fresh.address)
        try {
            makeKey()
            weigh()
            endLeft()
        } catch (_: Trouble) {
            // The next look or the next connection does it.
        }
    }

    suspend fun changeAddress() = alone { forget() }

    /** Ends the key of this phone first. Without an answer to that everything stays as it is, and the person reads why. */
    suspend fun signOut(): Boolean = doing {
        val device = device()
        var left: String? = null
        if (device != null) {
            try {
                if (!end(device.id)) throw Trouble(Problem.SERVICE_DOWN)
            } catch (trouble: Trouble) {
                if (trouble.problem != Problem.SIGN_IN) throw trouble
                // The sign-in has run out, and only that can end a key. The next one does.
                left = device.id
            }
        }
        val refresh = signIn()?.refresh.orEmpty()
        if (refresh.isNotEmpty()) runCatching { ask(Question("POST", "v1/auth/sign-out", Coordinator.body("refresh_token" to refresh))) }
        forget()
        if (left != null) vault.write(Vault.LEFT, left)
        leave()
    }

    /** Somebody has the page in front. Without an answer everything stays as it was. */
    suspend fun look() = alone {
        try {
            load()
            if (isIn) {
                makeKey()
                weigh()
                endLeft()
            }
        } catch (_: Trouble) {
            if (step.value == null) toldStep.value = Step.Address
        }
    }

    /** This phone has a key afterwards, or the reason why not is thrown. */
    suspend fun settle() {
        if (device() != null) return
        alone {
            load()
            if (!isIn) throw Trouble(Problem.SIGN_IN)
            makeKey()
        }
    }

    // What the tunnel asks. It knows the key of this phone from its order.

    suspend fun session(order: Order, question: String): Session {
        val answer = ask(Question("POST", "v1/vpn/sessions/mobile", Coordinator.sessionBody(order, question)))
        heard(answer, order.account)
        return Coordinator.session(answer)
    }

    suspend fun follow(hop: Hop): Problem? = try {
        val answer = ask(Question("GET", "v1/vpn/sessions/${hop.session.id}", key = hop.order.account))
        heard(answer, hop.order.account)
        Coordinator.end(answer)
    } catch (_: Trouble) {
        null
    }

    private suspend fun heard(answer: Answer, key: String) {
        val purse = Coordinator.purse(answer)
        if (purse != null && isIn) toldBalance.update { Balance(purse, isGiftWaiting = purse.isEmpty && it?.isGiftWaiting == true) }
        // Somebody may have signed in anew meanwhile.
        if (answer.status == 401) alone { if (device()?.key == key) forget(SIGNED_OUT) }
    }

    private fun device() = Device.of(vault.read(Vault.DEVICE))

    private fun signIn() = SignIn.of(vault.read(Vault.SIGN_IN))

    private fun load() {
        val kept = signIn()
        when {
            device() != null -> toldStep.value = Step.In(kept?.address.orEmpty())
            kept?.isWaiting == true -> toldStep.value = Step.Code(kept.address)
            kept != null -> toldStep.value = Step.In(kept.address)
            // Android has lost the key of the vault, and everything in it.
            vault.has(Vault.DEVICE) || vault.has(Vault.SIGN_IN) -> forget(SIGNED_OUT)
            else -> toldStep.value = Step.Address
        }
    }

    private suspend fun makeKey() {
        if (device() != null) return
        val answer = inside("POST", "api/v1/vpn/devices", Coordinator.body("name" to name()))
        if (answer.status == 409) {
            forget(Wrong(said = Coordinator.message(answer)))
            throw Trouble(Problem.SIGN_IN)
        }
        if (answer.status == 429) throw Trouble(Problem.MANY_TRIES)
        val device = Coordinator.device(answer) ?: throw Trouble(Problem.SERVICE_DOWN)
        try {
            vault.change(Vault.OF_BEFORE.associateWith { null } + (Vault.DEVICE to device.text()))
        } catch (trouble: Trouble) {
            // Nobody has this key, so it must not stay good.
            runCatching { end(device.id) }
            throw trouble
        }
    }

    private suspend fun endLeft() {
        val left = vault.read(Vault.LEFT) ?: return
        // 404 says only that it is not a key of this person: it waits for the one before.
        if (isIn && inside("DELETE", "api/v1/vpn/devices/$left").status in 200..299) vault.change(mapOf(Vault.LEFT to null))
    }

    /** false: nobody has said that this key is over. */
    private suspend fun end(id: String): Boolean = inside("DELETE", "api/v1/vpn/devices/$id").status.let { it in 200..299 || it == 404 }

    private suspend fun weigh() {
        val device = device() ?: return
        val answer = ask(Question("GET", "v1/vpn/customers/${device.customer}/plan", key = device.key))
        if (answer.status == 401) {
            forget(SIGNED_OUT)
            return leave()
        }
        val purse = Coordinator.purse(answer) ?: return
        // Only the sign-in is told of a gift that has not come yet, and asks for it once more by that.
        val waiting = if (purse.isEmpty) runCatching { Coordinator.balance(inside("GET", "api/v1/vpn/balance")) }.getOrNull() else null
        toldBalance.value = waiting ?: Balance(purse, isGiftWaiting = false)
    }

    private suspend fun inside(method: String, path: String, body: String? = null): Answer {
        var mine = signIn() ?: throw Trouble(Problem.SIGN_IN)
        if (mine.ends < now() + 30_000) mine = renew(mine)
        val answer = ask(Question(method, path, body, access = mine.access))
        return if (answer.status != 401) answer else ask(Question(method, path, body, access = renew(mine).access))
    }

    private suspend fun renew(old: SignIn): SignIn {
        if (old.refresh.isNotEmpty()) {
            val answer = ask(Question("POST", "v1/auth/refresh", Coordinator.body("refresh_token" to old.refresh)))
            Coordinator.signIn(answer, old.address)?.let { fresh ->
                vault.write(Vault.SIGN_IN, fresh.text())
                return fresh
            }
            if (answer.status != 401) throw Trouble(Problem.SERVICE_DOWN)
        }
        // It has run out, or the answer to the last renewal was lost. Whoever has a key needs no sign-in.
        if (device() == null) forget(SIGNED_OUT) else vault.write(Vault.SIGN_IN, SignIn(old.address).text())
        throw Trouble(Problem.SIGN_IN)
    }

    private fun forget(why: Wrong? = null) {
        vault.change((Vault.OF_BEFORE + Vault.DEVICE + Vault.SIGN_IN).associateWith { null })
        toldWrong.value = why
        toldBalance.value = null
        toldStep.value = Step.Address
    }

    private class Refused(val words: Int) : Exception()

    /** What a person has asked for. A second tap is the same question. true: there was an answer, be it a no. */
    private suspend fun doing(what: suspend () -> Unit): Boolean {
        if (!toldBusy.compareAndSet(expect = false, update = true)) return false
        var isAnswered = true
        alone {
            toldWrong.value = null
            try {
                what()
            } catch (refused: Refused) {
                toldWrong.value = Wrong(refused.words)
            } catch (trouble: Trouble) {
                toldWrong.value = Wrong(if (trouble.problem == Problem.SERVICE_DOWN) R.string.nothing_lost else trouble.problem.title)
                isAnswered = false
            } finally {
                toldBusy.value = false
            }
        }
        return isAnswered
    }

    /** One after the other, and to the end, also when the person closes the page. */
    private suspend fun alone(what: suspend () -> Unit) = withContext(NonCancellable + Dispatchers.IO) { turn.withLock { what() } }

    companion object {
        private val SIGNED_OUT = Wrong(R.string.signed_out)

        /** The test of a page puts its own here. */
        @Volatile internal var one: Account? = null
        fun of(context: Context): Account = one ?: synchronized(this) {
            one ?: context.applicationContext.let { app -> Account(Vault(app), { name(app) }, Web(app)::ask, leave = { Vpn.end(app) }) }.also { one = it }
        }

        /** As the person calls this phone, for the list of devices. Our server takes 60 characters. */
        internal fun name(context: Context): String {
            val name = Settings.Global.getString(context.contentResolver, Settings.Global.DEVICE_NAME).orEmpty().ifBlank { Build.MODEL }
                .filterNot(Char::isISOControl).trim()
            return name.substring(0, name.offsetByCodePoints(0, name.codePointCount(0, name.length).coerceAtMost(60))).ifEmpty { "Android" }
        }
    }
}
