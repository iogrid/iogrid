package io.iogrid.vpn.tunnel

import android.content.Context
import android.content.ContextWrapper
import android.content.SharedPreferences
import android.provider.Settings
import io.iogrid.vpn.R
import io.iogrid.vpn.core.Answer
import io.iogrid.vpn.core.Balance
import io.iogrid.vpn.core.Device
import io.iogrid.vpn.core.Hop
import io.iogrid.vpn.core.Keys
import io.iogrid.vpn.core.Order
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.core.Purse
import io.iogrid.vpn.core.Session
import io.iogrid.vpn.core.Shield
import io.iogrid.vpn.core.Trouble
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import java.security.Security

/** Who is signed in, what the phone keeps of it, and what it says when something does not work. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class AccountTest {
    private val app = RuntimeEnvironment.getApplication()
    private val vault get() = Vault(app)
    private val server = Server(app)
    private val key get() = Device.of(vault.read(Vault.DEVICE))?.key

    @Before fun begin() {
        Security.addProvider(SafeProvider())
    }

    @After fun clean() {
        Security.removeProvider("AndroidKeyStore")
        Safe.keys.clear()
        Safe.falls = false
    }

    private fun order(key: String) = Order("jp-tokyo", Shield.OFF, key, "c", Keys("private", "public"))
    private fun hop(key: String) = Hop(order(key), Session("k", "203.0.113.7:51820", "10.66.1.2/32", "jp-tokyo", "", id = "s"), null)
    private fun problem(what: suspend () -> Unit) = runBlocking { runCatching { what() }.exceptionOrNull() }.let { (it as Trouble).problem }

    @Test fun anAddressAndSixDigitsAreAll() = runBlocking {
        val phone = server.phone()
        assertEquals(Step.Address, phone.step.value)
        assertTrue(phone.askForCode(" ${Server.ADDRESS} "))
        assertEquals(Step.Code(Server.ADDRESS), phone.step.value)
        assertTrue(phone.useCode("123456"))
        assertEquals(Step.In(Server.ADDRESS), phone.step.value)
        assertEquals(listOf("POST v1/auth/code", "POST v1/auth/code/use", "POST api/v1/vpn/devices", "GET v1/vpn/customers/c/plan"), server.asked)
        assertEquals(Balance(Purse(1_600_000_000, 1_000_000_000), isGiftWaiting = false), phone.balance.value)
        // Who is signed in never sees it again.
        val later = server.phone()
        assertTrue(later.isIn)
        later.look()
        assertEquals(Step.In(Server.ADDRESS), later.step.value)
    }

    @Test fun whoLeavesForTheMailComesBackToTheDigits() = runBlocking {
        server.phone().askForCode(Server.ADDRESS)
        val later = server.phone()
        later.look()
        assertEquals(Step.Code(Server.ADDRESS), later.step.value)
        later.useCode("123456")
        assertTrue(later.isIn)
        assertEquals(1, server.questions.take(2).map { JSONObject(it.body!!).getString("browser") }.toSet().size)
    }

    /** Else the digits of a mail whose answer was lost on the way would be wrong. */
    @Test fun askedOnceMoreTheSecretStaysAndForAnotherAddressItDoesNot() = runBlocking {
        val phone = server.phone()
        for (to in listOf("a@example.org", "a@example.org", "b@example.org")) phone.askForCode(to)
        val secrets = server.questions.map { JSONObject(it.body!!).getString("browser") }
        assertEquals(secrets[0], secrets[1])
        assertNotEquals(secrets[1], secrets[2])
    }

    @Test fun everyNoHasItsSentenceAndNothingIsLost() = runBlocking {
        val phone = server.phone()
        fun wrong(said: Int?) = assertEquals(said?.let { Wrong(it) }, phone.wrong.value)
        phone.askForCode("nobody")
        wrong(R.string.no_address)
        assertEquals(emptyList<String>(), server.asked)
        for ((status, said) in listOf(400 to R.string.no_address, 429 to R.string.many_tries, 404 to R.string.nothing_lost, 503 to R.string.nothing_lost)) {
            server.says["POST v1/auth/code"] = { Answer(status, "") }
            assertTrue(phone.askForCode(Server.ADDRESS) || status in listOf(404, 503))
            wrong(said)
            assertEquals(Step.Address, phone.step.value)
        }
        server.says.clear()
        phone.askForCode(Server.ADDRESS)
        wrong(null)
        val use = "POST v1/auth/code/use"
        for ((status, said) in listOf(403 to R.string.wrong_code, 410 to R.string.old_code, 429 to R.string.many_wrong, 401 to R.string.not_invited, 500 to R.string.nothing_lost)) {
            server.says[use] = { Answer(status, "") }
            phone.useCode("123456")
            wrong(said)
            assertEquals(Step.Code(Server.ADDRESS), phone.step.value)
        }
        server.says[use] = { null }
        assertFalse(phone.useCode("123456"))
        wrong(R.string.nothing_lost)
        server.says[use] = { throw Trouble(Problem.OFFLINE) }
        phone.useCode("123456")
        wrong(R.string.offline)
        server.says.clear()
        phone.useCode("123456")
        wrong(null)
        assertTrue(phone.isIn)
    }

    @Test fun aSecondTapIsTheSameQuestion() = runBlocking {
        val phone = server.phone()
        val answer = CompletableDeferred<Answer>()
        server.says["POST v1/auth/code"] = { answer.await() }
        val first = async { phone.askForCode(Server.ADDRESS) }
        phone.isBusy.first { it }
        assertFalse(phone.askForCode(Server.ADDRESS))
        answer.complete(Answer(202, ""))
        assertTrue(first.await())
        assertEquals(1, server.asked.size)
    }

    /** What an app before this one has kept: with a key our server must not learn that it is the same phone, and without one nothing takes its place. */
    @Test fun aPhoneNeverFallsBackToItsNumber() = runBlocking {
        Vault.OF_BEFORE.forEach { vault.write(it, "1234567890123456") }
        assertEquals(Problem.SIGN_IN, assertThrows(Trouble::class.java) { Identity.mine(app) }.problem)
        assertEquals(Problem.SIGN_IN, problem { server.phone().settle() })
        val phone = server.signedIn()
        assertEquals(emptyList<String>(), Vault.OF_BEFORE.filter(vault::has))
        // The keys of WireGuard are of this sign-in alone.
        vault.write("alone", "a private key")
        assertTrue(phone.signOut())
        assertEquals(emptyList<String>(), (Vault.OF_BEFORE + Vault.DEVICE + Vault.SIGN_IN + Vault.LEFT).filter(vault::has))
        assertEquals(Problem.SIGN_IN, assertThrows(Trouble::class.java) { Identity.mine(app) }.problem)
    }

    @Test fun theTunnelGetsTheKeyAndNeverTheSignIn() = runBlocking {
        val phone = server.signedIn()
        runCatching { phone.session(order(key!!), "") }
        phone.follow(hop(key!!))
        for (question in server.questions) assertEquals(question.path, question.path.startsWith("api/"), question.access != null)
        assertEquals(listOf<String?>(null, key), server.questions.takeLast(2).map { it.key })
        assertFalse(server.questions.any { it.path.startsWith("v1/vpn/") && "access" in it.body.orEmpty() })
    }

    @Test fun withoutAnAnswerToTheKeyTheNextConnectionGetsOne() = runBlocking {
        server.says["POST api/v1/vpn/devices"] = { null }
        val phone = server.signedIn()
        assertTrue(phone.isIn)
        assertNull(key)
        assertEquals(Problem.SERVICE_DOWN, problem { phone.settle() })
        server.says.clear()
        phone.settle()
        assertNotEquals(null, key)
    }

    @Test fun whoHasNoPlaceForAKeyReadsWhatOurServerSays() {
        server.says["POST api/v1/vpn/devices"] = { Answer(409, """{"code":"no_workspace","message":"Ask the person who invited you."}""") }
        val phone = server.signedIn()
        assertEquals(Step.Address, phone.step.value)
        assertEquals("Ask the person who invited you.", phone.wrong.value?.said)
        assertFalse(vault.has(Vault.SIGN_IN))
    }

    @Test fun aKeyThatThePhoneCannotKeepDoesNotStayGood() {
        val full = Full(app)
        server.says["POST api/v1/vpn/devices"] = { full.isFull = true; Answer(201, """{"id":"d7","key":"k7","customer_id":"c"}""") }
        runBlocking { server.phone(full).run { askForCode(Server.ADDRESS); useCode("123456") } }
        assertNull(key)
        assertEquals("DELETE api/v1/vpn/devices/d7", server.asked.last())
    }

    @Test fun aSignInIsRenewedOnceAlsoWhenTwoNeedIt() = runBlocking {
        val phone = server.signedIn()
        server.time += 900_000
        server.available = 0
        server.questions.clear()
        listOf(async { phone.look() }, async { phone.look() }).awaitAll()
        assertEquals(1, server.asked.count { it == "POST v1/auth/refresh" })
        assertEquals(2, server.asked.count { it == "GET api/v1/vpn/balance" })
        assertTrue(phone.isIn)
    }

    /** The new sign-in was on its way when the net went, and the old one counts no more. The VPN goes on with its key. */
    @Test fun aLostRenewalEndsNoVpnAndTheNextSignInEndsTheKey() = runBlocking {
        val phone = server.signedIn()
        val old = key!!
        server.time += 900_000
        server.available = 0
        server.says["POST v1/auth/refresh"] = { Answer(401, "") }
        phone.look()
        assertTrue(phone.isIn)
        assertEquals(old, key)
        assertEquals(Purse(0, 1_000_000_000), phone.balance.value?.purse)
        assertTrue(phone.signOut())
        assertEquals(Step.Address, phone.step.value)
        assertNull(key)
        assertEquals(1, server.ends)
        server.says.clear()
        // Somebody else signs in first, and it is no key of theirs.
        server.says["DELETE api/v1/vpn/devices/d" + old.drop(1)] = { Answer(404, "") }
        phone.askForCode(Server.ADDRESS)
        phone.useCode("123456")
        assertTrue(phone.isIn)
        assertTrue(vault.has(Vault.LEFT))
        server.says.clear()
        phone.look()
        assertEquals("DELETE api/v1/vpn/devices/d" + old.drop(1), server.asked.last())
        assertFalse(vault.has(Vault.LEFT))
    }

    @Test fun signOutEndsTheKeyFirst() = runBlocking {
        val phone = server.signedIn()
        val name = "d" + key!!.drop(1)
        server.questions.clear()
        assertTrue(phone.signOut())
        assertEquals(listOf("DELETE api/v1/vpn/devices/$name", "POST v1/auth/sign-out"), server.asked)
        assertEquals(Step.Address, phone.step.value)
        assertNull(phone.balance.value)
        assertNull(phone.wrong.value)
        assertEquals(1, server.ends)
    }

    @Test fun signOutWithoutAnAnswerChangesNothing() = runBlocking {
        val phone = server.signedIn()
        val before = key!!
        for (answer in listOf<Answer?>(null, Answer(500, ""))) {
            server.says["DELETE api/v1/vpn/devices/d" + before.drop(1)] = { answer }
            assertFalse(phone.signOut())
            assertEquals(Wrong(R.string.nothing_lost), phone.wrong.value)
            assertTrue(phone.isIn)
            assertEquals(before, key)
            assertEquals(0, server.ends)
        }
    }

    @Test fun whoseKeyWasEndedElsewhereIsSignedOutHere() = runBlocking {
        val phone = server.signedIn()
        val mine = key!!
        server.says["POST v1/vpn/sessions/mobile"] = { Answer(401, "") }
        // An order from before this sign-in.
        assertEquals(Problem.SIGNED_OUT, problem { phone.session(order("k0"), "") })
        assertTrue(phone.isIn)
        assertEquals(Problem.SIGNED_OUT, problem { phone.session(order(mine), "") })
        assertEquals(Step.Address, phone.step.value)
        assertEquals(Wrong(R.string.signed_out), phone.wrong.value)
        assertNull(key)
        // The driver ends the VPN itself, and says why.
        assertEquals(0, server.ends)
    }

    @Test fun anEndedKeyIsSeenWhileItIsOnAndWhenThePageOpens() = runBlocking {
        val first = server.signedIn()
        server.says["GET v1/vpn/sessions/s"] = { null }
        assertNull(first.follow(hop(key!!)))
        server.says["GET v1/vpn/sessions/s"] = { Answer(401, "") }
        assertEquals(Problem.SIGNED_OUT, first.follow(hop(key!!)))
        assertEquals(Wrong(R.string.signed_out), first.wrong.value)
        val second = server.signedIn()
        server.endKey(key!!)
        second.look()
        assertEquals(Wrong(R.string.signed_out), second.wrong.value)
        assertEquals(1, server.ends)
    }

    @Test fun theTunnelTellsWhatIsLeft() = runBlocking {
        val phone = server.signedIn()
        server.says["POST v1/vpn/sessions/mobile"] = { Answer(402, """{"code":"balance_empty","balance":{"available":"5","price_per_gb":"1000000000"}}""") }
        assertEquals(Problem.USED_UP, problem { phone.session(order(key!!), "") })
        assertEquals(true, phone.balance.value?.isUsedUp)
        // More has come.
        phone.look()
        assertEquals(false, phone.balance.value?.isUsedUp)
    }

    @Test fun theFirstGridMayComeLater() = runBlocking {
        server.available = 0
        server.isGiftWaiting = true
        val phone = server.signedIn()
        assertEquals(Balance(Purse(0, 1_000_000_000), isGiftWaiting = true), phone.balance.value)
        server.available = 2_000_000_000
        phone.look()
        assertEquals(Balance(Purse(2_000_000_000, 1_000_000_000), isGiftWaiting = false), phone.balance.value)
    }

    @Test fun whatTheKeystoreHasLostIsSaid() = runBlocking {
        server.signedIn()
        Safe.keys.clear()
        val phone = server.phone()
        phone.look()
        assertEquals(Step.Address, phone.step.value)
        assertEquals(Wrong(R.string.signed_out), phone.wrong.value)
        assertTrue(server.signedIn().isIn)
    }

    @Test fun aNameOfAtMostSixtyCharacters() {
        fun name(of: String?) = Account.name(app.also { Settings.Global.putString(it.contentResolver, Settings.Global.DEVICE_NAME, of) })
        assertEquals("My phone", name(" My phone "))
        assertEquals("ab", name("a\u0000b"))
        assertEquals(60, name("\uD83D\uDCF1".repeat(70)).let { it.codePointCount(0, it.length) })
        assertTrue(name(" ").isNotBlank())
    }

    /** A phone whose disk can be full. */
    private class Full(app: Context) : ContextWrapper(app) {
        var isFull = false
        override fun getApplicationContext() = this
        override fun getSharedPreferences(name: String, mode: Int): SharedPreferences {
            val real = super.getSharedPreferences(name, mode)
            return object : SharedPreferences by real {
                override fun edit(): SharedPreferences.Editor {
                    val editor = real.edit()
                    return object : SharedPreferences.Editor by editor {
                        override fun commit() = !isFull && editor.commit()
                    }
                }
            }
        }
    }
}
