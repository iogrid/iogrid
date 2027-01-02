package io.iogrid.vpn.core

import java.util.Locale
import kotlin.math.PI
import kotlin.math.acos
import kotlin.math.cos
import kotlin.math.sin

/** A point on the earth, in degrees. */
data class Point(val latitude: Double, val longitude: Double) {
    /** The way over the ground, in kilometres. */
    fun distance(to: Point): Double {
        val a = latitude * PI / 180
        val b = to.latitude * PI / 180
        val turn = (to.longitude - longitude) * PI / 180
        return 6371 * acos((sin(a) * sin(b) + cos(a) * cos(b) * cos(turn)).coerceIn(-1.0, 1.0))
    }
}

/** A place where one can go out. Our server names it by two letters of the country and the city: "ch-zurich". */
data class Place(val id: String) {
    private val known = KNOWN[id]

    /** Two letters, ISO 3166. */
    val country: String = known?.country ?: id.substringBefore('-').uppercase(Locale.ROOT).takeIf(::isCountry).orEmpty()

    /** In English, as our server writes it. */
    val city: String = known?.city ?: id.substringAfter('-', "").split('-').filter { it.isNotEmpty() }
        .joinToString(" ") { it.replaceFirstChar { c -> c.titlecase(Locale.ROOT) } }

    /** Unknown for a place that is younger than this app: it stands in the list, and not on the globe. */
    val point: Point? = known?.point

    val countryName: String get() = countryName(country)

    val name: String get() = city.ifEmpty { countryName }

    val flag: String get() = flag(country)

    /** One of the large crossings of the internet. The app suggests only these by itself. */
    val isHub: Boolean get() = id in HUBS

    private class Known(val city: String, val country: String, latitude: Double, longitude: Double) {
        val point = Point(latitude, longitude)
    }

    companion object {
        private val SPELLING = Regex("[a-z]{2}(-[a-z0-9]+)*")

        /** null: no place that the app understands. Whoever runs a computer writes its place himself. */
        fun of(id: String): Place? = if (id.length <= 60 && SPELLING.matches(id)) Place(id) else null

        /** Android knows no name for anything else, and says so with an error. A website says "T1" of the network Tor. */
        private fun isCountry(code: String) = code.length == 2 && code.all { it in 'A'..'Z' }

        fun countryName(country: String): String =
            if (isCountry(country)) Locale.Builder().setRegion(country).build().getDisplayCountry(Locale.getDefault()) else country

        fun flag(country: String): String =
            if (isCountry(country)) country.map { String(Character.toChars(127_397 + it.code)) }.joinToString("") else "\uD83C\uDF10"

        /**
         * Where to go in on the way to a place: at large crossings near the phone, in another country than the place. Six,
         * because the tunnel may have to do with them for a day; those that nobody has seen lately come last.
         */
        fun entries(among: List<Place>, goal: Place, here: Point?): List<Place> {
            val start = here ?: goal.point ?: return emptyList()
            val there = among.mapTo(HashSet()) { it.id }
            fun way(place: Place) = (place.point?.distance(start) ?: 1e9) + if (place.id in there) 0.0 else 100_000.0
            return HUBS.map(::Place).filter { it.country != goal.country }.sortedBy(::way).take(6)
        }

        val HUBS = setOf(
            "de-frankfurt", "gb-london", "fr-paris", "it-milan", "se-stockholm", "us-virginia", "us-california", "sg-singapore",
            "jp-tokyo", "au-sydney", "br-sao-paulo", "za-cape-town",
        )

        val isKnown: (String) -> Boolean = { it in KNOWN }

        private val KNOWN = mapOf(
            "ae-dubai" to Known("Dubai", "AE", 25.2, 55.3),
            "au-melbourne" to Known("Melbourne", "AU", -37.8, 145.0),
            "au-sydney" to Known("Sydney", "AU", -33.9, 151.2),
            "bh-manama" to Known("Manama", "BH", 26.2, 50.6),
            "br-sao-paulo" to Known("São Paulo", "BR", -23.6, -46.6),
            "ca-calgary" to Known("Calgary", "CA", 51.0, -114.1),
            "ca-montreal" to Known("Montréal", "CA", 45.5, -73.6),
            "ch-zurich" to Known("Zurich", "CH", 47.4, 8.5),
            "cl-santiago" to Known("Santiago", "CL", -33.4, -70.7),
            "de-frankfurt" to Known("Frankfurt", "DE", 50.1, 8.7),
            "es-zaragoza" to Known("Zaragoza", "ES", 41.6, -0.9),
            "fr-paris" to Known("Paris", "FR", 48.9, 2.4),
            "gb-london" to Known("London", "GB", 51.5, -0.1),
            "hk-hong-kong" to Known("Hong Kong", "HK", 22.3, 114.2),
            "id-jakarta" to Known("Jakarta", "ID", -6.2, 106.8),
            "ie-dublin" to Known("Dublin", "IE", 53.3, -6.3),
            "il-tel-aviv" to Known("Tel Aviv", "IL", 32.1, 34.8),
            "in-hyderabad" to Known("Hyderabad", "IN", 17.4, 78.5),
            "in-mumbai" to Known("Mumbai", "IN", 19.1, 72.9),
            "it-milan" to Known("Milan", "IT", 45.5, 9.2),
            "jp-osaka" to Known("Osaka", "JP", 34.7, 135.5),
            "jp-tokyo" to Known("Tokyo", "JP", 35.7, 139.7),
            "kr-seoul" to Known("Seoul", "KR", 37.6, 127.0),
            "mx-queretaro" to Known("Querétaro", "MX", 20.6, -100.4),
            "my-kuala-lumpur" to Known("Kuala Lumpur", "MY", 3.1, 101.7),
            "nz-auckland" to Known("Auckland", "NZ", -36.8, 174.8),
            "se-stockholm" to Known("Stockholm", "SE", 59.3, 18.1),
            "sg-singapore" to Known("Singapore", "SG", 1.35, 103.8),
            "th-bangkok" to Known("Bangkok", "TH", 13.8, 100.5),
            "tw-taipei" to Known("Taipei", "TW", 25.0, 121.6),
            "us-california" to Known("California", "US", 37.4, -121.9),
            "us-ohio" to Known("Ohio", "US", 40.0, -83.0),
            "us-oregon" to Known("Oregon", "US", 45.8, -119.7),
            "us-virginia" to Known("Virginia", "US", 39.0, -77.5),
            "za-cape-town" to Known("Cape Town", "ZA", -33.9, 18.4),
        )
    }
}

/** What the computers of a place are, as our server has measured it. A place of which it does not know has none. */
enum class Kind {
    HOME,
    DATACENTER,
    BOTH;

    companion object {
        fun of(isHome: Boolean, isDatacenter: Boolean): Kind? = if (isHome && isDatacenter) BOTH else if (isHome) HOME else if (isDatacenter) DATACENTER else null
    }
}

/** Homes and data centers: only then does it matter to anybody which is which. */
fun Collection<Kind>.hasBoth(): Boolean = any { it != Kind.DATACENTER } && any { it != Kind.HOME }

/** What must not get through, besides the VPN itself. It is done by the name server that the tunnel asks. */
enum class Shield(val servers: List<String>) {
    OFF(listOf("1.1.1.1", "1.0.0.1")),
    ADS(listOf("94.140.14.14", "94.140.15.15")),
    THREATS(listOf("9.9.9.9", "149.112.112.112")),
    FAMILY(listOf("94.140.14.15", "94.140.15.16")),
}

/** The cities of the time zones, as the tz database has them: a line holds the zone, its point and its country. */
class Zones(text: String) {
    private class City(val zone: String, val country: String, val point: Point)

    private val cities = text.lineSequence().mapNotNull { line ->
        val parts = line.trim().split(' ')
        val latitude = parts.getOrNull(1)?.toDoubleOrNull()
        val longitude = parts.getOrNull(2)?.toDoubleOrNull()
        if (parts.size < 4 || latitude == null || longitude == null) null else City(parts[0], parts[3], Point(latitude, longitude))
    }.toList()

    /** Roughly where the phone is: the city that its clock is set to, or the first one of its country. The app never asks for the location. */
    fun here(zone: String, country: String): Point? =
        (cities.lastOrNull { it.zone == zone } ?: cities.firstOrNull { it.country == country })?.point
}

/** The nearest of the large crossings. It is the suggestion for somebody who has not chosen. */
fun List<Place>.suggested(here: Point?, besides: Place? = null): Place? {
    val places = filter { it != besides }
    if (here == null) return places.firstOrNull { it.isHub } ?: places.firstOrNull()
    val near = places.sortedBy { it.point?.distance(here) ?: 1e9 }
    return near.firstOrNull { it.isHub } ?: near.firstOrNull()
}

/** The places of a search: city, country, or the two letters of the country. */
fun List<Place>.search(text: String, name: (Place) -> String = Place::name): List<Place> {
    val words = plain(text.trim())
    if (words.isEmpty()) return this
    return filter { place ->
        plain(name(place)).contains(words) || plain(place.city).contains(words) || plain(place.countryName).contains(words) ||
            place.country.equals(words, ignoreCase = true)
    }
}

/** Without accents and capitals, so that "sao" finds São Paulo. */
private fun plain(text: String) =
    java.text.Normalizer.normalize(text, java.text.Normalizer.Form.NFD).replace(Regex("\\p{M}+"), "").lowercase(Locale.ROOT)
