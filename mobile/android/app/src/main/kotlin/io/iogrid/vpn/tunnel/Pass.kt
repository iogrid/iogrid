package io.iogrid.vpn.tunnel

import android.content.Context
import io.iogrid.vpn.core.Answer
import io.iogrid.vpn.core.Coordinator
import io.iogrid.vpn.core.Device
import io.iogrid.vpn.core.MonthCode
import io.iogrid.vpn.core.MonthCodes
import io.iogrid.vpn.core.News
import io.iogrid.vpn.core.Numbers
import io.iogrid.vpn.core.Plan
import io.iogrid.vpn.core.Refusal
import io.iogrid.vpn.core.Trouble
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext

/** What this phone has at our server: its free share, or a month that somebody has paid on another device. */
class Pass internal constructor(
    private val vault: Vault, private val number: () -> String,
    private val ask: suspend (path: String, body: String?, key: String?) -> Answer,
) {
    private val turn = Mutex()
    private val toldPlan = MutableStateFlow<Plan?>(null)
    private val toldNews = MutableStateFlow(vault.news)

    /** null: not known yet. */
    val plan: StateFlow<Plan?> = toldPlan

    val news: StateFlow<News?> = toldNews

    /** Also finds the months that were paid after the first one. Without an answer everything stays as it was. */
    suspend fun refresh() = alone {
        try {
            val number = number()
            toldNews.value = vault.news
            val now = ofCode(number) ?: Coordinator.plan(ask("customers/${Numbers.customer(number)}/plan", null, number))
            if (now != null) toldPlan.value = now
        } catch (_: Trouble) {
        }
    }

    /** A person has entered the code here, so a phone that was taken off is on the month again. It can take the place of a device that is on it. */
    suspend fun enter(code: MonthCode, insteadOf: Device? = null) = alone {
        val number = number()
        if (insteadOf != null) Coordinator.takenOff(ask("months/take-off", Coordinator.monthBody(number, code, off = insteadOf), null))
        val now = join(number, code, isBack = true)
        keep(codes().with(code))
        toldPlan.value = now
        tell(null)
    }

    /** The person has read it. */
    fun forget() = tell(null)

    private suspend fun ofCode(number: String): Plan? {
        for (code in codes().before) if (isOver(number, code)) keep(codes().without(code))
        val now = codes().now ?: return null
        return try {
            join(number, now)
        } catch (refusal: Refusal) {
            if (refusal.why == Refusal.Why.TAKEN_OFF) {
                keep(codes().without(now))
                tell(News.TAKEN_OFF)
            }
            null
        }
    }

    /** Nothing that was paid with this code is left. */
    private suspend fun isOver(number: String, code: MonthCode) = try {
        join(number, code).isComplete
    } catch (refusal: Refusal) {
        refusal.why == Refusal.Why.UNKNOWN || refusal.why == Refusal.Why.TAKEN_OFF
    }

    private suspend fun join(number: String, code: MonthCode, isBack: Boolean = false): Plan =
        Coordinator.month(ask("months", Coordinator.monthBody(number, code, isBack), null))

    private fun codes() = MonthCodes.of(vault.read(CODES))

    private fun keep(codes: MonthCodes) = vault.write(CODES, codes.text)

    private fun tell(what: News?) {
        vault.news = what
        toldNews.value = what
    }

    /** One after the other, and to the end: somebody who closes the page has the month all the same. */
    private suspend fun alone(what: suspend () -> Unit) = withContext(NonCancellable + Dispatchers.IO) { turn.withLock { what() } }

    companion object {
        private const val CODES = "codes"
        @Volatile private var one: Pass? = null
        fun of(context: Context): Pass = one ?: synchronized(this) {
            one ?: context.applicationContext.let { Pass(Vault(it), { Identity.number(it) }, Web(it)::ask) }.also { one = it }
        }
    }
}
