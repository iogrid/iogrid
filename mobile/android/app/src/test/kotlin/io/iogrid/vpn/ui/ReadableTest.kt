package io.iogrid.vpn.ui

import androidx.activity.ComponentActivity
import androidx.compose.material3.darkColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.compositeOver
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsNode
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.isRoot
import androidx.compose.ui.test.junit4.v2.createAndroidComposeRule
import androidx.compose.ui.text.TextLayoutResult
import io.iogrid.vpn.core.Kind
import io.iogrid.vpn.core.Phase
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.core.Report
import io.iogrid.vpn.core.Seen
import io.iogrid.vpn.tunnel.Account
import io.iogrid.vpn.tunnel.Choices
import io.iogrid.vpn.tunnel.Safe
import io.iogrid.vpn.tunnel.SafeProvider
import io.iogrid.vpn.tunnel.Server
import io.iogrid.vpn.tunnel.Vpn
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.ParameterizedRobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import java.security.Security

/** Every text on every page, as it is really drawn: at least 4.5 to 1 against its ground, whether the phone is set to dark or to light. */
@RunWith(ParameterizedRobolectricTestRunner::class)
@Config(sdk = [35])
class ReadableTest(private val setting: String) {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()
    private val server = Server(RuntimeEnvironment.getApplication())
    private val choices get() = Choices.of(RuntimeEnvironment.getApplication())
    private val chosen get() = choices.chosen.value
    private val places = listOf("jp-tokyo", "gb-london", "us-virginia", "ae-dubai").map(::Place)
    private val kinds = mapOf(places[0] to Kind.HOME, places[1] to Kind.DATACENTER, places[2] to Kind.BOTH)
    private val on = Report(Phase.ON, "jp-tokyo", hasSecondKey = true, isDisguised = true, arrivals = 1)
    private val japan = Seen("203.0.113.9", "JP", 212)
    private val ireland = Seen("203.0.113.9", "IE", 2)
    /** What a website says of an address of the network Tor. The page has fallen over it. */
    private val nowhere = Seen("203.0.113.9", "T1", 2)

    @Before fun begin() {
        Security.addProvider(SafeProvider())
    }

    @After fun clean() {
        Security.removeProvider("AndroidKeyStore")
        Safe.keys.clear()
        Account.one = null
    }

    @Test fun signIn() = readable(atLeast = 7, account = server.phone())
    @Test fun digits() = readable(atLeast = 9, account = server.phone().also { runBlocking { it.askForCode("somebody@example.org") } })
    @Test fun wrongAddress() = readable(atLeast = 8, account = server.phone().also { runBlocking { it.askForCode("nobody") } })
    @Test fun usedUp() {
        server.available = 0
        readable(atLeast = 9)
    }
    @Test fun home() = readable(atLeast = 6)
    @Test fun on() = readable(atLeast = 10, report = on, seen = japan)
    @Test fun failed() = readable(atLeast = 10, report = on, seen = ireland)
    @Test fun noCountry() = readable(atLeast = 10, report = on, seen = nowhere)
    @Test fun noCountryProof() = readable(atLeast = 8) { ProofPage(on, nowhere) {} }
    @Test fun trouble() = readable(atLeast = 8, report = Report(problem = Problem.NOBODY_THERE, place = "jp-tokyo"))
    @Test fun places() = readable(atLeast = 6) { PlacesPage(choices, places, kinds, chosen, on, false, {}) {} }
    @Test fun protection() = readable(atLeast = 15) { ProtectionPage(choices, chosen, Account.of(RuntimeEnvironment.getApplication())) {} }
    @Test fun proof() = readable(atLeast = 8) { ProofPage(on, japan) {} }
    @Test fun failedProof() = readable(atLeast = 8) { ProofPage(on, ireland) {} }

    private fun readable(atLeast: Int, account: Account = server.signedIn(), report: Report = Report(), seen: Seen? = null, page: (@Composable () -> Unit)? = null) {
        Account.one = account
        RuntimeEnvironment.setQualifiers("+w411dp-h915dp-$setting")
        choices.found(places.associateWith(kinds::get))
        choices.change { it.copy(place = "jp-tokyo", favourites = setOf("gb-london")) }
        Vpn.told.value = report
        Vpn.toldSeen.value = seen
        rule.mainClock.autoAdvance = false
        rule.setContent { if (page == null) App {} else Theme(page) }
        repeat(15) {
            rule.mainClock.advanceTimeBy(200)
            rule.waitForIdle()
        }
        val texts = rule.onAllNodes(hasAnyAncestor(isRoot()), useUnmergedTree = true).fetchSemanticsNodes().mapNotNull(::drawn)
        assertTrue("only ${texts.size} texts on this page", texts.size >= atLeast)
        val bad = texts.filter { (_, color) -> worst(color) < 4.5 }
        assertTrue("not to be read: " + bad.joinToString { (text, color) -> "\"$text\" ${"%.1f".format(worst(color))}" }, bad.isEmpty())
    }

    private fun drawn(node: SemanticsNode): Pair<String, Color>? {
        val layouts = mutableListOf<TextLayoutResult>()
        node.config.getOrElseNullable(SemanticsActions.GetTextLayoutResult) { null }?.action?.invoke(layouts)
        return layouts.firstOrNull()?.layoutInput?.takeIf { it.text.isNotEmpty() }?.let { it.text.text to it.style.color }
    }

    private fun worst(color: Color) = grounds(color).minOf { contrast(color.compositeOver(it), it) }

    private fun grounds(color: Color) = when (color) {
        Look.onSun -> listOf(Look.sun, Look.sunLight)
        // The little plate with which Material explains a sign.
        darkColorScheme().inverseOnSurface -> listOf(darkColorScheme().inverseSurface)
        else -> GROUNDS
    }

    companion object {
        @JvmStatic
        @ParameterizedRobolectricTestRunner.Parameters(name = "{0}")
        fun settings() = listOf("night", "notnight")

        /** What lies behind everything, at its lightest: the glow of the ground and the lit side of the earth. */
        private val BACK = listOf(Look.night, Look.dusk.copy(alpha = 0.75f).compositeOver(Look.night), Look.earthNear)
        private val GROUNDS = BACK + BACK.flatMap { listOf(Look.plate.compositeOver(it), Look.bead.compositeOver(it)) }.flatMap { listOf(it, Look.trouble.copy(alpha = 0.12f).compositeOver(it)) } +
            Look.veil.copy(alpha = 0.06f).compositeOver(Look.sheet)

        private fun contrast(a: Color, b: Color): Double {
            val (dark, light) = listOf(a.luminance(), b.luminance()).sorted()
            return (light + 0.05) / (dark + 0.05)
        }
    }
}
