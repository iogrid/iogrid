package io.iogrid.vpn.ui

import androidx.annotation.DrawableRes
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextFieldDefaults
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.ripple
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.dropShadow
import androidx.compose.ui.draw.scale
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.lerp
import androidx.compose.ui.graphics.shadow.Shadow
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.DpOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

/**
 * The colours of the iPhone app ("Deep ocean", mobile/iphone/Common/Theme.swift). night: the ground; dusk: light on the ground; sun:
 * what one taps; lamp: the lights of the places and the way to them, warm as those of a town; ice: the land.
 */
object Look {
    val night = Color(0xFF050A1C)
    val dusk = Color(0xFF14357F)
    val sun = Color(0xFF38B6FF)
    val sunLight = Color(0xFFA9E2FF)
    val onSun = Color(0xFF04102B)
    val ice = Color(0xFF6C8FDC)
    val ink = Color(0xFFEEF3FF)
    val soft = Color(0xFFA8B6D4)
    val trouble = Color(0xFFFFA396)
    val lamp = Color(0xFFF3A52A)
    val lampLight = Color(0xFFFFCF7B)
    val spark = Color.White
    val veil = Color.White
    val earthNear = Color(0xFF10265A)
    val earthFar = Color(0xFF060E24)

    // The grounds of texts: a plate and a bead let the globe shine through, a sheet does not.
    val plate = Color(0xD9131E3D)
    val bead = Color(0xB3131E3D)
    val sheet = Color(0xFF0B1430)

    /** From ice (0) to sun (1). */
    fun glow(t: Double): Color = lerp(ice, sun, t.toFloat())
}

/** There is one look, a dark one, because the globe is the earth at night. */
@Composable
fun Theme(content: @Composable () -> Unit) {
    val colors = darkColorScheme(
        primary = Look.sun, onPrimary = Look.onSun, secondary = Look.ice, background = Look.night, onBackground = Look.ink, surface = Look.night,
        onSurface = Look.ink, onSurfaceVariant = Look.soft, surfaceContainerLow = Look.night, surfaceContainerHighest = Color(0xFF1C2644),
        surfaceContainerHigh = Color(0xFF141D38), error = Look.trouble, outline = Look.soft, outlineVariant = Look.veil.copy(alpha = 0.14f),
    )
    // The letters as the typeface sets them: Material would space them wider.
    val letters = Typography(
        bodyLarge = TextStyle(fontSize = 16.sp), bodyMedium = TextStyle(fontSize = 14.sp), bodySmall = TextStyle(fontSize = 12.sp),
        labelLarge = TextStyle(fontSize = 14.sp, fontWeight = FontWeight.Medium),
    )
    MaterialTheme(colorScheme = colors, typography = letters) {
        CompositionLocalProvider(LocalContentColor provides Look.ink, content = content)
    }
}

/** A plate above the globe. What lies under it still shines through a little. */
fun Modifier.plate(radius: Dp = 32.dp): Modifier {
    val shape = RoundedCornerShape(radius)
    return dropShadow(shape, Shadow(radius = 24.dp, color = Look.night.copy(alpha = 0.5f), offset = DpOffset(0.dp, 8.dp))).clip(shape)
        .background(Look.plate).border(1.dp, Look.veil.copy(alpha = 0.1f), shape)
}

@Composable
fun Bead(onClick: () -> Unit, modifier: Modifier = Modifier, tint: Color? = null, label: String? = null, content: @Composable () -> Unit) {
    Box(
        modifier.clip(CircleShape).background(tint ?: Look.bead).border(1.dp, Look.veil.copy(alpha = 0.1f), CircleShape)
            .clickable(onClickLabel = label, role = Role.Button, onClick = onClick).heightIn(min = 48.dp),
        contentAlignment = Alignment.Center,
    ) { content() }
}

@Composable
fun Sign(@DrawableRes id: Int, color: Color = Look.sun, size: Dp = 22.dp, says: String? = null) {
    Icon(painterResource(id), contentDescription = says, modifier = Modifier.size(size), tint = color)
}

@Composable
fun fieldColors() = TextFieldDefaults.colors(
    focusedContainerColor = Look.veil.copy(alpha = 0.1f), unfocusedContainerColor = Look.veil.copy(alpha = 0.08f),
    focusedIndicatorColor = Color.Transparent, unfocusedIndicatorColor = Color.Transparent,
)

/** The one button that decides. */
@Composable
fun MainButton(text: String, modifier: Modifier = Modifier, isQuiet: Boolean = false, isReady: Boolean = true, onClick: () -> Unit) {
    val touch = remember { MutableInteractionSource() }
    val isPressed by touch.collectIsPressedAsState()
    val scale by animateFloatAsState(if (isPressed) 0.97f else 1f, label = "pressed")
    val quiet = Look.veil.copy(alpha = 0.1f)
    Box(
        modifier.fillMaxWidth().scale(scale)
            .then(if (isQuiet) Modifier else Modifier.dropShadow(CircleShape, Shadow(radius = 18.dp, color = Look.sun.copy(alpha = 0.35f), offset = DpOffset(0.dp, 6.dp))))
            .clip(CircleShape).background(if (isQuiet) Brush.verticalGradient(listOf(quiet, quiet)) else Brush.verticalGradient(listOf(Look.sunLight, Look.sun)))
            .then(if (isQuiet) Modifier.border(1.dp, Look.veil.copy(alpha = 0.14f), CircleShape) else Modifier)
            .clickable(touch, ripple(), enabled = isReady, role = Role.Button, onClick = onClick).heightIn(min = 60.dp).padding(horizontal = 24.dp, vertical = 12.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(text, color = if (isQuiet) Look.ink else Look.onSun, fontSize = 20.sp, fontWeight = FontWeight.SemiBold, textAlign = TextAlign.Center)
    }
}
