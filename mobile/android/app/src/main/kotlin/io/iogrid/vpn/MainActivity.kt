package io.iogrid.vpn

import android.content.Intent
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts.StartActivityForResult
import io.iogrid.vpn.core.Phase
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.tunnel.Choices
import io.iogrid.vpn.tunnel.Vpn
import io.iogrid.vpn.ui.App

class MainActivity : ComponentActivity() {
    private val asking = registerForActivityResult(StartActivityForResult()) { answer ->
        if (answer.resultCode == RESULT_OK) Vpn.go(this) else Vpn.refuse(Problem.NOT_ALLOWED)
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        setContent { App(go = ::go) }
        if (savedInstanceState == null) begin(intent)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        begin(intent)
    }

    /** From the tile, when Android has not been asked yet. */
    private fun begin(intent: Intent) {
        if (intent.action == CONNECT && Vpn.report.value.phase == Phase.OFF) go(Choices.of(this).goal)
    }

    private fun go(to: Place) {
        Choices.of(this).went(to)
        val question = Vpn.permission(this)
        if (question == null) Vpn.go(this) else asking.launch(question)
    }

    companion object {
        const val CONNECT = "io.iogrid.vpn.CONNECT"
    }
}
