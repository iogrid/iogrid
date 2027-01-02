package io.iogrid.vpn.ui

import androidx.activity.ComponentActivity
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.v2.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.test.performTextInput
import androidx.core.graphics.Insets
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import io.iogrid.vpn.core.Answer
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.core.Purse
import io.iogrid.vpn.core.Report
import io.iogrid.vpn.tunnel.Account
import io.iogrid.vpn.tunnel.Choices
import io.iogrid.vpn.tunnel.Safe
import io.iogrid.vpn.tunnel.SafeProvider
import io.iogrid.vpn.tunnel.Server
import io.iogrid.vpn.tunnel.Vpn
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import java.security.Security

/** From the open app to the switch, and back, as a person goes. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w411dp-h915dp")
class DoorTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()
    private val app = RuntimeEnvironment.getApplication()
    private val server = Server(app)
    private val gone = mutableListOf<String>()

    @Before fun begin() {
        Security.addProvider(SafeProvider())
        Choices.of(app).change { it.copy(place = "jp-tokyo") }
    }

    @After fun clean() {
        Security.removeProvider("AndroidKeyStore")
        Safe.keys.clear()
        Account.one = null
        Vpn.told.value = Report()
    }

    @Test fun inByTheMailAndOutAgain() {
        open(server.phone())
        assertEquals(listOf(0, 0, 0), listOf("Connect", "Sign out", "1.6 GRID").map(::count))
        rule.onNode(hasSetTextAction()).performTextInput(Server.ADDRESS)
        rule.onNodeWithText("Continue").performClick()
        see("Enter the code")
        assertEquals(1, count(Server.ADDRESS))

        server.says["POST v1/auth/code/use"] = { Answer(403, "") }
        digits().performTextInput("000000")
        see("That is not the code. Look at the newest mail.")
        // The field is empty for the next try, and six digits need no button.
        server.says.clear()
        digits().performTextInput("12 34-56")
        see("Connect")
        see("1.6 GRID")
        assertEquals(0, count("Email"))
        rule.onNodeWithText("Connect").performClick()
        assertEquals(listOf("jp-tokyo"), gone)

        rule.onNode(hasContentDescription("Protection")).performClick()
        see("Sign out")
        // To scroll there takes a clock that runs.
        rule.onNodeWithText("Sign out").performSemanticsAction(SemanticsActions.OnClick)
        see("Continue")
        assertEquals(listOf(0, 0, 0), listOf("Connect", "1.6 GRID", Server.ADDRESS).map(::count))
    }

    @Test fun backToAnotherAddress() {
        open(server.phone())
        rule.onNode(hasSetTextAction()).performTextInput("a@example.org")
        rule.onNodeWithText("Continue").performClick()
        see("Change address")
        rule.onNodeWithText("Send again").performClick()
        see("Sent")
        rule.onNodeWithText("Change address").performClick()
        see("Email")
        assertEquals(2, server.asked.size)
    }

    @Test @Config(qualifiers = "w360dp-h640dp") fun aKeyboardHidesNeitherTheButtonNorWhatWentWrong() {
        open(server.phone())
        val keyboard = WindowInsetsCompat.Builder().setInsets(WindowInsetsCompat.Type.ime(), Insets.of(0, 0, 0, 270)).build()
        rule.runOnUiThread { ViewCompat.dispatchApplyWindowInsets(rule.activity.findViewById(android.R.id.content), keyboard) }
        rule.onNode(hasSetTextAction()).performTextInput(Server.ADDRESS)
        repeat(5) { pass() }
        assertTrue(isWhole("Continue"))
        rule.onNodeWithText("Continue").performClick()
        see("Enter the code")
        server.says["POST v1/auth/code/use"] = { Answer(403, "") }
        digits().performTextInput("000000")
        see("That is not the code. Look at the newest mail.")
        repeat(5) { pass() }
        assertTrue(isWhole("That is not the code. Look at the newest mail."))
    }

    @Test fun whoIsSignedOutElsewhereReadsItAndHasTheSignInThere() {
        val phone = server.signedIn()
        server.endKey("k2")
        Vpn.told.value = Report(place = "jp-tokyo", problem = Problem.SIGNED_OUT)
        open(phone)
        see("This phone was signed out.")
        assertEquals(listOf(1, 1, 0), listOf("This phone was signed out.", "Continue", "Connect").map(::count))
    }

    @Test fun anEmptyBalanceIsSaidAndHasOneWayOut() {
        server.available = 0
        open(server.signedIn())
        see("Your GRID is used up")
        assertEquals(listOf(1, 1, 1), listOf("Your GRID is used up", "Get more GRID", "0 GRID").map(::count))
        // More has come, and the page is opened again.
        server.available = 3_000_000_000
        Vpn.told.value = Report(place = "jp-tokyo", problem = Problem.USED_UP)
        see("3 GRID")
        assertEquals(0, count("Your GRID is used up"))
    }

    @Test fun whileTheFirstGridAreOnTheirWayNothingIsUsedUp() {
        server.available = 0
        server.isGiftWaiting = true
        open(server.signedIn())
        see("More is on the way")
        assertEquals(0, count("Your GRID is used up"))
    }

    @Test fun neverMoreGridThanThereAre() {
        assertEquals(
            listOf("2 GRID", "1.99 GRID", "0 GRID", "0 GRID"),
            listOf(2_000_000_000L, 1_999_999_999, 9_999_999, -5).map { gridText(Purse(it, 1_000_000_000)) },
        )
    }

    private fun digits() = rule.onNode(hasContentDescription("Enter the code"))

    private fun open(account: Account) {
        Account.one = account
        rule.mainClock.autoAdvance = false
        rule.setContent { App { to: Place -> gone += to.id } }
        pass()
    }

    private fun pass() {
        rule.mainClock.advanceTimeBy(200)
        rule.waitForIdle()
    }

    /** The answers come on threads of their own. */
    private fun see(text: String) {
        repeat(100) {
            pass()
            if (count(text) > 0) return
            Thread.sleep(20)
        }
        assertTrue("\"$text\" is not on the page", false)
    }

    private fun isWhole(text: String) = rule.onNodeWithText(text).fetchSemanticsNode().run { boundsInRoot.height >= size.height - 1 }

    private fun count(text: String) = rule.onAllNodes(hasText(text), useUnmergedTree = true).fetchSemanticsNodes().size
}
