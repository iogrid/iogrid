package io.iogrid.vpn.tunnel

import android.content.Intent
import io.iogrid.vpn.MainActivity
import io.iogrid.vpn.core.Place
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowVpnService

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

    /** What the page starts when it is opened by this, and Android has its yes already. */
    private fun startedBy(intent: Intent): String? {
        ShadowVpnService.setPrepareResult(null)
        shadowOf(app).clearStartedServices()
        Robolectric.buildActivity(MainActivity::class.java, intent).create()
        return shadowOf(app).nextStartedService?.action
    }

    /** After a fall the notification is there before the service is. */
    @Test fun disconnectCountsWhileTheServiceIsNotThereYet() {
        Choices.of(app).isWanted = true
        assertNull(Vpn.running)
        EndReceiver().onReceive(app, Intent())
        assertFalse(Choices.of(app).isWanted)
    }

    @Test fun noOtherAppSwitchesItOn() {
        assertNull(startedBy(Intent("io.iogrid.vpn.CONNECT").setClass(app, MainActivity::class.java)))
        assertNull(startedBy(Intent(Intent.ACTION_MAIN).setClass(app, MainActivity::class.java)))
        val ours = MainActivity.connect(app)
        assertFalse(app.packageManager.getActivityInfo(ours.component!!, 0).exported)
        assertEquals(TunnelService.GO, startedBy(ours))
        assertNull(startedBy(Intent(ours).addFlags(Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY)))
    }
}
