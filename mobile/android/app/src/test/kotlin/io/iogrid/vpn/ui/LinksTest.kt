package io.iogrid.vpn.ui

import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.junit4.v2.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import io.iogrid.vpn.tunnel.Choices
import io.iogrid.vpn.tunnel.Server
import io.iogrid.vpn.tunnel.Step
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

/** What a store asks for: before anybody gives an address, and in the app, one finds which data we get and how to delete them. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class LinksTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private val account = Server(RuntimeEnvironment.getApplication()).phone()

    @Test fun signIn() {
        signInPage()
        assertEquals("https://iogrid.org/legal/mobile-privacy", address("Privacy"))
    }

    @Test fun protection() {
        val choices = Choices.of(RuntimeEnvironment.getApplication())
        val chosen = choices.chosen.value
        rule.setContent { Theme { ProtectionPage(choices, chosen, account) {} } }
        assertEquals("https://iogrid.org/legal/mobile-privacy", address("Privacy"))
        assertEquals("https://iogrid.org/you/leave", address("Delete your account"))
    }

    @Test fun aPhoneWithoutABrowserGoesOn() {
        shadowOf(RuntimeEnvironment.getApplication()).checkActivities(true)
        signInPage()
        tap("Privacy")
        rule.onNodeWithText("Privacy").assertExists()
    }

    private fun signInPage() = rule.setContent { Theme { Column(Modifier.verticalScroll(rememberScrollState())) { SignInPart(account, Step.Address) } } }

    private fun address(text: String): String? {
        tap(text)
        return shadowOf(rule.activity).nextStartedActivity?.dataString
    }

    private fun tap(text: String) {
        rule.onNodeWithText(text).performScrollTo().performClick()
        rule.waitForIdle()
    }
}
