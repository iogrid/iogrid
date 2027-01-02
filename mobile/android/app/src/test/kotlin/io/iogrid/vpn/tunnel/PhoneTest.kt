package io.iogrid.vpn.tunnel

import android.app.AlarmManager
import android.app.NotificationManager
import android.content.Intent
import io.iogrid.vpn.MainActivity
import io.iogrid.vpn.R
import io.iogrid.vpn.core.Phase
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Report
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowVpnService
import java.security.Security

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class PhoneTest {
    private val app = RuntimeEnvironment.getApplication()

    @Before fun begin() {
        Security.addProvider(SafeProvider())
    }

    @After fun clean() {
        Security.removeProvider("AndroidKeyStore")
        Safe.keys.clear()
        Account.one = null
    }

    @Test fun oneComputerWithAnOddRegionStopsNoList() {
        val choices = Choices.of(app)
        choices.found(listOf("1x-hello", "ch-zurich", "jp-tokyo").associate { Place(it) to null })
        assertEquals(setOf("1x-hello", "ch-zurich", "jp-tokyo"), choices.places.value.map { it.id }.toSet())
        assertEquals("1x-hello", choices.goal("1x-hello", choices.places.value).id)
    }

    /** The installer of Android 14 hands the icon to its next page point by point, and falls when that is half a megabyte. */
    @Test @Config(qualifiers = "xxxhdpi") fun theIconIsNoLargerThanAndroidCanHandOn() {
        val icon = app.getDrawable(R.mipmap.ic_launcher)
        assertEquals(288, icon?.intrinsicWidth)
        assertEquals(288, icon?.intrinsicHeight)
    }

    /** What the page starts when it is opened by this, and Android has its yes already. */
    private fun startedBy(intent: Intent): String? {
        ShadowVpnService.setPrepareResult(null)
        shadowOf(app).clearStartedServices()
        Robolectric.buildActivity(MainActivity::class.java, intent).create()
        return shadowOf(app).nextStartedService?.action
    }

    /** After a fall the notification is there and the service is not. Android lets only a service take it away. */
    @Test fun disconnectCountsWhileTheServiceIsNotThere() {
        Choices.of(app).isWanted = true
        assertNull(Vpn.running)
        shadowOf(app).clearStartedServices()
        EndReceiver().onReceive(app, Intent())
        assertFalse(Choices.of(app).isWanted)
        assertEquals(TunnelService.END, shadowOf(app).nextStartedService?.action)
    }

    /** Both processes have ended at once: nobody of ours is there, and the last notification says "Protected". */
    @Test fun whatWasOnGoesOnWhenThePageIsOpenedAndByTheClockOfAndroid() {
        val alarms = shadowOf(app.getSystemService(AlarmManager::class.java))
        fun look(): String? {
            shadowOf(app).clearStartedServices()
            BackReceiver().onReceive(app, Intent(BackReceiver.LOOK))
            return shadowOf(app).nextStartedService?.action
        }
        Choices.of(app).isWanted = true
        assertEquals(TunnelService.AGAIN, startedBy(Intent(Intent.ACTION_MAIN).setClass(app, MainActivity::class.java)))
        BackReceiver.begin(app)
        assertEquals(TunnelService.AGAIN, look())
        assertEquals(1, alarms.scheduledAlarms.size)
        Choices.of(app).isWanted = false
        assertNull(look())
        assertEquals(0, alarms.scheduledAlarms.size)
    }

    @Test fun whoeverSaysThatItIsOffTakesProtectedAway() {
        val manager = app.getSystemService(NotificationManager::class.java)
        manager.notify(Notice.ID, Notice.of(app, Report(Phase.ON, "jp-tokyo")))
        Notice.off(app)
        assertEquals(listOf(Notice.OFF), manager.activeNotifications.map { it.id })
    }

    /** Neither the page nor the tile: both only open the sign-in. */
    @Test fun nothingSwitchesItOnWithoutASignIn() {
        Account.one = Server(app).phone()
        assertNull(startedBy(MainActivity.connect(app)))
        assertEquals(Phase.OFF, Vpn.report.value.phase)
    }

    @Test fun noOtherAppSwitchesItOn() {
        Account.one = Server(app).signedIn()
        assertNull(startedBy(Intent("io.iogrid.vpn.CONNECT").setClass(app, MainActivity::class.java)))
        assertNull(startedBy(Intent(Intent.ACTION_MAIN).setClass(app, MainActivity::class.java)))
        val ours = MainActivity.connect(app)
        assertFalse(app.packageManager.getActivityInfo(ours.component!!, 0).exported)
        assertEquals(TunnelService.GO, startedBy(ours))
        assertNull(startedBy(Intent(ours).addFlags(Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY)))
    }
}
