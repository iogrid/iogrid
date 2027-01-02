package io.iogrid.vpn.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyItemScope
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.IconButton
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.ModalBottomSheetProperties
import androidx.compose.material3.Text
import androidx.compose.material3.TextField
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.SecureFlagPolicy
import io.iogrid.vpn.R
import io.iogrid.vpn.core.Kind
import io.iogrid.vpn.core.Phase
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Report
import io.iogrid.vpn.core.hasBoth
import io.iogrid.vpn.core.search
import io.iogrid.vpn.core.suggested
import io.iogrid.vpn.tunnel.Choices
import io.iogrid.vpn.tunnel.Chosen

/** A page that comes up from below. "Back", a tap beside it and a pull downwards close it. */
@OptIn(ExperimentalMaterial3Api::class)
/** [isSecret]: in no picture of the screen, and not in that of the open apps. */
@Composable
fun Page(title: String, close: () -> Unit, isSecret: Boolean = false, content: @Composable ColumnScope.() -> Unit) {
    ModalBottomSheet(
        close, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true), containerColor = Look.sheet, contentColor = Look.ink,
        properties = ModalBottomSheetProperties(securePolicy = if (isSecret) SecureFlagPolicy.SecureOn else SecureFlagPolicy.Inherit),
    ) {
        Row(Modifier.fillMaxWidth().padding(start = 24.dp, end = 12.dp), verticalAlignment = Alignment.CenterVertically) {
            Text(title, Modifier.weight(1f).semantics { heading() }, fontSize = 24.sp, fontWeight = FontWeight.Bold)
            IconButton(close) { Sign(R.drawable.ic_close, Look.soft, says = stringResource(R.string.close)) }
        }
        content()
    }
}

/** Every place, to go there with one tap. */
@Composable
fun PlacesPage(choices: Choices, places: List<Place>, kinds: Map<Place, Kind>, chosen: Chosen, report: Report, isLate: Boolean, close: () -> Unit, pick: (Place) -> Unit) {
    val context = LocalContext.current
    var search by rememberSaveable { mutableStateOf("") }
    var isByWay by rememberSaveable { mutableStateOf(false) }
    fun way(place: Place) = choices.here?.let { place.point?.distance(it) }
    val there = remember(places) { places.associateBy { it.id } }
    val found = remember(places, search, isByWay) { places.search(search) { it.title(context) }.let { all -> if (isByWay) all.sortedBy { way(it) ?: 1e9 } else all } }
    val row: @Composable LazyItemScope.(Place, String?) -> Unit = { place, note ->
        PlaceLine(
            place, kinds[place], note, way(place), isStar = place.id in chosen.favourites, isHere = report.phase == Phase.ON && report.place == place.id, Modifier.animateItem(),
            star = { choices.change { it.copy(favourites = if (place.id in it.favourites) it.favourites - place.id else it.favourites + place.id) } },
        ) { pick(place) }
    }
    Page(stringResource(R.string.where_to), close) {
        TextField(
            search, { search = it }, Modifier.fillMaxWidth().padding(horizontal = 20.dp, vertical = 10.dp), singleLine = true, shape = CircleShape,
            placeholder = { Text(stringResource(R.string.city_or_country)) }, leadingIcon = { Sign(R.drawable.ic_search, Look.soft) },
            trailingIcon = { if (search.isNotEmpty()) IconButton({ search = "" }) { Sign(R.drawable.ic_close, Look.soft, 18.dp, stringResource(R.string.clear)) } },
            keyboardOptions = KeyboardOptions(KeyboardCapitalization.Words, autoCorrectEnabled = false, imeAction = ImeAction.Search),
            colors = fieldColors(),
        )
        LazyColumn(Modifier.fillMaxWidth().fillMaxHeight(0.94f).navigationBarsPadding(), contentPadding = PaddingValues(bottom = 24.dp)) {
            if (search.isBlank()) {
                if (kinds.values.hasBoth()) item("kinds") { Note(stringResource(R.string.who_needs_which)) }
                places.suggested(choices.here)?.let { near ->
                    item("suggested") { Head(R.string.suggested) }
                    item("suggested/${near.id}") { row(near, stringResource(R.string.nearest_hub)) }
                }
                val stars = chosen.favourites.mapNotNull(there::get).sortedBy { it.title(context) }
                if (stars.isNotEmpty()) {
                    item("favourites") { Head(R.string.favourites) }
                    items(stars, { "star/${it.id}" }) { row(it, null) }
                }
                val last = chosen.recent.filter { it !in chosen.favourites }.mapNotNull(there::get).take(3)
                if (last.isNotEmpty()) {
                    item("recent") { Head(R.string.recent) }
                    items(last, { "recent/${it.id}" }) { row(it, null) }
                }
            }
            item("all") {
                Row(Modifier.fillMaxWidth().padding(end = 12.dp), verticalAlignment = Alignment.Bottom) {
                    Head(if (search.isBlank()) pluralStringResource(R.plurals.all_places, places.size, places.size) else stringResource(R.string.found), Modifier.weight(1f))
                    Row(
                        Modifier.clickable(role = Role.Button) { isByWay = !isByWay }.heightIn(min = 48.dp).padding(horizontal = 12.dp),
                        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        Sign(R.drawable.ic_swap_vert, size = 18.dp)
                        Text(stringResource(if (isByWay) R.string.nearest_first else R.string.by_name), color = Look.sun, fontSize = 14.sp, fontWeight = FontWeight.SemiBold)
                    }
                }
            }
            items(found, { it.id }) { row(it, null) }
            if (found.isEmpty() && search.isNotBlank()) {
                item("none") { Text(stringResource(R.string.nothing_found), Modifier.fillMaxWidth().padding(32.dp), color = Look.soft, textAlign = TextAlign.Center) }
            }
            if (isLate) item("late") { Note(stringResource(R.string.old_list)) }
        }
    }
}

@Composable
private fun Head(text: Int) = Head(stringResource(text))

@Composable
fun Head(text: String, modifier: Modifier = Modifier) {
    Text(text, modifier.padding(start = 24.dp, end = 24.dp, top = 18.dp, bottom = 6.dp).semantics { heading() }, color = Look.soft, fontSize = 14.sp, fontWeight = FontWeight.SemiBold)
}

@Composable
fun Note(text: String) {
    Text(text, Modifier.padding(horizontal = 24.dp, vertical = 8.dp), color = Look.soft, fontSize = 13.sp, lineHeight = 18.sp)
}

@Composable
private fun PlaceLine(place: Place, kind: Kind?, note: String?, way: Double?, isStar: Boolean, isHere: Boolean, modifier: Modifier, star: () -> Unit, pick: () -> Unit) {
    val touch = LocalHapticFeedback.current
    Row(modifier.fillMaxWidth().clickable(onClickLabel = stringResource(R.string.go_there), role = Role.Button, onClick = pick).heightIn(min = 60.dp).padding(start = 24.dp, end = 10.dp), verticalAlignment = Alignment.CenterVertically) {
        Text(place.flag, fontSize = 28.sp)
        Column(Modifier.weight(1f).padding(horizontal = 14.dp)) {
            Text(place.title(LocalContext.current), fontSize = 17.sp, fontWeight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis)
            val below = listOfNotNull(note ?: place.countryName.takeIf { place.city.isNotEmpty() }, kind?.let { stringResource(it.word) }).joinToString(" · ")
            if (below.isNotEmpty()) Text(below, color = Look.soft, fontSize = 13.sp, maxLines = 2, overflow = TextOverflow.Ellipsis)
        }
        if (isHere) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                Sign(R.drawable.ic_lock, size = 15.dp)
                Text(stringResource(R.string.here), color = Look.sun, fontSize = 13.sp, fontWeight = FontWeight.SemiBold)
            }
        } else if (way != null) {
            Text(wayText(way), color = Look.soft, fontSize = 13.sp, style = TextStyle(fontFeatureSettings = "tnum"))
        }
        IconButton({
            touch.performHapticFeedback(if (isStar) HapticFeedbackType.ToggleOff else HapticFeedbackType.ToggleOn)
            star()
        }) {
            Sign(if (isStar) R.drawable.ic_star else R.drawable.ic_star_open, if (isStar) Look.sun else Look.soft, says = stringResource(if (isStar) R.string.remove_favourite else R.string.add_favourite))
        }
    }
}
