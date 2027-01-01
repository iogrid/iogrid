package io.iogrid.vpn.tunnel

import android.app.Service
import android.content.Intent
import android.os.Binder
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.Parcel
import android.os.ParcelFileDescriptor
import android.os.RemoteException
import android.os.SystemClock
import android.util.Log

/**
 * A small second process of the app. It knows at once when the one with the tunnel is killed, and starts it again.
 *
 * Until that one has a new tunnel, this process has the old one. Android keeps a tunnel as long as anybody has it open, and
 * everything goes into it. Nobody reads from it here, so nothing leaves the phone meanwhile.
 *
 * Whoever ends the app in the settings of the phone ends this process too, and it stays off.
 */
class Keeper : Service() {
    private var life: IBinder? = null
    private var since = 0L
    private val end = IBinder.DeathRecipient { over() }

    /** What the process with the tunnel says to this one. */
    private class Ear : Binder() {
        override fun onTransact(code: Int, data: Parcel, reply: Parcel?, flags: Int): Boolean {
            when (code) {
                HOLD -> hold(data.readFileDescriptor())
                LET_GO -> hold(null)
                else -> return super.onTransact(code, data, reply, flags)
            }
            return true
        }
    }

    override fun onBind(intent: Intent): IBinder {
        heard++
        since = SystemClock.elapsedRealtime()
        life = intent.extras?.getBinder(LIFE)
        try {
            life?.linkToDeath(end, 0)
        } catch (_: RemoteException) {
            over()
        }
        return Ear()
    }

    /** Two ways tell of the same end, and either can be the first: the dead process, and that nobody holds this service. */
    @Synchronized
    override fun onDestroy() {
        val other = life
        if (other != null && !other.pingBinder()) {
            over()
        } else if (other != null) {
            other.unlinkToDeath(end, 0)
            hold(null)
        }
        life = null
        super.onDestroy()
    }

    @Synchronized
    private fun over() {
        if (life == null) return
        life = null
        // Whoever falls right after the start would fall again and again.
        if (SystemClock.elapsedRealtime() - since < SHORTEST) return hold(null)
        try {
            startForegroundService(Intent(this, TunnelService::class.java).setAction(TunnelService.AGAIN))
        } catch (error: IllegalStateException) {
            Log.w("ioGrid", "Android does not let the VPN start again", error)
            return hold(null)
        }
        // If nobody comes, the phone would have no internet and nobody who says why.
        val last = heard
        Handler(Looper.getMainLooper()).postDelayed({ if (heard == last) hold(null) }, LONGEST)
    }

    companion object {
        const val LIFE = "life"
        const val HOLD = IBinder.FIRST_CALL_TRANSACTION
        const val LET_GO = HOLD + 1
        const val SHORTEST = 10_000L

        /** Android lets a process sleep ten seconds after nobody needs it any more, and then it could not let go. */
        const val LONGEST = 8_000L

        /** Grows with each word of the other process. */
        @Volatile private var heard = 0

        /** Of the process, not of the service: Android ends the service as soon as the other process is dead. */
        internal var held: ParcelFileDescriptor? = null
            private set

        @Synchronized
        internal fun hold(tunnel: ParcelFileDescriptor?) {
            heard++
            held?.close()
            held = tunnel
        }
    }
}
