package io.iogrid.vpn.tunnel

import android.annotation.SuppressLint
import android.app.PendingIntent
import android.content.Intent
import android.os.Build
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService
import io.iogrid.vpn.MainActivity
import io.iogrid.vpn.R
import io.iogrid.vpn.core.Phase
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Report
import io.iogrid.vpn.ui.title
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch

/** The switch in the quick settings of Android. */
class SwitchTile : TileService() {
    private var looking: CoroutineScope? = null

    override fun onStartListening() {
        looking?.cancel()
        looking = CoroutineScope(Dispatchers.Main.immediate).also { scope ->
            scope.launch { Vpn.report.map { it.phase to it.place }.distinctUntilChanged().collect { show(Vpn.report.value) } }
        }
    }

    override fun onStopListening() {
        looking?.cancel()
        looking = null
    }

    private fun show(report: Report) {
        val tile = qsTile ?: return
        val goal = report.place.takeIf { report.phase != Phase.OFF && it.isNotEmpty() }?.let(::Place) ?: Choices.of(this).goal
        tile.state = if (report.phase == Phase.OFF) Tile.STATE_INACTIVE else Tile.STATE_ACTIVE
        tile.label = getString(R.string.app_name)
        tile.subtitle = if (report.phase == Phase.CONNECTING) getString(R.string.one_moment) else goal.title(this)
        tile.updateTile()
    }

    override fun onClick() {
        when {
            Vpn.report.value.phase != Phase.OFF -> Vpn.leave()
            // Only a window can ask for the permission.
            Vpn.permission(this) != null -> openApp()
            else -> Vpn.go(this)
        }
    }

    @SuppressLint("StartActivityAndCollapseDeprecated")
    private fun openApp() {
        val app = Intent(this, MainActivity::class.java).setAction(MainActivity.CONNECT).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            startActivityAndCollapse(PendingIntent.getActivity(this, 2, app, PendingIntent.FLAG_IMMUTABLE))
        } else {
            @Suppress("DEPRECATION") startActivityAndCollapse(app)
        }
    }
}
