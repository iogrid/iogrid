package io.iogrid.vpn.tunnel

import android.app.Service
import android.content.Intent
import android.os.Binder
import android.os.IBinder
import android.os.RemoteException
import android.os.SystemClock
import android.util.Log

/**
 * A small second process of the app. It knows at once when the one with the tunnel is killed, and starts it again.
 *
 * Android does that for other services (START_STICKY), but not for a VPN: as soon as the tunnel is gone it lets go of the
 * service, a few thousandths of a second before it hears that the process is dead, and then nothing is left to start again.
 * Whoever ends the app in the settings of the phone ends this process too, and it stays off.
 */
class Keeper : Service() {
    private var life: IBinder? = null
    private var since = 0L
    private val end = IBinder.DeathRecipient { over() }

    override fun onBind(intent: Intent): IBinder {
        since = SystemClock.elapsedRealtime()
        life = intent.extras?.getBinder(LIFE)
        try {
            life?.linkToDeath(end, 0)
        } catch (_: RemoteException) {
            over()
        }
        return Binder()
    }

    /** Two ways tell of the same end, and either can be the first: the dead process, and that nobody holds this service. */
    @Synchronized
    override fun onDestroy() {
        val held = life
        if (held != null && !held.pingBinder()) over() else held?.unlinkToDeath(end, 0)
        life = null
        super.onDestroy()
    }

    @Synchronized
    private fun over() {
        if (life == null) return
        life = null
        // Whoever falls right after the start would fall again and again.
        if (SystemClock.elapsedRealtime() - since < SHORTEST) return
        try {
            startForegroundService(Intent(this, TunnelService::class.java).setAction(TunnelService.AGAIN))
        } catch (error: IllegalStateException) {
            Log.w("ioGrid", "Android does not let the VPN start again", error)
        }
    }

    companion object {
        const val LIFE = "life"
        const val SHORTEST = 10_000L
    }
}
