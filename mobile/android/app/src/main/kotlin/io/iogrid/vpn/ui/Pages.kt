package io.iogrid.vpn.ui

import android.app.StatusBarManager
import android.content.ClipData
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.graphics.drawable.Icon
import android.os.Build
import android.os.PersistableBundle
import android.os.SystemClock
import android.provider.Settings
import androidx.annotation.DrawableRes
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextField
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.layout.boundsInRoot
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.platform.ClipEntry
import androidx.compose.ui.platform.LocalClipboard
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.iogrid.vpn.BuildConfig
import io.iogrid.vpn.R
import io.iogrid.vpn.core.Device
import io.iogrid.vpn.core.Free
import io.iogrid.vpn.core.Meter
import io.iogrid.vpn.core.MonthCode
import io.iogrid.vpn.core.Numbers
import io.iogrid.vpn.core.Phase
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Plan
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.core.Refusal
import io.iogrid.vpn.core.Report
import io.iogrid.vpn.core.Seen
import io.iogrid.vpn.core.Shield
import io.iogrid.vpn.core.Speed
import io.iogrid.vpn.core.Standing
import io.iogrid.vpn.core.Trouble
import io.iogrid.vpn.tunnel.Choices
import io.iogrid.vpn.tunnel.Chosen
import io.iogrid.vpn.tunnel.Identity
import io.iogrid.vpn.tunnel.Pass
import io.iogrid.vpn.tunnel.SwitchTile
import io.iogrid.vpn.tunnel.Vpn
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.time.Instant
import java.time.OffsetDateTime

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

/** What is left of the free share, as a ring that grows smaller. */
@Composable
fun Ring(share: Double) {
    Canvas(Modifier.size(18.dp)) {
        val width = Stroke(3.dp.toPx(), cap = StrokeCap.Round)
        val at = Offset(width.width / 2, width.width / 2)
        val size = Size(size.width - width.width, size.height - width.width)
        drawArc(Look.veil.copy(alpha = 0.16f), 0f, 360f, false, at, size, style = width)
        if (share > 0) drawArc(if (share < 0.1) Look.trouble else Look.sun, -90f, (360 * share).toFloat(), false, at, size, style = width)
    }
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
fun SharePage(plan: Plan?, openMonth: () -> Unit, close: () -> Unit) = Page(stringResource(R.string.free_this_month), close) {
    val until = plan?.paidUntil?.takeIf { plan.isPaid(Instant.now()) }?.let { runCatching { OffsetDateTime.parse(it).toInstant().toEpochMilli() }.getOrNull() }
    Column(Modifier.padding(horizontal = 24.dp).navigationBarsPadding().padding(top = 12.dp, bottom = 28.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
        if (until != null) {
            Text(stringResource(R.string.no_limit), fontSize = 20.sp, fontWeight = FontWeight.SemiBold)
            Text(stringResource(R.string.until, dayText(until)), color = Look.soft, fontSize = 15.sp)
        } else if (plan != null) {
            Text(stringResource(R.string.left_of, sizeText(plan.left), sizeText(plan.freeBytes)), fontSize = 20.sp, fontWeight = FontWeight.SemiBold)
            Canvas(Modifier.fillMaxWidth().height(10.dp)) {
                val round = CornerRadius(size.height / 2)
                drawRoundRect(Look.veil.copy(alpha = 0.12f), cornerRadius = round)
                if (plan.left > 0) {
                    val color = if (plan.share < 0.1) Look.trouble else Look.sun
                    drawRoundRect(color, size = Size(maxOf(size.height, (size.width * plan.share).toFloat()), size.height), cornerRadius = round)
                }
            }
            Text(stringResource(R.string.share_used_advice), color = Look.soft, fontSize = 15.sp)
            MainButton(stringResource(R.string.month_elsewhere), isQuiet = true, onClick = openMonth)
        }
    }
}

/** Another device of the same person has a month without a limit: here somebody enters its code. */
@Composable
fun MonthPage(pass: Pass, close: () -> Unit) = Page(stringResource(R.string.your_month), close, isSecret = true) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var text by rememberSaveable { mutableStateOf("") }
    var isBusy by remember { mutableStateOf(false) }
    var trouble by remember { mutableStateOf<Int?>(null) }
    var devices by remember { mutableStateOf(emptyList<Device>()) }
    val code = MonthCode.of(text)
    fun enter(insteadOf: Device? = null) {
        if (code == null || isBusy) return
        isBusy = true
        scope.launch {
            try {
                pass.enter(code, insteadOf)
                // It stands still because the free share was used up.
                if (Vpn.report.value.problem == Problem.SHARE_USED) {
                    Vpn.forget()
                    Vpn.adopt(context)
                }
                close()
            } catch (refusal: Refusal) {
                trouble = refusal.why.words
                devices = refusal.devices
            } catch (error: Trouble) {
                trouble = when (error.problem) {
                    Problem.SERVICE_DOWN -> R.string.nothing_lost
                    Problem.MANY_NEW -> R.string.many_new_advice
                    else -> error.problem.title
                }
            } finally {
                isBusy = false
            }
        }
    }
    Scrolled {
        Column(Modifier.padding(horizontal = 24.dp, vertical = 12.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
            Text(stringResource(R.string.month_where), color = Look.soft, fontSize = 15.sp, lineHeight = 21.sp)
            TextField(
                text, { text = it }, Modifier.fillMaxWidth(), singleLine = true, shape = CircleShape, placeholder = { Text(stringResource(R.string.month_code)) },
                // So no keyboard learns it.
                keyboardOptions = KeyboardOptions(autoCorrectEnabled = false, keyboardType = KeyboardType.Password, imeAction = ImeAction.Done),
                keyboardActions = KeyboardActions(onDone = { enter() }), colors = fieldColors(),
            )
            trouble?.let { Text(stringResource(it), Modifier.semantics { liveRegion = LiveRegionMode.Polite }, color = Look.trouble, fontSize = 15.sp, lineHeight = 21.sp) }
            if (devices.isEmpty()) {
                MainButton(stringResource(R.string.use_month), isQuiet = code == null || isBusy, isReady = code != null && !isBusy) { enter() }
            }
        }
        if (devices.isNotEmpty()) {
            Group {
                devices.forEach { one ->
                    Line(R.drawable.ic_computer, "${one.name} ${one.mark}") {
                        Box(Modifier.heightIn(min = 48.dp).clickable(enabled = !isBusy, role = Role.Button) { enter(insteadOf = one) }, contentAlignment = Alignment.Center) {
                            Text(stringResource(R.string.take_off), color = Look.trouble, fontSize = 15.sp, fontWeight = FontWeight.SemiBold)
                        }
                    }
                }
            }
            Note(stringResource(R.string.month_full_advice))
        }
    }
}

@Composable
fun ProtectionPage(choices: Choices, chosen: Chosen, close: () -> Unit) {
    val context = LocalContext.current
    val number by produceState("") { value = withContext(Dispatchers.IO) { runCatching { Numbers.shown(Identity.number(context)) }.getOrDefault("") } }
    fun change(how: (Chosen) -> Chosen) {
        choices.change(how)
        Vpn.adopt(context)
    }
    var isShown by rememberSaveable { mutableStateOf(false) }
    Page(stringResource(R.string.protection), close, isSecret = isShown) {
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
                Line(R.drawable.ic_person_off, stringResource(R.string.fact_number), isSoft = true)
            }
            Spacer(Modifier.height(10.dp))
            Group {
                NumberLine(number, isShown) { isShown = true }
                Value(stringResource(R.string.version), BuildConfig.VERSION_NAME)
            }
            Note(stringResource(R.string.number_note))
            Links(Modifier.padding(horizontal = 24.dp))
        }
    }
}

private val BLOCKS = listOf(
    Shield.OFF to R.string.block_nothing, Shield.ADS to R.string.block_ads, Shield.THREATS to R.string.block_threats, Shield.FAMILY to R.string.block_family,
)

/** Both belong to the website, which has them for people without the app too. The address of neither says whose phone this is. */
@Composable
private fun Links(modifier: Modifier = Modifier) {
    val browser = LocalUriHandler.current
    Row(modifier, horizontalArrangement = Arrangement.spacedBy(28.dp)) {
        for ((text, address) in LINKS) Way(stringResource(text)) {
            // A phone without a browser opens nothing, and says so with an error.
            runCatching { browser.openUri(address) }
        }
    }
}

private val LINKS = listOf(R.string.privacy to "https://iogrid.org/legal/mobile-privacy", R.string.delete_number to "https://iogrid.org/vpn/delete")

/** The number is the key of this phone at our server. */
@Composable
private fun NumberLine(number: String, isShown: Boolean, show: () -> Unit) {
    val clipboard = LocalClipboard.current
    val scope = rememberCoroutineScope()
    var isCopied by remember { mutableStateOf(false) }
    val name = stringResource(R.string.your_number)
    Row(
        Modifier.fillMaxWidth().clickable(role = Role.Button) {
            if (!isShown) return@clickable show()
            val clip = ClipData.newPlainText(name, number)
            // ClipDescription.EXTRA_IS_SENSITIVE: Android 13 does not write it on the screen, and no keyboard keeps it.
            clip.description.extras = PersistableBundle().apply { putBoolean("android.content.extra.IS_SENSITIVE", true) }
            scope.launch {
                clipboard.setClipEntry(ClipEntry(clip))
                isCopied = true
            }
        }.padding(horizontal = 16.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Column(Modifier.weight(1f)) {
            Text(name, fontSize = 16.sp)
            Text(if (isShown || number.isEmpty()) number else "•••• " + number.takeLast(4), color = Look.soft, fontSize = 16.sp, style = TextStyle(fontFeatureSettings = "tnum"))
        }
        Text(stringResource(if (!isShown) R.string.show else if (isCopied) R.string.copied else R.string.copy), color = Look.sun, fontSize = 14.sp, fontWeight = FontWeight.SemiBold)
    }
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

/** What one reads before the first time. The globe turns above it. */
@Composable
fun Welcome(start: () -> Unit, free: (Free) -> Unit) {
    val shade = Brush.verticalGradient(0.2f to Look.night.copy(alpha = 0f), 0.4f to Look.night.copy(alpha = 0.92f), 0.5f to Look.night)
    Column(Modifier.fillMaxSize().background(shade).safeDrawingPadding(), horizontalAlignment = Alignment.CenterHorizontally) {
        Spacer(Modifier.fillMaxWidth().weight(1f).heightIn(min = 120.dp).onGloballyPositioned { it.boundsInRoot().let { b -> free(Free(b.left, b.top, b.right, maxOf(b.bottom, b.top + 1))) } })
        Column(
            Modifier.widthIn(max = 520.dp).weight(2.2f, fill = false).verticalScroll(rememberScrollState()).padding(start = 24.dp, top = 24.dp, end = 24.dp),
            horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(18.dp),
        ) {
            Text(stringResource(R.string.welcome_title), Modifier.fillMaxWidth().semantics { heading() }, fontSize = 42.sp, lineHeight = 46.sp, fontWeight = FontWeight.Bold)
            Text(stringResource(R.string.welcome_text), Modifier.fillMaxWidth(), color = Look.soft, fontSize = 19.sp, lineHeight = 26.sp)
            Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(14.dp)) {
                Promise(R.drawable.ic_person_off, stringResource(R.string.welcome_no_name))
                Promise(R.drawable.ic_redeem, stringResource(R.string.welcome_free))
                Promise(R.drawable.ic_visibility_off, stringResource(R.string.welcome_no_list))
            }
            Text(stringResource(R.string.we_get), Modifier.fillMaxWidth(), color = Look.soft, fontSize = 13.sp, lineHeight = 18.sp)
            MainButton(stringResource(R.string.start), onClick = start)
            Text(stringResource(R.string.welcome_note), color = Look.soft, fontSize = 13.sp, lineHeight = 18.sp, textAlign = TextAlign.Center)
            Links()
        }
    }
}

@Composable
private fun Promise(@DrawableRes icon: Int, text: String) {
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp)) {
        Box(Modifier.size(28.dp).clip(CircleShape), contentAlignment = Alignment.Center) { Sign(icon) }
        Text(text, fontSize = 16.sp, fontWeight = FontWeight.Medium)
    }
}
