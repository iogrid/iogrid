package io.iogrid.vpn.ui

import android.app.StatusBarManager
import android.content.ComponentName
import android.content.Intent
import android.graphics.drawable.Icon
import android.os.Build
import android.os.SystemClock
import android.provider.Settings
import androidx.annotation.DrawableRes
import androidx.annotation.StringRes
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.iogrid.vpn.BuildConfig
import io.iogrid.vpn.R
import io.iogrid.vpn.core.Meter
import io.iogrid.vpn.core.Phase
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Report
import io.iogrid.vpn.core.Seen
import io.iogrid.vpn.core.Shield
import io.iogrid.vpn.core.Speed
import io.iogrid.vpn.core.Standing
import io.iogrid.vpn.tunnel.Account
import io.iogrid.vpn.tunnel.Choices
import io.iogrid.vpn.tunnel.Chosen
import io.iogrid.vpn.tunnel.Step
import io.iogrid.vpn.tunnel.SwitchTile
import io.iogrid.vpn.tunnel.Vpn
import kotlinx.coroutines.launch

@Composable
private fun Group(content: @Composable ColumnScope.() -> Unit) {
    Column(Modifier.padding(horizontal = 16.dp, vertical = 6.dp).fillMaxWidth().clip(RoundedCornerShape(22.dp)).background(Look.veil.copy(alpha = 0.06f)), content = content)
}

/** One line of a page: a sign, a text, and what stands at its end. */
@Composable
private fun Line(@DrawableRes icon: Int, text: String, modifier: Modifier = Modifier, isSoft: Boolean = false, tint: Color = Look.sun, end: @Composable () -> Unit = {}) {
    Row(modifier.fillMaxWidth().heightIn(min = 56.dp).padding(horizontal = 16.dp, vertical = 10.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp)) {
        Sign(icon, tint)
        if (isSoft) Text(text, Modifier.weight(1f), color = Look.soft, fontSize = 14.sp, lineHeight = 20.sp) else Text(text, Modifier.weight(1f), fontSize = 16.sp)
        end()
    }
}

@Composable
private fun Toggle(@DrawableRes icon: Int, text: String, isOn: Boolean, change: (Boolean) -> Unit) {
    Line(icon, text, Modifier.toggleable(isOn, role = Role.Switch, onValueChange = change)) { Switch(isOn, null) }
}

@Composable
private fun Scrolled(content: @Composable ColumnScope.() -> Unit) {
    Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).navigationBarsPadding().padding(top = 8.dp, bottom = 24.dp), content = content)
}

/** Down as a field, up as a line: the last minute. */
@Composable
fun SpeedLines(history: List<Speed>, modifier: Modifier) {
    val line = remember { Path() }
    Canvas(modifier) {
        val top = maxOf(60_000.0, history.maxOfOrNull { maxOf(it.down, it.up) } ?: 0.0) * 1.1
        val step = size.width / (Meter.LENGTH - 1)
        val start = size.width - step * (history.size - 1)
        fun trace(of: (Speed) -> Double) {
            line.rewind()
            history.forEachIndexed { i, speed ->
                val x = start + i * step
                val y = (size.height * (1 - of(speed) / top)).toFloat()
                if (i == 0) line.moveTo(x, y) else line.lineTo(x, y)
            }
        }
        if (history.size > 1) {
            val stroke = Stroke(2.dp.toPx(), cap = StrokeCap.Round, join = StrokeJoin.Round)
            trace(Speed::up)
            drawPath(line, Look.ice.copy(alpha = 0.8f), style = Stroke(1.5.dp.toPx(), cap = StrokeCap.Round, join = StrokeJoin.Round))
            trace(Speed::down)
            drawPath(line, Look.sun, style = stroke)
            line.lineTo(size.width, size.height)
            line.lineTo(start, size.height)
            line.close()
            drawPath(line, Brush.verticalGradient(listOf(Look.sun.copy(alpha = 0.3f), Look.sun.copy(alpha = 0f))))
        }
    }
}

@Composable
fun ProtectionPage(choices: Choices, chosen: Chosen, account: Account, close: () -> Unit) {
    val context = LocalContext.current
    val step by account.step.collectAsStateWithLifecycle()
    fun change(how: (Chosen) -> Chosen) {
        choices.change(how)
        Vpn.adopt(context)
    }
    Page(stringResource(R.string.protection), close) {
        Scrolled {
            Head(stringResource(R.string.block))
            Group {
                Column(Modifier.selectableGroup()) {
                    BLOCKS.forEach { (shield, name) ->
                        Row(
                            Modifier.fillMaxWidth().selectable(chosen.shield == shield, role = Role.RadioButton) { change { it.copy(shield = shield) } }.heightIn(min = 52.dp).padding(horizontal = 16.dp),
                            verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp),
                        ) {
                            RadioButton(chosen.shield == shield, null)
                            Text(stringResource(name), fontSize = 16.sp)
                        }
                    }
                }
            }
            Note(
                stringResource(
                    when (chosen.shield) {
                        Shield.OFF -> R.string.block_off_note
                        Shield.ADS, Shield.FAMILY -> R.string.block_ads_note
                        Shield.THREATS -> R.string.block_threats_note
                    },
                ),
            )
            if (chosen.shield != Shield.OFF) Note(stringResource(R.string.block_limits))
            Group { Toggle(R.drawable.ic_route, stringResource(R.string.double_), chosen.isDouble) { isOn -> change { it.copy(isDouble = isOn) } } }
            Note(stringResource(R.string.double_text))
            Note(stringResource(R.string.double_note))
            Group { Toggle(R.drawable.ic_theater_comedy, stringResource(R.string.disguise), chosen.isDisguised) { isOn -> change { it.copy(isDisguised = isOn) } } }
            Note(stringResource(R.string.disguise_note))
            Group {
                Line(R.drawable.ic_all_inclusive, stringResource(R.string.always_on), Modifier.clickable(role = Role.Button) { context.startActivity(Intent(Settings.ACTION_VPN_SETTINGS)) }) {
                    Sign(R.drawable.ic_chevron_right, Look.soft)
                }
                val name = stringResource(R.string.app_name)
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                    Line(R.drawable.ic_toggle_on, stringResource(R.string.add_tile), Modifier.clickable(role = Role.Button) {
                        context.getSystemService(StatusBarManager::class.java).requestAddTileService(
                            ComponentName(context, SwitchTile::class.java), name, Icon.createWithResource(context, R.drawable.ic_switch), context.mainExecutor,
                        ) {}
                    })
                }
            }
            Note(stringResource(R.string.always_on_note))
            Head(stringResource(R.string.your_privacy))
            Group {
                Line(R.drawable.ic_shield, stringResource(R.string.fact_waits), isSoft = true)
                Line(R.drawable.ic_visibility_off, stringResource(R.string.fact_provider), isSoft = true)
                Line(R.drawable.ic_computer, stringResource(R.string.fact_computer), isSoft = true)
                Line(R.drawable.ic_lock, stringResource(R.string.fact_account), isSoft = true)
            }
            Spacer(Modifier.height(10.dp))
            Group {
                (step as? Step.In)?.let { SignedIn(it.address, account, close) }
                Value(stringResource(R.string.version), BuildConfig.VERSION_NAME)
            }
            Row(Modifier.padding(horizontal = 24.dp), horizontalArrangement = Arrangement.spacedBy(28.dp)) {
                Link(R.string.privacy, PRIVACY)
                Link(R.string.delete_account, "https://iogrid.org/you/leave")
            }
        }
    }
}

private val BLOCKS = listOf(
    Shield.OFF to R.string.block_nothing, Shield.ADS to R.string.block_ads, Shield.THREATS to R.string.block_threats, Shield.FAMILY to R.string.block_family,
)

const val PRIVACY = "https://iogrid.org/legal/mobile-privacy"

/** A page of our website. Its address does not say whose phone this is. */
@Composable
fun Link(@StringRes text: Int, address: String) {
    val browser = LocalUriHandler.current
    // A phone without a browser opens nothing, and says so with an error.
    Way(stringResource(text)) { runCatching { browser.openUri(address) } }
}

@Composable
private fun SignedIn(address: String, account: Account, close: () -> Unit) {
    val scope = rememberCoroutineScope()
    Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 4.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp)) {
        Text(address, Modifier.weight(1f), fontSize = 16.sp, maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
        Way(stringResource(R.string.sign_out)) {
            scope.launch {
                account.signOut()
                if (!account.isIn) close()
            }
        }
    }
    Said(account, Modifier.padding(horizontal = 16.dp, vertical = 4.dp))
}

@Composable
private fun Value(name: String, value: String) {
    Row(Modifier.fillMaxWidth().heightIn(min = 52.dp).padding(horizontal = 16.dp, vertical = 10.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp)) {
        Text(name, Modifier.weight(1f), fontSize = 16.sp)
        Text(value, color = Look.soft, fontSize = 16.sp, style = TextStyle(fontFeatureSettings = "tnum"))
    }
}

/** Does it really work? Everything here is measured now, through the tunnel. */
@Composable
fun ProofPage(report: Report, seen: Seen?, close: () -> Unit) = Page(stringResource(R.string.your_connection), close) {
    val context = LocalContext.current
    val place = report.goalPlace
    val isOn = report.phase == Phase.ON
    val standing = Standing.of(report, seen)
    LaunchedEffect(Unit) { Vpn.lookIfOld() }
    Scrolled {
        Column(Modifier.fillMaxWidth().heightIn(min = 190.dp).padding(16.dp), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(6.dp, Alignment.CenterVertically)) {
            if (seen == null) {
                CircularProgressIndicator()
            } else {
                Text(Place.flag(seen.country), fontSize = 60.sp)
                Text(Place.countryName(seen.country), fontSize = 28.sp, fontWeight = FontWeight.Bold, textAlign = TextAlign.Center)
                SelectionContainer { Text(seen.address, color = Look.soft, fontSize = 16.sp, fontFamily = FontFamily.Monospace) }
            }
        }
        Group {
            if (standing == Standing.FAILED) {
                Line(R.drawable.ic_warning, stringResource(R.string.check_failed_advice), tint = Look.trouble)
            } else {
                Check(standing == Standing.PROTECTED, stringResource(R.string.all_through))
            }
            Check(standing == Standing.PROTECTED, stringResource(R.string.websites_see, place.countryName))
            if (isOn) {
                report.entry?.let { Check(true, stringResource(R.string.in_at, Place(it).title(context), place.title(context))) }
                if (report.isDisguised) Check(true, stringResource(R.string.in_disguise))
                if (report.hasSecondKey) Check(true, stringResource(R.string.second_key, place.title(context)))
            }
            seen?.delay?.let { Value(stringResource(R.string.there_and_back), delayText(it)) }
        }
        if (seen != null) Note(stringResource(R.string.asked_at, timeText(wall(seen.at))))
        if (isOn) {
            Head(stringResource(R.string.since, timeText(wall(report.since))))
            Group {
                Value(stringResource(R.string.received), sizeText(report.received))
                Value(stringResource(R.string.sent), sizeText(report.sent))
            }
        }
        Group { Line(R.drawable.ic_refresh, stringResource(R.string.look_again), Modifier.clickable(enabled = isOn, role = Role.Button, onClick = Vpn::lookAgain)) }
    }
}

/** The clock on the wall, of the one that counts since the phone has started. */
private fun wall(at: Long) = System.currentTimeMillis() - (SystemClock.elapsedRealtime() - at)

@Composable
private fun Check(isGood: Boolean, text: String) {
    Row(Modifier.fillMaxWidth().heightIn(min = 52.dp).padding(horizontal = 16.dp, vertical = 10.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp)) {
        Sign(if (isGood) R.drawable.ic_check_circle else R.drawable.ic_radio_button_unchecked, if (isGood) Look.sun else Look.soft)
        Text(text, Modifier.weight(1f), fontSize = 16.sp, lineHeight = 21.sp)
    }
}
