package io.iogrid.vpn.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Text
import androidx.compose.material3.TextField
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.autofill.ContentType
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.contentType
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.iogrid.vpn.R
import io.iogrid.vpn.tunnel.Account
import io.iogrid.vpn.tunnel.Step
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

private const val LENGTH = 6

/** The sign-in, where the switch stands afterwards. */
@Composable
fun SignInPart(account: Account, step: Step?) {
    Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(14.dp)) {
        when (step) {
            Step.Address -> AddressPart(account)
            is Step.Code -> CodePart(account, step.address)
            is Step.In, null -> Unit
        }
    }
}

@Composable
private fun AddressPart(account: Account) {
    val scope = rememberCoroutineScope()
    val isBusy by account.isBusy.collectAsStateWithLifecycle()
    var address by rememberSaveable { mutableStateOf("") }
    val isReady = address.isNotBlank() && !isBusy
    fun ask() {
        if (isReady) scope.launch { account.askForCode(address) }
    }
    TextField(
        address, { address = it }, Modifier.fillMaxWidth().semantics { contentType = ContentType.EmailAddress }, singleLine = true, shape = CircleShape,
        placeholder = { Text(stringResource(R.string.email)) }, colors = fieldColors(),
        keyboardOptions = KeyboardOptions(autoCorrectEnabled = false, keyboardType = KeyboardType.Email, imeAction = ImeAction.Go),
        keyboardActions = KeyboardActions(onGo = { ask() }),
    )
    Said(account)
    MainButton(stringResource(R.string.go_on), isQuiet = !isReady, isReady = isReady) { ask() }
    Link(R.string.privacy, PRIVACY)
}

@Composable
private fun CodePart(account: Account, address: String) {
    val scope = rememberCoroutineScope()
    val isBusy by account.isBusy.collectAsStateWithLifecycle()
    var digits by remember { mutableStateOf("") }
    var isSent by remember { mutableStateOf(false) }
    LaunchedEffect(isSent) {
        if (isSent) {
            delay(20_000)
            isSent = false
        }
    }
    // Digits that nobody has answered stay, and go once more with the button.
    fun use() {
        if (digits.length == LENGTH && !isBusy) scope.launch { if (account.useCode(digits)) digits = "" }
    }
    Column(verticalArrangement = Arrangement.spacedBy(3.dp)) {
        Text(stringResource(R.string.enter_code), Modifier.semantics { heading() }, fontSize = 20.sp, fontWeight = FontWeight.SemiBold)
        Text(address, color = Look.soft, fontSize = 15.sp)
    }
    Digits(digits) {
        val isNew = it != digits
        digits = it
        if (isNew) use()
    }
    Said(account)
    MainButton(stringResource(R.string.go_on), isQuiet = digits.length < LENGTH || isBusy, isReady = digits.length == LENGTH && !isBusy, onClick = ::use)
    Row(horizontalArrangement = Arrangement.spacedBy(28.dp)) {
        Way(stringResource(if (isSent) R.string.sent_again else R.string.send_again)) {
            if (!isSent && !isBusy) scope.launch { isSent = account.askForCode(address) && account.wrong.value == null }
        }
        Way(stringResource(R.string.change_address)) { if (!isBusy) scope.launch { account.changeAddress() } }
    }
}

/** One field that looks like six boxes, so a keyboard, a reader of the screen and "Paste" see what they know. */
@Composable
private fun Digits(text: String, change: (String) -> Unit) {
    val focus = remember { FocusRequester() }
    val name = stringResource(R.string.enter_code)
    LaunchedEffect(Unit) { focus.requestFocus() }
    // Numbers run from left to right in every language.
    CompositionLocalProvider(LocalLayoutDirection provides LayoutDirection.Ltr) {
        BasicTextField(
            text, { typed -> change(typed.map { Character.digit(it, 10) }.filter { it >= 0 }.joinToString("").take(LENGTH)) },
            Modifier.fillMaxWidth().focusRequester(focus).semantics { contentDescription = name }, singleLine = true,
            keyboardOptions = KeyboardOptions(autoCorrectEnabled = false, keyboardType = KeyboardType.NumberPassword, imeAction = ImeAction.Done),
        ) { field ->
            Box {
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    repeat(LENGTH) { i ->
                        val shape = RoundedCornerShape(14.dp)
                        Box(
                            Modifier.weight(1f).height(56.dp).clip(shape).background(Look.veil.copy(alpha = 0.08f))
                                .border(1.dp, if (i == text.length) Look.sun else Look.veil.copy(alpha = 0.1f), shape),
                            contentAlignment = Alignment.Center,
                        ) { Text(text.getOrNull(i)?.toString().orEmpty(), fontSize = 26.sp, fontWeight = FontWeight.SemiBold) }
                    }
                }
                Box(Modifier.matchParentSize().alpha(0f)) { field() }
            }
        }
    }
}

/** That a question is on its way, or what came of it. */
@Composable
fun Said(account: Account, modifier: Modifier = Modifier) {
    val isBusy by account.isBusy.collectAsStateWithLifecycle()
    val wrong by account.wrong.collectAsStateWithLifecycle()
    if (isBusy) {
        Row(modifier.padding(vertical = 1.dp)) { CircularProgressIndicator(Modifier.size(18.dp), Look.soft, 2.dp) }
    } else {
        wrong?.let {
            Text(it.said ?: stringResource(it.words), modifier.semantics { liveRegion = LiveRegionMode.Polite }, color = Look.trouble, fontSize = 15.sp, lineHeight = 21.sp)
        }
    }
}
