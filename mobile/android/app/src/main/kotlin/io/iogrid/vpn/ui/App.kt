package io.iogrid.vpn.ui

import android.os.SystemClock
import android.text.format.DateUtils
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.Crossfade
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.IconButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Shadow
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.layout.boundsInRoot
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.repeatOnLifecycle
import io.iogrid.vpn.R
import io.iogrid.vpn.core.Free
import io.iogrid.vpn.core.Meter
import io.iogrid.vpn.core.News
import io.iogrid.vpn.core.Phase
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Plan
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.core.Report
import io.iogrid.vpn.core.Seen
import io.iogrid.vpn.core.Shield
import io.iogrid.vpn.core.Speed
import io.iogrid.vpn.core.Standing
import io.iogrid.vpn.core.Trouble
import io.iogrid.vpn.core.suggested
import io.iogrid.vpn.tunnel.Choices
import io.iogrid.vpn.tunnel.Pass
import io.iogrid.vpn.tunnel.Vpn
import io.iogrid.vpn.tunnel.Ways
import io.iogrid.vpn.tunnel.Web
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.collectLatest
import java.time.Instant

private enum class Page { PLACES, PROTECTION, SHARE, MONTH, PROOF }

@Composable
fun App(go: (Place) -> Unit) = Theme {
    val context = LocalContext.current
    val choices = remember { Choices.of(context) }
    val chosen by choices.chosen.collectAsStateWithLifecycle()
    val places by choices.places.collectAsStateWithLifecycle()
    val report by Vpn.report.collectAsStateWithLifecycle()
    val seen by Vpn.seen.collectAsStateWithLifecycle()
    val standing = Standing.of(report, seen)
    var page by rememberSaveable { mutableStateOf<Page?>(null) }
    val pass = remember { Pass.of(context) }
    val plan by pass.plan.collectAsStateWithLifecycle()
    val news by pass.news.collectAsStateWithLifecycle()
    var isLate by remember { mutableStateOf(false) }
    var history by remember { mutableStateOf(emptyList<Speed>()) }
    val owner = LocalLifecycleOwner.current

    LaunchedEffect(owner) {
        owner.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            Vpn.lookIfOld()
            // Again as soon as the phone has another network.
            Ways.of(context).best.collectLatest {
                isLate = try {
                    choices.found(Web(context).places().keys)
                    false
                } catch (_: Trouble) {
                    true
                }
                pass.refresh()
            }
        }
    }
    // The refusal has no words for the app, and a VPN that was on only falls silent: the plan says why.
    LaunchedEffect(report.problem, report.phase == Phase.ON) { pass.refresh() }
    LaunchedEffect(owner) {
        val meter = Meter()
        owner.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            while (true) {
                val now = Vpn.report.value
                history = if (now.phase == Phase.OFF) meter.clear() else meter.add(now.received, now.sent, SystemClock.elapsedRealtime())
                delay(1_000)
            }
        }
    }
    val touch = LocalHapticFeedback.current
    LaunchedEffect(report.phase, report.problem) {
        if (report.problem != null) touch.performHapticFeedback(HapticFeedbackType.Reject) else if (report.phase == Phase.ON) touch.performHapticFeedback(HapticFeedbackType.Confirm)
    }

    // Where the VPN goes out, or where it would.
    val place = if (report.phase != Phase.OFF && report.place.isNotEmpty()) Place(report.place) else choices.goal(chosen.place, places)
    val entry = when {
        report.phase != Phase.OFF -> report.entry?.let(::Place)
        chosen.isDouble -> Place.entries(places, place, choices.here).firstOrNull()
        else -> null
    }
    var free by remember { mutableStateOf(Free(0f, 0f, 1f, 1f)) }
    val dusk by animateColorAsState(Look.dusk.copy(alpha = if (report.phase == Phase.ON || report.phase == Phase.MOVING) 0.75f else 0.45f), tween(1_200), label = "dusk")
    Box(Modifier.fillMaxSize().background(Look.night).background(Brush.verticalGradient(listOf(Look.night, dusk, Look.night)))) {
        Globe(
            places, place, entry, choices.here, report.phase, history.lastOrNull()?.let { it.down + it.up } ?: 0.0, { free }, isIdle = !chosen.hasBegun,
            pick = { if (chosen.hasBegun) go(it) }, modifier = Modifier.fillMaxSize(),
        )
        AnimatedVisibility(chosen.hasBegun, enter = fadeIn(tween(600)), exit = fadeOut()) {
            BoxWithConstraints(Modifier.fillMaxSize().safeDrawingPadding()) {
                val most = maxHeight * 0.68f
                val space: @Composable (Modifier) -> Unit = { modifier ->
                    Spacer(modifier.onGloballyPositioned { it.boundsInRoot().let { b -> free = Free(b.left, b.top, b.right, maxOf(b.bottom, b.top + 1)) } })
                }
                val above: @Composable ColumnScope.() -> Unit = {
                    Above(plan, chosen.shield != Shield.OFF, { page = Page.SHARE }, { page = Page.PROTECTION })
                    Headline(report, standing)
                }
                val below: @Composable ColumnScope.() -> Unit = {
                    Chips(quick(choices, places, chosen.favourites, chosen.recent), chosen.favourites, report, go)
                    Plate(Modifier.heightIn(max = most), report) {
                        news?.let { NewsBox(it, pass::forget) { page = Page.MONTH } }
                        // That the phone is offline stands above already.
                        if (standing != Standing.OFFLINE) report.problem?.let {
                            Trouble(it, plan?.stopped, places.suggested(choices.here, besides = Place(report.place)), isLasting = standing == Standing.HELD, go) { page = Page.MONTH }
                        }
                        PlaceRow(place, entry, choices.here?.let { h -> place.point?.distance(h) }) { page = Page.PLACES }
                        if (report.phase == Phase.ON && standing != Standing.OFFLINE) Live(seen, isThere = standing == Standing.PROTECTED, history) { page = Page.PROOF }
                        when (report.phase) {
                            Phase.OFF -> MainButton(stringResource(R.string.connect)) { go(place) }
                            Phase.CONNECTING -> MainButton(stringResource(R.string.cancel), isQuiet = true) { Vpn.leave() }
                            else -> MainButton(stringResource(R.string.disconnect), isQuiet = true) { Vpn.leave() }
                        }
                    }
                }
                if (maxWidth > maxHeight && maxWidth >= 600.dp) {
                    Row(Modifier.fillMaxSize()) {
                        Column(Modifier.weight(1f).fillMaxHeight()) {
                            above()
                            space(Modifier.fillMaxWidth().weight(1f))
                        }
                        Column(Modifier.width(400.dp).fillMaxHeight().padding(bottom = 8.dp), verticalArrangement = Arrangement.Bottom) { below() }
                    }
                } else {
                    Column(Modifier.fillMaxSize().padding(bottom = 8.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                        above()
                        space(Modifier.fillMaxWidth().weight(1f))
                        below()
                    }
                }
            }
        }
        AnimatedVisibility(!chosen.hasBegun, enter = fadeIn(), exit = fadeOut(tween(600))) {
            Welcome({ choices.change { it.copy(hasBegun = true) } }) { free = it }
        }
    }
    when (page) {
        Page.PLACES -> PlacesPage(choices, places, chosen, report, isLate, close = { page = null }) {
            page = null
            go(it)
        }
        Page.PROTECTION -> ProtectionPage(choices, chosen) { page = null }
        Page.SHARE -> SharePage(plan, openMonth = { page = Page.MONTH }) { page = null }
        Page.MONTH -> MonthPage(pass) { page = null }
        Page.PROOF -> ProofPage(report, seen) { page = null }
        null -> Unit
    }
}

/** One tap to the places one needs: the favourites, the last ones, the nearest crossing, the large ones. */
private fun quick(choices: Choices, places: List<Place>, favourites: Set<String>, recent: List<String>): List<Place> {
    val there = places.associateBy { it.id }
    return ((favourites + recent).mapNotNull(there::get) + listOfNotNull(places.suggested(choices.here)) + places.filter { it.isHub }).distinct().take(12)
}

@Composable
private fun Above(plan: Plan?, isShielded: Boolean, openShare: () -> Unit, openProtection: () -> Unit) {
    Row(Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 4.dp), horizontalArrangement = Arrangement.SpaceBetween) {
        val text = when {
            plan == null -> null
            plan.isPaid(Instant.now()) -> stringResource(R.string.no_limit)
            else -> stringResource(R.string.left_of, sizeText(plan.left), sizeText(plan.freeBytes))
        }
        if (text == null) Spacer(Modifier) else Bead(openShare, label = stringResource(R.string.free_this_month)) {
            Row(Modifier.padding(horizontal = 14.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Ring(plan?.share ?: 1.0)
                Text(text, fontSize = 14.sp, fontWeight = FontWeight.SemiBold)
            }
        }
        Bead(openProtection, Modifier.width(48.dp)) { Sign(R.drawable.ic_shield, if (isShielded) Look.sun else Look.ink, says = stringResource(R.string.protection)) }
    }
}

@Composable
private fun Headline(report: Report, standing: Standing) {
    val context = LocalContext.current
    val goal = report.goalPlace.title(context)
    val title = when {
        standing == Standing.OFF -> stringResource(R.string.where_to)
        standing == Standing.OFFLINE || standing == Standing.HELD -> stringResource(standing.brief)
        report.phase == Phase.CONNECTING -> stringResource(R.string.going_to, goal)
        standing == Standing.PROTECTED -> stringResource(R.string.you_are_in, Place(report.place).title(context))
        standing == Standing.CHECKING -> goal
        report.phase == Phase.ON -> stringResource(R.string.not_in, goal)
        else -> if (report.isAsked) stringResource(R.string.moving_to, goal) else stringResource(R.string.looking_for_another_way)
    }
    val dark = TextStyle(shadow = Shadow(Look.night.copy(alpha = 0.8f), blurRadius = 24f))
    Column(Modifier.fillMaxWidth().padding(horizontal = 24.dp, vertical = 10.dp), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Crossfade(title, animationSpec = tween(400), label = "title") {
            Text(
                it, Modifier.fillMaxWidth().semantics { heading(); liveRegion = LiveRegionMode.Polite }, fontSize = 32.sp, lineHeight = 38.sp, fontWeight = FontWeight.Bold,
                textAlign = TextAlign.Center, maxLines = 2, overflow = TextOverflow.Ellipsis, style = dark,
            )
        }
        Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
            if (standing.isBad) Sign(R.drawable.ic_warning, Look.trouble, 16.dp) else if (standing == Standing.PROTECTED) Sign(R.drawable.ic_lock, size = 16.dp)
            Text(stringResource(standing.line), color = if (standing.isBad) Look.trouble else Look.soft, fontSize = 15.sp, fontWeight = FontWeight.Medium, textAlign = TextAlign.Center, style = dark)
            if (standing == Standing.PROTECTED) Clock(report.since)
        }
    }
}

@Composable
private fun Clock(since: Long) {
    val seconds by produceState((SystemClock.elapsedRealtime() - since) / 1000, since) {
        while (true) {
            value = (SystemClock.elapsedRealtime() - since) / 1000
            delay(1_000)
        }
    }
    Text(DateUtils.formatElapsedTime(seconds.coerceAtLeast(0)), color = Look.soft, fontSize = 15.sp, fontWeight = FontWeight.Medium, style = TextStyle(fontFeatureSettings = "tnum"))
}

@Composable
private fun Chips(places: List<Place>, favourites: Set<String>, report: Report, go: (Place) -> Unit) {
    val context = LocalContext.current
    val there = stringResource(R.string.go_there)
    LazyRow(Modifier.fillMaxWidth().padding(bottom = 12.dp), contentPadding = PaddingValues(horizontal = 18.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        items(places, key = { it.id }) { place ->
            val isHere = report.phase == Phase.ON && place.id == report.place
            Bead({ go(place) }, Modifier.animateItem(), tint = if (isHere) Look.sun.copy(alpha = 0.35f) else null, label = there) {
                Row(Modifier.padding(horizontal = 14.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(7.dp)) {
                    Text(place.flag, fontSize = 16.sp)
                    Text(place.title(context), fontSize = 15.sp, fontWeight = FontWeight.Medium)
                    if (place.id in favourites) Sign(R.drawable.ic_star, size = 14.dp)
                }
            }
        }
    }
}

@Composable
private fun Plate(modifier: Modifier, report: Report, content: @Composable ColumnScope.() -> Unit) {
    Box(Modifier.padding(horizontal = 12.dp).widthIn(max = 560.dp).plate()) {
        Column(
            modifier.verticalScroll(rememberScrollState()).animateContentSize(tween(if (report.phase == Phase.ON) 400 else 250)).padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp), content = content,
        )
    }
}

@Composable
private fun PlaceRow(place: Place, entry: Place?, distance: Double?, open: () -> Unit) {
    val context = LocalContext.current
    val detail = listOfNotNull(
        place.countryName.takeIf { place.city.isNotEmpty() },
        entry?.let { stringResource(R.string.through, it.title(context)) } ?: distance?.let(::wayText),
    ).joinToString(" · ")
    Row(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(18.dp)).clickable(onClickLabel = stringResource(R.string.choose_place), role = Role.Button, onClick = open).padding(4.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Text(place.flag, fontSize = 34.sp)
        Column(Modifier.weight(1f)) {
            Text(place.title(context), fontSize = 20.sp, fontWeight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text(detail, color = Look.soft, fontSize = 15.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        Sign(R.drawable.ic_keyboard_arrow_up, Look.soft, 26.dp)
    }
}

@Composable
private fun Live(seen: Seen?, isThere: Boolean, history: List<Speed>, open: () -> Unit) {
    val now = history.lastOrNull() ?: Speed()
    Column(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(18.dp)).clickable(onClickLabel = stringResource(R.string.your_connection), role = Role.Button, onClick = open).padding(4.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
            Figure(R.drawable.ic_arrow_downward, Look.sun, speedText(now.down), stringResource(R.string.download))
            Figure(R.drawable.ic_arrow_upward, Look.ice, speedText(now.up), stringResource(R.string.upload))
            seen?.delay?.let { Figure(R.drawable.ic_timer, Look.soft, delayText(it), stringResource(R.string.there_and_back)) }
        }
        SpeedLines(history, Modifier.fillMaxWidth().heightIn(min = 38.dp, max = 38.dp))
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            if (seen == null) {
                CircularProgressIndicator(Modifier.size(14.dp), Look.soft, 2.dp)
                Text(stringResource(R.string.checking), Modifier.weight(1f), color = Look.soft, fontSize = 13.sp)
            } else {
                if (isThere) Sign(R.drawable.ic_verified, size = 16.dp) else Sign(R.drawable.ic_warning, Look.trouble, 16.dp)
                Text(stringResource(R.string.websites_see, Place.countryName(seen.country)), fontSize = 13.sp, fontWeight = FontWeight.Medium)
                Text(seen.address, Modifier.weight(1f), color = Look.soft, fontSize = 13.sp, maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
            }
            Sign(R.drawable.ic_chevron_right, Look.soft, 18.dp)
        }
    }
}

@Composable
private fun Figure(icon: Int, color: Color, text: String, says: String) {
    Row(Modifier.semantics(mergeDescendants = true) {}, verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
        Sign(icon, color, 16.dp, says)
        Text(text, fontSize = 13.sp, fontWeight = FontWeight.SemiBold, style = TextStyle(fontFeatureSettings = "tnum"))
    }
}

@Composable
private fun Trouble(problem: Problem, reason: String?, next: Place?, isLasting: Boolean, go: (Place) -> Unit, openMonth: () -> Unit) {
    val shown = if (reason != null) Problem.STOPPED else problem
    val context = LocalContext.current
    Word(stringResource(shown.title), stringResource(shown.advice), if (isLasting) null else Vpn::forget, reason) {
        if (shown.elsewhere && next != null) Way(stringResource(R.string.go_instead, next.title(context))) { go(next) }
        if (shown == Problem.SHARE_USED) Way(stringResource(R.string.month_elsewhere), openMonth)
    }
}

@Composable
private fun NewsBox(news: News, forget: () -> Unit, openMonth: () -> Unit) {
    val (title, advice) = when (news) {
        News.NEW_NUMBER -> R.string.new_number to R.string.new_number_advice
        News.TAKEN_OFF -> R.string.taken_off to R.string.taken_off_advice
    }
    Word(stringResource(title), stringResource(advice), forget) { Way(stringResource(R.string.enter_code), openMonth) }
}

/** [close] null: it stays as long as it is so. */
@Composable
private fun Word(title: String, advice: String, close: (() -> Unit)?, reason: String? = null, ways: @Composable () -> Unit) {
    Row(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(18.dp)).background(Look.trouble.copy(alpha = 0.12f)).padding(start = 12.dp, top = 12.dp, bottom = 12.dp).semantics { liveRegion = LiveRegionMode.Assertive },
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Sign(R.drawable.ic_warning, Look.trouble)
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
            Text(title, fontSize = 15.sp, fontWeight = FontWeight.SemiBold)
            if (reason != null) Text(reason, fontSize = 13.sp)
            Text(advice, color = Look.soft, fontSize = 13.sp)
            ways()
        }
        if (close != null) IconButton(close) { Sign(R.drawable.ic_close, Look.soft, 18.dp, stringResource(R.string.close)) }
    }
}

@Composable
private fun Way(text: String, go: () -> Unit) {
    Box(Modifier.heightIn(min = 48.dp).clickable(role = Role.Button, onClick = go), contentAlignment = Alignment.CenterStart) {
        Text(text, color = Look.sun, fontSize = 14.sp, fontWeight = FontWeight.SemiBold)
    }
}
