package io.iogrid.vpn.ui

import android.content.Context
import android.graphics.Paint
import android.provider.Settings
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.calculateCentroid
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.withTransform
import androidx.compose.ui.graphics.nativeCanvas
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChange
import androidx.compose.ui.input.pointer.util.VelocityTracker
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.CustomAccessibilityAction
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.customActions
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.TextMeasurer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import io.iogrid.vpn.R
import io.iogrid.vpn.core.Arcs
import io.iogrid.vpn.core.Free
import io.iogrid.vpn.core.Motion
import io.iogrid.vpn.core.Phase
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Point
import io.iogrid.vpn.core.Space
import io.iogrid.vpn.core.Spot
import io.iogrid.vpn.core.onEarth
import io.iogrid.vpn.core.sun
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext
import java.nio.ByteBuffer
import java.nio.ByteOrder
import kotlin.math.hypot
import kotlin.math.max
import kotlin.math.min
import kotlin.math.sin
import kotlin.math.sqrt

/** The earth at night. Every light is a place where one can go out. */
@Composable
fun Globe(
    places: List<Place>,
    chosen: Place?,
    /** The first computer, when the way goes through two countries. */
    over: Place?,
    here: Point?,
    phase: Phase,
    /** Bytes in a second, for the sparks on the way. */
    flow: Double,
    /** The part that nothing covers. It is read while a picture is drawn. */
    free: () -> Free,
    /** Nobody has chosen yet: it turns slowly. */
    isIdle: Boolean,
    pick: (Place) -> Unit,
    modifier: Modifier = Modifier,
) {
    val context = LocalContext.current
    val motion = remember { Motion() }
    val picture = remember { GlobePicture(motion) }
    // Somebody has switched all movement off in the settings of the phone.
    val still = remember { Settings.Global.getFloat(context.contentResolver, Settings.Global.ANIMATOR_DURATION_SCALE, 1f) == 0f }
    val land by produceState(emptyList<Space>()) { value = withContext(Dispatchers.IO) { land(context) } }
    val measurer = rememberTextMeasurer(cacheSize = 64)
    val lights = remember(places, context) { places.mapNotNull { place -> place.point?.let { Light(place, place.title(context), it.onEarth()) } } }
    motion.show(chosen, over, here, phase, flow, isIdle, still)

    var frame by remember { mutableLongStateOf(0L) }
    val owner = LocalLifecycleOwner.current
    LaunchedEffect(owner) {
        owner.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            while (true) {
                withFrameNanos {
                    motion.step(it / 1e9)
                    frame = it
                }
                // About thirty pictures a second are enough while nothing moves fast.
                if (motion.isCalm) delay(24)
            }
        }
    }

    val lately by rememberUpdatedState(places)
    val pickLately by rememberUpdatedState(pick)
    val name = pluralStringResource(R.plurals.globe, lights.size, lights.size)
    val hint = stringResource(R.string.globe_hint)
    val closer = stringResource(R.string.closer)
    val whole = stringResource(R.string.whole_earth)
    Canvas(
        modifier
            .semantics {
                contentDescription = name
                stateDescription = hint
                customActions = listOf(
                    CustomAccessibilityAction(closer) { motion.look(closer = true); true },
                    CustomAccessibilityAction(whole) { motion.look(closer = false); true },
                )
            }
            .pointerInput(motion) {
                val reach = 30.dp.toPx().toDouble()
                var tappedAt = 0L
                awaitEachGesture {
                    val down = awaitFirstDown()
                    val speed = VelocityTracker()
                    var isMoved = false
                    // The rest of a drag in which two fingers were down: its jumps are not meant.
                    var isStray = false
                    var gone = Offset.Zero
                    while (true) {
                        val event = awaitPointerEvent()
                        val fingers = event.changes.filter { it.pressed }
                        if (fingers.isEmpty()) {
                            val at = event.changes.first()
                            if (isMoved) {
                                val fast = if (isStray) Offset.Zero else speed.calculateVelocity().let { Offset(it.x, it.y) }
                                motion.release(fast.x.toDouble(), fast.y.toDouble())
                            } else if (!at.isConsumed) {
                                val spot = Spot(at.position.x.toDouble(), at.position.y.toDouble())
                                val place = motion.place(lately, spot, reach)
                                if (place != null) {
                                    pickLately(place)
                                } else if (at.uptimeMillis - tappedAt < viewConfiguration.doubleTapTimeoutMillis) {
                                    motion.look(closer = !motion.isClose, at = spot)
                                }
                                tappedAt = at.uptimeMillis
                            }
                            break
                        }
                        if (fingers.size > 1) {
                            isMoved = true
                            isStray = true
                            val middle = event.calculateCentroid()
                            motion.pinch(event.calculateZoom().toDouble(), Spot(middle.x.toDouble(), middle.y.toDouble()))
                        } else if (!isStray) {
                            val step = fingers[0].positionChange()
                            gone += step
                            speed.addPosition(fingers[0].uptimeMillis, fingers[0].position)
                            if (!isMoved && gone.getDistance() > viewConfiguration.touchSlop) isMoved = true
                            if (isMoved) motion.drag(step.x.toDouble(), step.y.toDouble())
                        }
                        if (isMoved) event.changes.forEach { it.consume() }
                    }
                }
            },
    ) {
        // Read, so that each step of the movement draws anew.
        frame
        motion.fit(free())
        motion.aim()
        with(picture) { draw(land, lights, chosen, over, here, phase, still, measurer, free()) }
    }
}

internal class Light(val place: Place, val name: String, val at: Space)

/** The land as points: 16-bit numbers, latitude and longitude in hundredths of a degree. */
private fun land(context: Context): List<Space> {
    val numbers = ByteBuffer.wrap(context.assets.open("land.bin").use { it.readBytes() }).order(ByteOrder.LITTLE_ENDIAN).asShortBuffer()
    return List(numbers.remaining() / 2) { Point(numbers[2 * it] / 100.0, numbers[2 * it + 1] / 100.0).onEarth() }
}

/** Draws what [Motion] says. Every shade is made once for a circle of the size 1, and then only moved and stretched. */
private class GlobePicture(private val motion: Motion) {
    private val one = Size(2f, 2f)
    private val corner = Offset(-1f, -1f)
    private val ground = Brush.radialGradient(listOf(Look.earthNear, Look.earthFar), center = Offset(-0.35f, -0.45f), radius = 1.7f)
    private val halo = Brush.radialGradient(listOf(Look.lamp, Look.lamp.copy(alpha = 0f)), center = Offset.Zero, radius = 1f)
    private val sparkle = Brush.radialGradient(listOf(Look.spark.copy(alpha = 0.8f), Look.spark.copy(alpha = 0f)), center = Offset.Zero, radius = 1f)
    private var airOf = -1
    private var air = ground
    private var rim = ground

    // Dots of one shade and nearly one size go to the screen in one call.
    private val dots = Array(SHADES * SIZES) { FloatArray(256) }
    private val many = IntArray(SHADES * SIZES)
    private val paints = List(SHADES) { i ->
        Paint(Paint.ANTI_ALIAS_FLAG).apply {
            color = Look.ice.copy(alpha = 0.12f + 0.105f * i).toArgb()
            strokeCap = Paint.Cap.ROUND
            style = Paint.Style.STROKE
        }
    }
    private var day = FloatArray(0)
    private var dayAt = 0L

    private var arcsOf: List<Point> = emptyList()
    private var arcs = Arcs(emptyList())
    private val line = Path()

    fun DrawScope.draw(
        land: List<Space>, lights: List<Light>, chosen: Place?, over: Place?, here: Point?, phase: Phase, still: Boolean, measurer: TextMeasurer, free: Free,
    ) {
        val radius = motion.radius.toFloat()
        val center = Offset(motion.centerX.toFloat(), motion.centerY.toFloat())
        glow()
        disc(center, radius * 1.45f, air)
        disc(center, radius, ground)
        land(land)
        withTransform({
            translate(center.x, center.y)
            scale(radius, radius, Offset.Zero)
        }) { drawOval(rim, corner, one, style = Stroke(1.dp.toPx() / radius)) }
        lights(lights, chosen, phase, still)
        if (motion.way > 0) journey(center, listOfNotNull(here, over?.point, chosen?.point), here != null && chosen?.point != null, phase == Phase.ON && !still)
        home(here)
        if (motion.near > 1.5) names(lights, chosen, measurer, free)
    }

    private fun DrawScope.disc(at: Offset, radius: Float, brush: Brush, alpha: Float = 1f) = withTransform({
        translate(at.x, at.y)
        scale(radius, radius, Offset.Zero)
    }) { drawOval(brush, corner, one, alpha) }

    /** The air and the rim change their colour while the VPN comes on, and then no more. */
    private fun glow() {
        val warmth = (motion.warmth * 64).toInt()
        if (warmth == airOf) return
        airOf = warmth
        val glow = Look.glow(warmth / 64.0)
        air = Brush.radialGradient(
            0f to glow.copy(alpha = 0.26f), 0.66f to glow.copy(alpha = 0.26f), 0.8f to glow.copy(alpha = 0.07f), 1f to glow.copy(alpha = 0f),
            center = Offset.Zero, radius = 1f,
        )
        rim = Brush.verticalGradient(listOf(glow.copy(alpha = 0.75f), glow.copy(alpha = 0.08f)), startY = -1f, endY = 1f)
    }

    /** The continents, brighter where it is day at this moment. */
    private fun DrawScope.land(land: List<Space>) {
        val time = System.currentTimeMillis()
        if (day.size != land.size || time - dayAt > 60_000) {
            val sun = sun(time / 1000.0)
            day = FloatArray(land.size) { (0.5 + 0.5 * min(1.0, max(0.0, land[it].dot(sun)) * 2.2)).toFloat() }
            dayAt = time
        }
        many.fill(0)
        val dot = max(1.4f * density, (motion.radius * 0.0215 / sqrt(max(1.0, motion.near))).toFloat())
        for (i in land.indices) {
            val p = land[i]
            val z = motion.z(p)
            if (z <= 0.02) continue
            val x = motion.x(p).toFloat()
            val y = motion.y(p).toFloat()
            if (x < -dot || y < -dot || x > size.width + dot || y > size.height + dot) continue
            val shade = ((0.2 + 0.8 * z) * day[i] * SHADES).toInt().coerceIn(0, SHADES - 1)
            val bucket = shade * SIZES + (z * SIZES).toInt().coerceIn(0, SIZES - 1)
            var list = dots[bucket]
            val n = many[bucket]
            if (n + 2 > list.size) {
                list = list.copyOf(list.size * 2)
                dots[bucket] = list
            }
            list[n] = x
            list[n + 1] = y
            many[bucket] = n + 2
        }
        val canvas = drawContext.canvas.nativeCanvas
        for (shade in 0 until SHADES) {
            for (step in 0 until SIZES) {
                val n = many[shade * SIZES + step]
                if (n == 0) continue
                paints[shade].strokeWidth = dot * (0.45f + 0.55f * (step + 0.5f) / SIZES)
                canvas.drawPoints(dots[shade * SIZES + step], 0, n, paints[shade])
            }
        }
    }

    private fun DrawScope.lights(lights: List<Light>, chosen: Place?, phase: Phase, still: Boolean) {
        lights.forEachIndexed { i, light ->
            val z = motion.z(light.at)
            if (z <= 0) return@forEachIndexed
            val isChosen = light.place == chosen
            val breath = if (still) 0.5 else 0.5 + 0.5 * sin(motion.now * 1.6 + i * 1.9)
            val edge = min(1.0, z * 3).toFloat()
            val at = Offset(motion.x(light.at).toFloat(), motion.y(light.at).toFloat())
            disc(at, (if (isChosen) 24 + 8 * breath else 8 + 3 * breath).toFloat() * density, halo, (if (isChosen) 0.6f else 0.42f) * edge)
            drawCircle(if (isChosen) Look.spark else Look.lampLight, (if (isChosen) 5f else 2.6f) * density, at, edge)
            if (isChosen && !still && (phase == Phase.CONNECTING || phase == Phase.MOVING)) {
                val wave = ((motion.now * 0.9) % 1).toFloat()
                drawCircle(Look.lamp, (6 + 34 * wave) * density, at, (1 - wave) * edge, Stroke(1.5f * density))
            }
        }
    }

    private fun DrawScope.home(here: Point?) {
        val p = here?.onEarth() ?: return
        val z = motion.z(p)
        if (z <= 0) return
        val at = Offset(motion.x(p).toFloat(), motion.y(p).toFloat())
        val edge = min(1.0, z * 3).toFloat()
        drawCircle(Look.spark, 5 * density, at, edge, Stroke(1.5f * density))
        drawCircle(Look.spark, 2 * density, at, edge)
    }

    /** The way from the phone to the place, above the ground, with a spark for what is under way. */
    private fun DrawScope.journey(center: Offset, stops: List<Point>, isWhole: Boolean, isLively: Boolean) {
        if (!isWhole) return
        if (stops != arcsOf) {
            arcsOf = stops
            arcs = Arcs(stops)
        }
        if (arcs.isEmpty) return
        fun isSeen(z: Double, at: Offset) = z > 0 || hypot(at.x - center.x, at.y - center.y) > motion.radius
        fun on(p: Space) = Offset(motion.x(p).toFloat(), motion.y(p).toFloat())
        line.rewind()
        var isDown = false
        for (i in 0..(STEPS * motion.way).toInt()) {
            val p = arcs.at(i.toDouble() / STEPS)
            val at = on(p)
            val isSeen = isSeen(motion.z(p), at)
            if (isSeen && isDown) line.lineTo(at.x, at.y) else if (isSeen) line.moveTo(at.x, at.y)
            isDown = isSeen
        }
        drawPath(line, Look.lamp, alpha = 0.22f, style = Stroke(7 * density, cap = StrokeCap.Round, join = StrokeJoin.Round))
        val shade = Brush.linearGradient(listOf(Look.spark.copy(alpha = 0.75f), Look.lamp), on(arcs.at(0.0)), on(arcs.at(1.0)))
        drawPath(line, shade, style = Stroke(2 * density, cap = StrokeCap.Round, join = StrokeJoin.Round))
        if (!isLively || motion.way < 1) return
        for (i in 0 until 4) {
            val t = (motion.sparks + i / 4.0) % 1
            val p = arcs.at(if (i % 2 == 1) 1 - t else t)
            val at = on(p)
            if (!isSeen(motion.z(p), at)) continue
            disc(at, 7 * density, sparkle)
            drawCircle(Look.spark, 1.8f * density, at)
        }
    }

    /** Close up, every light says which place it is. */
    private fun DrawScope.names(lights: List<Light>, chosen: Place?, measurer: TextMeasurer, free: Free) {
        val shown = min(1.0, (motion.near - 1.5) * 2).toFloat()
        val taken = ArrayList<Rect>()
        for (light in lights.sortedByDescending { it.place == chosen }) {
            val x = motion.x(light.at).toFloat()
            val y = motion.y(light.at).toFloat()
            if (motion.z(light.at) <= 0.2 || y !in free.top..free.bottom || x !in 0f..size.width) continue
            val weight = if (light.place == chosen) FontWeight.SemiBold else FontWeight.Medium
            val text = measurer.measure(light.name, TextStyle(fontSize = 13.sp, fontWeight = weight), maxLines = 1)
            val beside = Rect(Offset(x + 9 * density, y - text.size.height / 2f), Size(text.size.width.toFloat(), text.size.height.toFloat()))
            val box = listOf(beside, beside.translate(-beside.width - 18 * density, 0f)).firstOrNull { box -> taken.none(box::overlaps) } ?: continue
            taken += box
            drawText(text, Look.ink, box.topLeft, shown)
        }
    }

    private companion object {
        const val SHADES = 6
        const val SIZES = 5
        const val STEPS = 72
    }
}
