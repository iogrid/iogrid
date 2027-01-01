package io.iogrid.vpn.tunnel

import android.content.Intent
import android.os.Binder
import android.os.Bundle
import android.os.IBinder
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowSystemClock
import java.time.Duration

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class KeeperTest {
    /** The process with the tunnel, as the other one sees it. */
    private class Life : Binder() {
        var isAlive = true
        var listener: IBinder.DeathRecipient? = null
        override fun linkToDeath(recipient: IBinder.DeathRecipient, flags: Int) { listener = recipient }
        override fun unlinkToDeath(recipient: IBinder.DeathRecipient, flags: Int): Boolean { listener = null; return true }
        override fun pingBinder() = isAlive
        fun dies() { isAlive = false; listener?.binderDied() }
    }

    private val life = Life()
    private val keeper = Robolectric.buildService(Keeper::class.java).create()
    private val started get() = shadowOf(RuntimeEnvironment.getApplication()).nextStartedService?.action

    private fun holdFor(milliseconds: Long) {
        keeper.get().onBind(Intent().putExtras(Bundle().apply { putBinder(Keeper.LIFE, life) }))
        ShadowSystemClock.advanceBy(Duration.ofMillis(milliseconds))
    }

    @Test fun aKilledTunnelStartsAgainOnce() {
        holdFor(60_000)
        life.dies()
        keeper.destroy()
        assertEquals(TunnelService.AGAIN, started)
        assertNull(started)
    }

    @Test fun theEndOfTheServiceCanComeBeforeTheWordOfTheDeath() {
        holdFor(60_000)
        life.isAlive = false
        keeper.destroy()
        assertEquals(TunnelService.AGAIN, started)
    }

    @Test fun whoeverSwitchesItOffIsLeftAlone() {
        holdFor(60_000)
        keeper.destroy()
        life.dies()
        assertNull(started)
    }

    @Test fun whatFallsAtOnceStaysDown() {
        holdFor(Keeper.SHORTEST - 1)
        life.dies()
        assertNull(started)
    }
}
