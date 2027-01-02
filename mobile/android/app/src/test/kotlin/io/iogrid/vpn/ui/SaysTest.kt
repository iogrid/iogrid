package io.iogrid.vpn.ui

import androidx.activity.ComponentActivity
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.v2.createAndroidComposeRule
import io.iogrid.vpn.R
import io.iogrid.vpn.core.Phase
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.core.Report
import io.iogrid.vpn.core.Seen
import io.iogrid.vpn.tunnel.Choices
import io.iogrid.vpn.tunnel.Notice
import io.iogrid.vpn.tunnel.Vpn
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.Rule
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config

/** "Protected" is on the page and in the notification with a proof, and never without one. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class SaysTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()
    private val app = RuntimeEnvironment.getApplication()
    private val on = Report(Phase.ON, "jp-tokyo", goal = "jp-tokyo", holds = true, arrivals = 1)
    private val japan = Seen("203.0.113.9", "JP", 212)

    @After fun clean() {
        Vpn.told.value = Report()
        Vpn.toldSeen.value = null
    }

    @Test fun withAProof() = says(on, japan, "You are in Tokyo", "Protected", brief = "Protected")
    @Test fun nobodyHasAnsweredYet() = says(on, null, "Tokyo", "Checking your connection", brief = "Checking your connection")
    @Test fun nothingComesBack() = says(on.copy(problem = Problem.SILENT), null, "You are not in Tokyo", "No internet through this place", brief = "No internet through this place")
    @Test fun anotherCountryThanAskedFor() = says(on.copy(place = "ie-dublin"), japan.copy(country = "IE"), "You are not in Tokyo", "The check has failed", brief = "The check has failed")
    @Test fun lost() = says(on.copy(phase = Phase.MOVING), japan, "Looking for another way", "Until then nothing leaves your phone", brief = "Looking for another way")
    @Test fun lostWithoutATunnel() = says(on.copy(phase = Phase.MOVING, holds = false), japan, "Looking for another way", "Not protected right now", brief = "Not protected right now")
    @Test fun onTheWay() = says(on.copy(phase = Phase.MOVING, goal = "gb-london", isAsked = true), japan, "Moving to London", "You stay protected on the way", brief = "You stay protected on the way")

    /** Android puts one tunnel in the place of another for it, and the phone is open for a moment. */
    @Test fun somethingElseIsBlocked() = says(on.copy(phase = Phase.MOVING, isAsked = true, opens = true), japan, "Moving to Tokyo", "Not protected for a moment", brief = "Not protected for a moment")

    @Test fun usedUp() {
        says(on.copy(phase = Phase.MOVING, problem = Problem.SHARE_USED), null, "Your internet is on hold", "Nothing leaves your phone until you disconnect", brief = "Your internet is on hold")
        assertEquals(1, count("Your free 2 GB are used up"))
        assertEquals("Your free 2 GB are used up", Notice.of(app, Vpn.report.value).extras.getCharSequence("android.text").toString())
    }

    /** So it stands after a fall too, when there has been no way yet. */
    @Test fun usedUpFromTheStart() {
        says(on.copy(phase = Phase.CONNECTING, problem = Problem.SHARE_USED), null, "Your internet is on hold", "Nothing leaves your phone until you disconnect", brief = "Your internet is on hold")
        assertEquals(1, count("Disconnect"))
        assertEquals(0, count("Cancel"))
    }

    @Test fun offline() = says(on.copy(problem = Problem.OFFLINE), japan, "You are offline", "The VPN goes on as soon as the internet is back", brief = "You are offline")

    private fun says(report: Report, seen: Seen?, title: String, line: String, brief: String) {
        Choices.of(app).change { it.copy(hasBegun = true, place = "jp-tokyo") }
        Vpn.told.value = report
        Vpn.toldSeen.value = seen
        rule.mainClock.autoAdvance = false
        rule.setContent { App {} }
        repeat(5) {
            rule.mainClock.advanceTimeBy(200)
            rule.waitForIdle()
        }
        for (text in listOf(title, line)) assert(count(text) > 0) { "\"$text\" is not on the page" }
        val protected = app.getString(R.string.protected_)
        assertEquals(if (line == protected) 1 else 0, count(protected))
        assertEquals(brief, Notice.of(app, report).extras.getCharSequence("android.title").toString())
    }

    private fun count(text: String) = rule.onAllNodes(hasText(text), useUnmergedTree = true).fetchSemanticsNodes().size
}
