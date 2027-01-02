package io.iogrid.vpn.tunnel

import android.annotation.SuppressLint
import android.app.PendingIntent
import android.os.Build
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService
import io.iogrid.vpn.MainActivity
import io.iogrid.vpn.R
import io.iogrid.vpn.core.Phase
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Standing
import io.iogrid.vpn.ui.brief
import io.iogrid.vpn.ui.title
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch

/** The switch in the quick settings of Android. */
class SwitchTile : TileService() {
    private var looking: CoroutineScope? = null

    override fun onStartListening() {
        looking?.cancel()
        looking = CoroutineScope(Dispatchers.Main.immediate).also { scope -> scope.launch { Vpn.sayings.collect { (standing, place, _) -> show(standing, place) } } }
        Vpn.lookIfOld()
    }

    override fun onStopListening() {
        looking?.cancel()
        looking = null
    }

    private fun show(standing: Standing, place: String) {
        val tile = qsTile ?: return
        tile.state = if (standing == Standing.OFF) Tile.STATE_INACTIVE else Tile.STATE_ACTIVE
        tile.label = getString(R.string.app_name)
        tile.subtitle = when (standing) {
            Standing.OFF -> Choices.of(this).goal.title(this)
            Standing.PROTECTED -> Place(place).title(this)
            else -> getString(standing.brief)
        }
        tile.updateTile()
    }

    override fun onClick() {
        when {
            // Whoever finds a locked phone does not take its protection away.
            Vpn.report.value.phase != Phase.OFF -> if (isSecure) unlockAndRun { Vpn.leave(this) } else Vpn.leave(this)
            // Only a window can ask for the permission, and for the sign-in.
            !Account.of(this).isIn || Vpn.permission(this) != null -> openApp()
            else -> Vpn.go(this)
        }
    }

    @SuppressLint("StartActivityAndCollapseDeprecated")
    private fun openApp() {
        val app = MainActivity.connect(this)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            startActivityAndCollapse(PendingIntent.getActivity(this, 2, app, PendingIntent.FLAG_IMMUTABLE))
        } else {
            @Suppress("DEPRECATION") startActivityAndCollapse(app)
        }
    }
}
