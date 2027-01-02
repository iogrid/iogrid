package io.iogrid.vpn

import android.Manifest
import android.content.Context
import android.content.Intent
import android.graphics.Color
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts.RequestPermission
import androidx.activity.result.contract.ActivityResultContracts.StartActivityForResult
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.repeatOnLifecycle
import io.iogrid.vpn.core.Phase
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.tunnel.Account
import io.iogrid.vpn.tunnel.Choices
import io.iogrid.vpn.tunnel.Vpn
import io.iogrid.vpn.ui.App
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch

class MainActivity : ComponentActivity() {
    private val asking = registerForActivityResult(StartActivityForResult()) { answer ->
        if (answer.resultCode == RESULT_OK) Vpn.go(this) else Vpn.refuse(Problem.NOT_ALLOWED)
    }

    private val notices = registerForActivityResult(RequestPermission()) { isAllowed -> if (isAllowed) Vpn.showNotice() }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        // The app is dark, whatever the phone is set to.
        enableEdgeToEdge(SystemBarStyle.dark(Color.TRANSPARENT), SystemBarStyle.dark(Color.TRANSPARENT))
        setContent { App(go = ::go) }
        Vpn.resume(this)
        if (savedInstanceState == null) begin(intent)
        // Not before it is of use: the notification says where one is, and ends the VPN.
        lifecycleScope.launch {
            repeatOnLifecycle(Lifecycle.State.RESUMED) {
                Vpn.report.first { it.phase == Phase.ON }
                val choices = Choices.of(this@MainActivity)
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU && !choices.isAskedForNotices) {
                    choices.isAskedForNotices = true
                    notices.launch(Manifest.permission.POST_NOTIFICATIONS)
                }
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        begin(intent)
    }

    private fun begin(intent: Intent) {
        // Who comes back from the list of the open apps has asked for nothing.
        val isAsked = intent.component?.className == CONNECT && intent.flags and Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY == 0
        if (isAsked && Vpn.report.value.phase == Phase.OFF) go(Choices.of(this).goal)
    }

    private fun go(to: Place) {
        val now = Vpn.report.value
        if (now.phase != Phase.OFF && now.goalPlace == to) return
        val choices = Choices.of(this)
        if (!Account.of(this).isIn) return choices.change { it.copy(place = to.id) }
        choices.went(to)
        val question = Vpn.permission(this)
        if (question == null) Vpn.go(this) else asking.launch(question)
    }

    companion object {
        private const val CONNECT = "io.iogrid.vpn.Connect"

        /** Opens the page, and the VPN goes on: where Android has to ask the person first, only a page can do it. */
        fun connect(context: Context): Intent = Intent().setClassName(context, CONNECT).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
    }
}
