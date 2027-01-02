package io.iogrid.vpn.tunnel

import android.content.Context
import android.content.SharedPreferences
import androidx.core.content.edit
import io.iogrid.vpn.core.Kind
import io.iogrid.vpn.core.Order
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Point
import io.iogrid.vpn.core.Shield
import io.iogrid.vpn.core.Zones
import io.iogrid.vpn.core.suggested
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import java.util.Locale
import java.util.TimeZone

/** What somebody has chosen. */
data class Chosen(
    val place: String? = null,
    val shield: Shield = Shield.OFF,
    /** Through two countries. */
    val isDouble: Boolean = false,
    val isDisguised: Boolean = false,
    val favourites: Set<String> = emptySet(),
    /** The last ones first. */
    val recent: List<String> = emptyList(),
    val hasBegun: Boolean = false,
)

/** Keeps it, together with the list of places. */
class Choices internal constructor(private val appContext: Context) {
    private val kept: SharedPreferences = appContext.getSharedPreferences("choices", Context.MODE_PRIVATE)
    private val told = MutableStateFlow(
        Chosen(
            place = kept.getString("place", null),
            shield = Shield.entries.firstOrNull { it.name == kept.getString("shield", null) } ?: Shield.OFF,
            isDouble = kept.getBoolean("double", false),
            isDisguised = kept.getBoolean("disguised", false),
            favourites = kept.getStringSet("favourites", null)?.toSet().orEmpty(),
            recent = list("recent"),
            hasBegun = kept.getBoolean("begun", false),
        ),
    )
    val chosen: StateFlow<Chosen> = told

    private val toldPlaces = MutableStateFlow(list("places").mapNotNull(Place::of))

    /** Every place where a computer is on. At first the list of the last time. */
    val places: StateFlow<List<Place>> = toldPlaces

    private val toldKinds = MutableStateFlow(
        list("kinds").mapNotNull { line -> Kind.entries.firstOrNull { it.name == line.substringAfter(' ') }?.let { Place(line.substringBefore(' ')) to it } }.toMap(),
    )

    /** What the computers are, where our server knows it. */
    val kinds: StateFlow<Map<Place, Kind>> = toldKinds

    /** Roughly where the phone is. */
    val here: Point? by lazy {
        val text = appContext.assets.open("zones.txt").bufferedReader().use { it.readText() }
        Zones(text).here(TimeZone.getDefault().id, Locale.getDefault().country)
    }

    /** The VPN is to be on, also after Android has ended the app to get room. */
    var isWanted: Boolean
        get() = kept.getBoolean("wanted", false)
        set(value) = kept.edit { putBoolean("wanted", value) }

    var isAskedForNotices: Boolean
        get() = kept.getBoolean("notices", false)
        set(value) = kept.edit { putBoolean("notices", value) }

    fun change(how: (Chosen) -> Chosen) {
        told.update(how)
        val now = told.value
        kept.edit {
            putString("place", now.place)
            putString("shield", now.shield.name)
            putBoolean("double", now.isDouble)
            putBoolean("disguised", now.isDisguised)
            putStringSet("favourites", now.favourites)
            putString("recent", now.recent.joinToString("\n"))
            putBoolean("begun", now.hasBegun)
        }
    }

    fun went(to: Place) = change { it.copy(place = to.id, recent = (listOf(to.id) + it.recent.filter { one -> one != to.id }).take(5)) }

    fun found(all: Map<Place, Kind?>) {
        toldPlaces.value = all.keys.sortedWith(compareBy({ it.countryName }, { it.name }))
        toldKinds.value = all.mapNotNull { (place, kind) -> kind?.let { place to it } }.toMap()
        kept.edit {
            putString("places", toldPlaces.value.joinToString("\n") { it.id })
            putString("kinds", toldKinds.value.entries.joinToString("\n") { (place, kind) -> "${place.id} ${kind.name}" })
        }
    }

    /** Where the switch leads: the last choice, or a large crossing near the phone. */
    val goal: Place get() = goal(told.value.place, places.value)

    fun goal(chosen: String?, among: List<Place>): Place =
        chosen?.let(::Place) ?: among.suggested(here) ?: Place.HUBS.map(::Place).suggested(here)!!

    /** What the tunnel is to do now. Call it where waiting is allowed. */
    fun order(): Order {
        val me = Identity.mine(appContext)
        val now = told.value
        val goal = goal
        return Order(
            place = goal.id, shield = now.shield, account = me.number, customer = me.customer, keys = if (now.isDouble) me.exit else me.alone,
            entry = if (now.isDouble) Order.Entry(Place.entries(places.value, goal, here).map { it.id }, me.entry) else null,
            isDisguised = now.isDisguised,
        )
    }

    private fun list(name: String) = kept.getString(name, null)?.split('\n')?.filter { it.isNotEmpty() }.orEmpty()

    companion object {
        @Volatile private var one: Choices? = null
        fun of(context: Context): Choices = one ?: synchronized(this) { one ?: Choices(context.applicationContext).also { one = it } }
    }
}
