package io.iogrid.vpn.ui

import androidx.activity.ComponentActivity
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.v2.createAndroidComposeRule
import io.iogrid.vpn.core.Kind
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Report
import io.iogrid.vpn.tunnel.Choices
import io.iogrid.vpn.tunnel.Chosen
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config

/** Whether a place is a home or a data center is said where our server knows it, and nowhere else. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w411dp-h2000dp")
class KindsTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()
    private val app = RuntimeEnvironment.getApplication()
    private val choices = Choices(app)
    private val some = mapOf(Place("jp-tokyo") to Kind.HOME, Place("gb-london") to Kind.DATACENTER, Place("ae-dubai") to null)

    @Test fun withHomes() {
        show(some)
        assertEquals(listOf(1, 1, 1, 1), listOf("Japan · home", "United Kingdom · data center", "United Arab Emirates", "Some websites work only from a home; for the others a data center does as well.").map(::count))
    }

    @Test fun nothingIsKnown() {
        show(some.mapValues { null })
        assertEquals(listOf(1, 0, 0, 0), listOf("Japan", "Japan · home", "United Kingdom · data center", "Some websites work only from a home; for the others a data center does as well.").map(::count))
    }

    @Test fun itIsKeptForTheNextStart() {
        choices.found(some)
        val next = Choices(app)
        assertEquals(choices.places.value, next.places.value)
        assertEquals(mapOf(Place("jp-tokyo") to Kind.HOME, Place("gb-london") to Kind.DATACENTER), next.kinds.value)
    }

    private fun show(places: Map<Place, Kind?>) {
        choices.found(places)
        val (all, kinds) = choices.places.value to choices.kinds.value
        rule.setContent { Theme { PlacesPage(choices, all, kinds, Chosen(), Report(), false, {}) {} } }
        rule.waitForIdle()
    }

    /** The place nearest to the phone stands on top once more, with "Nearest hub" in the place of its country. */
    private fun count(text: String) = rule.onAllNodes(hasText(text), useUnmergedTree = true).fetchSemanticsNodes().size
}
