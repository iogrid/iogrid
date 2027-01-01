package io.iogrid.vpn.tunnel

import android.app.NotificationManager
import android.content.Intent
import android.os.Binder
import android.os.Bundle
import android.os.IBinder
import android.os.Looper
import android.os.Parcel
import android.os.ParcelFileDescriptor
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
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
    private val isSaid get() = shadowOf(RuntimeEnvironment.getApplication().getSystemService(NotificationManager::class.java)).getNotification(Notice.OFF) != null

    private fun holdFor(milliseconds: Long) {
        keeper.get().onBind(Intent().putExtras(Bundle().apply { putBinder(Keeper.LIFE, life) }))
        Keeper.hold(ParcelFileDescriptor.createPipe()[0])
        ShadowSystemClock.advanceBy(Duration.ofMillis(milliseconds))
    }

    @After fun nothingIsHeld() = Keeper.hold(null)

    @Test fun theTunnelIsHeldUntilTheNewOneIsThere() {
        holdFor(60_000)
        val old = Keeper.held!!
        life.dies()
        keeper.destroy()
        assertSame(old, Keeper.held)
        assertTrue(old.fileDescriptor.valid())
        val new = ParcelFileDescriptor.createPipe()[0]
        Keeper.hold(new)
        assertFalse(old.fileDescriptor.valid())
        shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(Keeper.LONGEST))
        assertSame(new, Keeper.held)
        assertFalse(isSaid)
    }

    /** Between two tunnels Android lets everything past for a moment, so the next process goes on with this one. */
    @Test fun whoComesBackGetsTheSameTunnelAndItsNames() {
        fun ask(what: Int, question: Parcel = Parcel.obtain()) = Parcel.obtain().also { keeper.get().onBind(Intent()).transact(what, question, it, 0) }
        assertEquals(0, ask(Keeper.GIVE).dataAvail())
        val ends = ParcelFileDescriptor.createPipe()
        ask(Keeper.HOLD, Parcel.obtain().apply {
            writeFileDescriptor(ends[1].fileDescriptor)
            writeStringList(listOf("9.9.9.9"))
        })
        val answer = ask(Keeper.GIVE)
        ParcelFileDescriptor.AutoCloseOutputStream(answer.readFileDescriptor()).use { it.write(7) }
        assertEquals(7, ParcelFileDescriptor.AutoCloseInputStream(ends[0]).read())
        assertEquals(listOf("9.9.9.9"), answer.createStringArrayList())
    }

    @Test fun whenNobodyComesThePhoneIsOpenedAgain() {
        holdFor(60_000)
        life.dies()
        shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(Keeper.LONGEST))
        assertNull(Keeper.held)
        assertTrue(isSaid)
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
        shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(Keeper.LONGEST))
        assertNull(started)
        assertNull(Keeper.held)
        assertFalse(isSaid)
    }

    @Test fun whatFallsAtOnceStaysDownAndThePersonHearsIt() {
        holdFor(Keeper.SHORTEST - 1)
        life.dies()
        assertNull(started)
        assertNull(Keeper.held)
        assertFalse(isSaid)
        shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(Keeper.LONGEST))
        assertTrue(isSaid)
    }

    @Test fun afterAnUpdateItGoesOn() {
        val app = RuntimeEnvironment.getApplication()
        fun updated() = app.sendBroadcast(Intent(Intent.ACTION_MY_PACKAGE_REPLACED).setPackage(app.packageName)).also { shadowOf(Looper.getMainLooper()).idle() }
        Choices.of(app).isWanted = false
        updated()
        assertNull(started)
        Choices.of(app).isWanted = true
        updated()
        assertEquals(TunnelService.AGAIN, started)
        Choices.of(app).isWanted = false
    }
}
