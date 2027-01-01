package io.iogrid.vpn.tunnel

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import androidx.core.app.NotificationCompat
import io.iogrid.vpn.MainActivity
import io.iogrid.vpn.R
import io.iogrid.vpn.core.Phase
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Proof
import io.iogrid.vpn.core.Report
import io.iogrid.vpn.ui.title

/** The quiet line that says that the VPN is on. Android wants it for everything that goes on behind a closed window. */
object Notice {
    const val ID = 1
    private const val CHANNEL = "on"

    fun of(context: Context, report: Report): Notification {
        val manager = context.getSystemService(NotificationManager::class.java)
        manager.createNotificationChannel(
            NotificationChannel(CHANNEL, context.getString(R.string.notice_channel), NotificationManager.IMPORTANCE_LOW).apply { setShowBadge(false) },
        )
        val title = when (report.phase) {
            Phase.ON -> if (Proof.of(report, Vpn.seen.value) == Proof.FAILED) R.string.check_failed else R.string.protected_
            Phase.MOVING -> R.string.stay_protected
            else -> R.string.one_moment
        }
        val open = PendingIntent.getActivity(context, 0, Intent(context, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE)
        val end = PendingIntent.getBroadcast(context, 1, Intent(context, EndReceiver::class.java), PendingIntent.FLAG_IMMUTABLE)
        return NotificationCompat.Builder(context, CHANNEL).setSmallIcon(R.drawable.ic_switch).setContentTitle(context.getString(title))
            .setContentText(report.place.takeIf { it.isNotEmpty() }?.let { Place(it).title(context) })
            .setContentIntent(open).setOngoing(true).setSilent(true).setShowWhen(false).setOnlyAlertOnce(true)
            .setForegroundServiceBehavior(NotificationCompat.FOREGROUND_SERVICE_IMMEDIATE)
            .addAction(0, context.getString(R.string.disconnect), end).build()
    }

    fun show(context: Context, report: Report) {
        if (report.phase != Phase.OFF) context.getSystemService(NotificationManager::class.java).notify(ID, of(context, report))
    }
}

/** The button "Disconnect" of the notification. */
class EndReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) = Vpn.leave()
}
