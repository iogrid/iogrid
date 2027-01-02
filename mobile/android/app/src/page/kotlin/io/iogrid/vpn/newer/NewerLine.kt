package io.iogrid.vpn.newer

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.iogrid.vpn.R
import io.iogrid.vpn.ui.Way

@Composable
fun NewerLine() {
    val context = LocalContext.current
    val newer = remember { Newer.of(context) }
    val version by newer.version.collectAsStateWithLifecycle()
    LifecycleResumeEffect(newer) {
        newer.look()
        onPauseOrDispose {}
    }
    version?.let { NewerRow(it) { newer.install(context) } }
}

@Composable
internal fun NewerRow(version: String, install: () -> Unit) {
    Row(Modifier.fillMaxWidth().padding(horizontal = 4.dp), horizontalArrangement = Arrangement.spacedBy(14.dp), verticalAlignment = Alignment.CenterVertically) {
        Text(stringResource(R.string.newer_here, version), Modifier.weight(1f), fontSize = 15.sp, fontWeight = FontWeight.Medium)
        Way(stringResource(R.string.newer_install), install)
    }
}
