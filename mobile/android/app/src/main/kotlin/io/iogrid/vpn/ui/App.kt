package io.iogrid.vpn.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.Button
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.iogrid.vpn.R
import io.iogrid.vpn.core.Phase
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Trouble
import io.iogrid.vpn.tunnel.Choices
import io.iogrid.vpn.tunnel.Vpn
import io.iogrid.vpn.tunnel.Web

@Composable
fun App(go: (Place) -> Unit) {
    val context = LocalContext.current
    val choices = remember { Choices.of(context) }
    val report by Vpn.report.collectAsStateWithLifecycle()
    val seen by Vpn.seen.collectAsStateWithLifecycle()
    val places by choices.places.collectAsStateWithLifecycle()
    LaunchedEffect(Unit) {
        try {
            choices.found(Web(context).places().keys)
        } catch (_: Trouble) {
            // The list of the last time stays.
        }
    }
    Column(Modifier.fillMaxSize().background(Color(0xFF050A1C)).safeDrawingPadding().padding(16.dp)) {
        val name = Place(report.place).name
        val title = when (report.phase) {
            Phase.OFF -> stringResource(R.string.where_to)
            Phase.CONNECTING -> stringResource(R.string.going_to, name)
            Phase.ON -> stringResource(R.string.you_are_in, name)
            Phase.MOVING -> stringResource(R.string.moving_to, name)
        }
        Text(title, color = Color.White, fontSize = 28.sp)
        Text(report.problem?.name.orEmpty(), color = Color.White)
        Text(seen?.let { "${it.country} ${it.address} ${it.delay} ms" }.orEmpty(), color = Color.White)
        Text("${report.received} ${report.sent} second key ${report.hasSecondKey} disguise ${report.isDisguised}", color = Color.White)
        Button(onClick = { if (report.phase == Phase.OFF) go(choices.goal) else Vpn.leave() }) {
            Text(stringResource(if (report.phase == Phase.OFF) R.string.connect else R.string.disconnect))
        }
        LazyColumn {
            items(places, key = { it.id }) { place ->
                Text("${place.flag} ${place.name}", color = Color.White, modifier = Modifier.fillMaxWidth().clickable { go(place) }.padding(14.dp))
            }
        }
    }
}
