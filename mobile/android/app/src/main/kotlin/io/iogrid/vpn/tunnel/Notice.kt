package io.iogrid.vpn.tunnel

import android.app.AlarmManager
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.os.SystemClock
import androidx.core.app.NotificationCompat
import io.iogrid.vpn.MainActivity
import io.iogrid.vpn.R
import io.iogrid.vpn.core.Phase
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.core.Report
import io.iogrid.vpn.core.Standing
import io.iogrid.vpn.ui.brief
import io.iogrid.vpn.ui.line
import io.iogrid.vpn.ui.title

/** The quiet line that says that the VPN is on. Android wants it for everything that goes on behind a closed window. */
object Notice {
    const val ID = 1
    private const val CHANNEL = "on"

    const val OFF = 2
    private const val OFF_CHANNEL = "off"

    fun of(context: Context, report: Report): Notification {
        val manager = context.getSystemService(NotificationManager::class.java)
        manager.createNotificationChannel(
            NotificationChannel(CHANNEL, context.getString(R.string.notice_channel), NotificationManager.IMPORTANCE_LOW).apply { setShowBadge(false) },
        )
        val standing = Standing.of(report, Vpn.seen.value)
        val detail = when (standing) {
            Standing.CLOSED, Standing.OFFLINE -> context.getString(standing.line)
            Standing.HELD -> report.problem?.let { context.getString(it.title) }
            else -> report.place.takeIf { it.isNotEmpty() }?.let { Place(it).title(context) }
        }
        val open = PendingIntent.getActivity(context, 0, Intent(context, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE)
        val end = PendingIntent.getBroadcast(context, 1, Intent(context, EndReceiver::class.java), PendingIntent.FLAG_IMMUTABLE)
        // It is made for a service that is starting too, when there is nothing else to say yet.
        val title = if (standing == Standing.OFF) R.string.one_moment else standing.brief
        return NotificationCompat.Builder(context, CHANNEL).setSmallIcon(R.drawable.ic_switch).setContentTitle(context.getString(title)).setContentText(detail)
            .setContentIntent(open).setOngoing(true).setSilent(true).setShowWhen(false).setOnlyAlertOnce(true)
            .setForegroundServiceBehavior(NotificationCompat.FOREGROUND_SERVICE_IMMEDIATE)
            .addAction(NotificationCompat.Action.Builder(0, context.getString(R.string.disconnect), end).setAuthenticationRequired(true).build()).build()
    }

    fun show(context: Context, report: Report) {
        if (report.phase != Phase.OFF) context.getSystemService(NotificationManager::class.java).notify(ID, of(context, report))
    }

    /** The VPN was to be on, and nobody has switched it off: whoever thinks that it is on has to hear this. */
    fun off(context: Context, why: Problem? = null) {
        val manager = context.getSystemService(NotificationManager::class.java)
        manager.createNotificationChannel(NotificationChannel(OFF_CHANNEL, context.getString(R.string.vpn_is_off), NotificationManager.IMPORTANCE_DEFAULT))
        val connect = PendingIntent.getActivity(context, 3, MainActivity.connect(context), PendingIntent.FLAG_IMMUTABLE)
        val note = NotificationCompat.Builder(context, OFF_CHANNEL).setSmallIcon(R.drawable.ic_switch).setContentTitle(context.getString(R.string.vpn_is_off))
            .setContentText(context.getString(why?.title ?: R.string.tap_to_connect)).setContentIntent(connect).setAutoCancel(true)
        clear(context)
        manager.notify(OFF, note.build())
    }

    /** What a service has said last can outlive it, and Android lets nobody take that away. Another text in its place it takes. */
    fun clear(context: Context) {
        val manager = context.getSystemService(NotificationManager::class.java)
        manager.notify(ID, of(context, Report()))
        manager.cancel(ID)
    }

    fun on(context: Context) = context.getSystemService(NotificationManager::class.java).cancel(OFF)
}

/** The button "Disconnect" of the notification. */
class EndReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) = Vpn.leave(context)
}

/**
 * When nothing of the app is left, only Android can bring it back. After an update it tells us. When both processes have ended at
 * once it tells nobody, starts nothing and lets the last notification stand, which said "Protected". So its clock looks here once
 * a minute for as long as the VPN is to be on. It wakes no phone that is asleep.
 */
class BackReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action == Intent.ACTION_MY_PACKAGE_REPLACED || intent.action == LOOK) Vpn.resume(context)
    }

    companion object {
        internal const val LOOK = "io.iogrid.vpn.LOOK"
        private const val MINUTE = 60_000L

        private fun look(context: Context) =
            PendingIntent.getBroadcast(context, 4, Intent(context, BackReceiver::class.java).setAction(LOOK), PendingIntent.FLAG_IMMUTABLE)

        fun begin(context: Context) = context.getSystemService(AlarmManager::class.java)
            .setInexactRepeating(AlarmManager.ELAPSED_REALTIME, SystemClock.elapsedRealtime() + MINUTE, MINUTE, look(context))

        fun end(context: Context) = context.getSystemService(AlarmManager::class.java).cancel(look(context))
    }
}
