package io.iogrid.vpn.tunnel

import android.net.ConnectivityManager
import android.net.Network
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowNetwork

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class WaysTest {
    private val app = RuntimeEnvironment.getApplication()
    private val callbacks get() = shadowOf(app.getSystemService(ConnectivityManager::class.java)).networkCallbacks

    /** In a real run Android named the tunnel the active network before its routes were there, and one question went past it. */
    @Test fun theTunnelCountsWhenAndroidSaysSo() = runTest {
        val ways = Ways.of(app)
        assertNull(ways.inside())
        val first: Network = ShadowNetwork.newInstance(101)
        val second: Network = ShadowNetwork.newInstance(102)
        callbacks.forEach { it.onAvailable(first) }
        assertEquals(first, ways.inside())
        // The new one is there before the old one is gone.
        callbacks.forEach { it.onAvailable(second) }
        callbacks.forEach { it.onLost(first) }
        assertEquals(second, ways.inside())
        callbacks.forEach { it.onLost(second) }
        assertNull(ways.inside())
    }
}
