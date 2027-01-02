package io.iogrid.vpn.ui

import android.content.Context
import android.icu.text.DateFormat
import android.icu.text.MeasureFormat
import android.icu.text.NumberFormat
import android.icu.util.LocaleData
import android.icu.util.Measure
import android.icu.util.MeasureUnit
import android.icu.util.ULocale
import androidx.annotation.StringRes
import io.iogrid.vpn.R
import io.iogrid.vpn.core.Kind
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.core.Refusal
import io.iogrid.vpn.core.Standing
import java.util.Date
import kotlin.math.roundToInt

/** The name of a place in the language of the phone. One that is younger than this app is called as our server calls it. */
fun Place.title(context: Context): String = CITIES[id]?.let(context::getString) ?: name

private val CITIES = mapOf(
    "nz-auckland" to R.string.city_auckland, "th-bangkok" to R.string.city_bangkok, "ca-calgary" to R.string.city_calgary,
    "us-california" to R.string.city_california, "za-cape-town" to R.string.city_cape_town, "ae-dubai" to R.string.city_dubai,
    "ie-dublin" to R.string.city_dublin, "de-frankfurt" to R.string.city_frankfurt, "hk-hong-kong" to R.string.city_hong_kong,
    "in-hyderabad" to R.string.city_hyderabad, "id-jakarta" to R.string.city_jakarta, "my-kuala-lumpur" to R.string.city_kuala_lumpur,
    "gb-london" to R.string.city_london, "bh-manama" to R.string.city_manama, "au-melbourne" to R.string.city_melbourne,
    "it-milan" to R.string.city_milan, "ca-montreal" to R.string.city_montreal, "in-mumbai" to R.string.city_mumbai,
    "us-ohio" to R.string.city_ohio, "us-oregon" to R.string.city_oregon, "jp-osaka" to R.string.city_osaka, "fr-paris" to R.string.city_paris,
    "mx-queretaro" to R.string.city_queretaro, "cl-santiago" to R.string.city_santiago, "kr-seoul" to R.string.city_seoul,
    "sg-singapore" to R.string.city_singapore, "se-stockholm" to R.string.city_stockholm, "au-sydney" to R.string.city_sydney,
    "br-sao-paulo" to R.string.city_sao_paulo, "tw-taipei" to R.string.city_taipei, "il-tel-aviv" to R.string.city_tel_aviv,
    "jp-tokyo" to R.string.city_tokyo, "us-virginia" to R.string.city_virginia, "es-zaragoza" to R.string.city_zaragoza, "ch-zurich" to R.string.city_zurich,
)

val Kind.word: Int
    @StringRes get() = when (this) {
        Kind.HOME -> R.string.kind_home
        Kind.DATACENTER -> R.string.kind_datacenter
        Kind.BOTH -> R.string.kind_both
    }

/** What stands under the title of the page. */
val Standing.line: Int
    @StringRes get() = when (this) {
        Standing.OFF -> R.string.tap_a_light
        Standing.BEGINNING -> R.string.one_moment
        Standing.CLOSED -> R.string.nothing_leaves
        Standing.HELD -> R.string.until_disconnect
        Standing.OFFLINE -> R.string.goes_on
        Standing.OPEN -> R.string.not_protected
        Standing.MOVING -> R.string.stay_protected
        Standing.CHANGING -> R.string.open_for_a_moment
        Standing.CHECKING -> R.string.checking
        Standing.PROTECTED -> R.string.protected_
        Standing.SILENT -> R.string.silent
        Standing.FAILED -> R.string.check_failed
    }

/** The same where nothing stands above it: in the notification and in the tile. */
val Standing.brief: Int
    @StringRes get() = when (this) {
        Standing.CLOSED -> R.string.looking_for_another_way
        Standing.HELD -> R.string.on_hold
        Standing.OFFLINE -> R.string.offline
        else -> line
    }

/** Nobody "cancels" what has been on and is to come back. */
val Standing.button: Int
    @StringRes get() = when (this) {
        Standing.OFF -> R.string.connect
        Standing.BEGINNING -> R.string.cancel
        else -> R.string.disconnect
    }

val Problem.title: Int
    @StringRes get() = when (this) {
        Problem.NOBODY_THERE -> R.string.nobody_there
        Problem.SHARE_USED -> R.string.share_used
        Problem.NO_ANSWER -> R.string.no_answer
        Problem.OFFLINE -> R.string.offline
        Problem.SERVICE_DOWN -> R.string.service_down
        Problem.NOT_ALLOWED -> R.string.not_allowed
        Problem.BROKEN -> R.string.broken
        Problem.SILENT -> R.string.silent
        Problem.NO_ENTRY -> R.string.no_entry
        Problem.STOPPED -> R.string.stopped
        Problem.MANY_NEW -> R.string.many_new
        Problem.NETWORK_STOPPED -> R.string.network_stopped
        Problem.NO_KEY -> R.string.no_key
        Problem.TAKEN -> R.string.taken
    }

val Problem.advice: Int
    @StringRes get() = when (this) {
        Problem.NOBODY_THERE -> R.string.nobody_there_advice
        Problem.SHARE_USED -> R.string.share_used_advice
        Problem.NO_ANSWER -> R.string.no_answer_advice
        Problem.OFFLINE -> R.string.offline_advice
        Problem.SERVICE_DOWN -> R.string.service_down_advice
        Problem.NOT_ALLOWED -> R.string.not_allowed_advice
        Problem.BROKEN -> R.string.broken_advice
        Problem.SILENT -> R.string.silent_advice
        Problem.NO_ENTRY -> R.string.no_entry_advice
        Problem.STOPPED -> R.string.stopped_advice
        Problem.MANY_NEW -> R.string.many_new_advice
        Problem.NETWORK_STOPPED -> R.string.network_stopped_advice
        Problem.NO_KEY -> R.string.no_key_advice
        Problem.TAKEN -> R.string.taken_advice
    }

val Refusal.Why.words: Int
    @StringRes get() = when (this) {
        Refusal.Why.UNKNOWN -> R.string.month_unknown
        Refusal.Why.FULL -> R.string.month_full
        Refusal.Why.WORN_OUT -> R.string.month_worn_out
        Refusal.Why.TAKEN_OFF -> R.string.taken_off
    }

private fun digits(most: Int) = NumberFormat.getInstance().apply {
    maximumFractionDigits = most
    minimumFractionDigits = 0
}

/** How fast, as people say it. */
fun speedText(bytes: Double): String {
    val bits = bytes * 8
    return if (bits < 1_000_000) "${digits(0).format(bits / 1000)} kbit/s" else "${digits(if (bits < 100_000_000) 1 else 0).format(bits / 1_000_000)} Mbit/s"
}

/** The free share is 2 GB of 1024 MB each, so everything is counted that way. */
fun sizeText(bytes: Long): String {
    val (value, unit) = when {
        bytes < 1L shl 10 -> bytes.toDouble() to MeasureUnit.BYTE
        bytes < 1L shl 20 -> bytes / 1024.0 to MeasureUnit.KILOBYTE
        bytes < 1L shl 30 -> bytes / 1_048_576.0 to MeasureUnit.MEGABYTE
        else -> bytes / 1_073_741_824.0 to MeasureUnit.GIGABYTE
    }
    return measure(value, unit, if (unit == MeasureUnit.GIGABYTE) 2 else if (unit == MeasureUnit.MEGABYTE && value < 100) 1 else 0)
}

/** In miles where roads have them. */
fun wayText(kilometres: Double): String {
    val system = LocaleData.getMeasurementSystem(ULocale.getDefault())
    val isMiles = system == LocaleData.MeasurementSystem.US || system == LocaleData.MeasurementSystem.UK
    val value = if (isMiles) kilometres / 1.609344 else kilometres
    return measure((value / 10).roundToInt() * 10.0, if (isMiles) MeasureUnit.MILE else MeasureUnit.KILOMETER, 0)
}

fun delayText(milliseconds: Int): String = measure(milliseconds.toDouble(), MeasureUnit.MILLISECOND, 0)

private fun measure(value: Double, unit: MeasureUnit, most: Int): String =
    MeasureFormat.getInstance(ULocale.getDefault(), MeasureFormat.FormatWidth.SHORT, digits(most)).format(Measure(value, unit))

fun timeText(at: Long): String = DateFormat.getTimeInstance(DateFormat.SHORT).format(Date(at))

fun dayText(at: Long): String = DateFormat.getDateInstance(DateFormat.LONG).format(Date(at))
