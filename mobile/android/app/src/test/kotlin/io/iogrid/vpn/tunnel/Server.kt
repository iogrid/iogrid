package io.iogrid.vpn.tunnel

import android.content.Context
import io.iogrid.vpn.core.Answer
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.core.Trouble
import kotlinx.coroutines.runBlocking
import org.json.JSONObject
import java.time.Instant
import java.util.concurrent.CopyOnWriteArrayList

/** Our server, as docs/contracts/account-app-v1.md has it, for one person. Each renewal counts once, as there. */
internal class Server(private val app: Context) {
    val questions = CopyOnWriteArrayList<Question>()
    val asked get() = questions.map(::name)
    /** In the place of the usual answer. null: none arrives. */
    val says = HashMap<String, suspend () -> Answer?>()
    var available = 1_600_000_000L
    var isGiftWaiting = false
    /** The clock of the phone, and how often its VPN was told to go off. */
    var time = 1_800_000_000_000L
    var ends = 0
    private var access = ""
    private var until = 0L
    private var count = 0
    private val renewed = HashSet<String>()
    private val over = HashSet<String>()

    fun phone(at: Context = app) = Account(Vault(at), { "A phone" }, ::answer, { ends++ }, { time })

    fun signedIn(): Account = phone().also { runBlocking { it.askForCode(ADDRESS); it.useCode("123456") } }

    /** As the person does it on another device. */
    fun endKey(name: String) { over += name }

    private fun name(what: Question) = "${what.method} ${what.path}"

    private fun tokens(): Answer {
        count++
        access = "access $count"
        until = time + 900_000
        return Answer(200, """{"access_token":"$access","refresh_token":"refresh $count","access_token_expires_at":"${Instant.ofEpochMilli(until)}","user":{"primary_email":"$ADDRESS"}}""")
    }

    private suspend fun answer(what: Question): Answer {
        questions += what
        val name = name(what)
        says[name]?.let { return it() ?: throw Trouble(Problem.SERVICE_DOWN) }
        if (what.path.startsWith("api/") && (what.access != access || time >= until) || what.key in over) return Answer(401, "")
        val purse = """"available":"$available","price_per_gb":"1000000000""""
        return when {
            name == "POST v1/auth/code" -> Answer(202, "{}")
            name == "POST v1/auth/code/use" -> tokens()
            name == "POST v1/auth/refresh" -> if (renewed.add(JSONObject(what.body!!).getString("refresh_token"))) tokens() else Answer(401, "")
            name == "POST api/v1/vpn/devices" -> Answer(201, """{"id":"d${++count}","name":"A phone","key":"k$count","customer_id":"c"}""")
            name == "GET api/v1/vpn/balance" -> Answer(200, """{$purse,"gift":"${if (isGiftWaiting) "waiting" else "given"}"}""")
            name.startsWith("DELETE api/v1/vpn/devices/") -> Answer(204, "").also { endKey("k" + name.substringAfterLast("/d")) }
            name == "GET v1/vpn/customers/c/plan" -> Answer(200, """{"balance":{$purse}}""")
            name == "POST v1/auth/sign-out" -> Answer(204, "")
            else -> Answer(404, "")
        }
    }

    companion object {
        const val ADDRESS = "somebody@example.org"
    }
}
