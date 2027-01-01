package io.iogrid.vpn.tunnel

import io.iogrid.vpn.core.Place
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class PhoneTest {
    private val app = RuntimeEnvironment.getApplication()

    @Test fun oneComputerWithAnOddRegionStopsNoList() {
        val choices = Choices.of(app)
        choices.found(listOf(Place("1x-hello"), Place("ch-zurich"), Place("jp-tokyo")))
        assertEquals(setOf("1x-hello", "ch-zurich", "jp-tokyo"), choices.places.value.map { it.id }.toSet())
        assertEquals("1x-hello", choices.goal("1x-hello", choices.places.value).id)
    }
}
