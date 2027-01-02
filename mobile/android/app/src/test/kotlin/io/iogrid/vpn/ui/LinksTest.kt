package io.iogrid.vpn.ui

import androidx.activity.ComponentActivity
import androidx.compose.ui.test.junit4.v2.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import io.iogrid.vpn.tunnel.Choices
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

/** What a store asks for: before the first connection stands which data we get, and from the app one finds both pages. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class LinksTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    @Test fun firstPage() {
        rule.setContent { Theme { Welcome({}) {} } }
        rule.onNodeWithText("for each connection the computer, the time and the amount", substring = true).performScrollTo().assertExists()
        both()
    }

    @Test fun protection() {
        val choices = Choices.of(RuntimeEnvironment.getApplication())
        val chosen = choices.chosen.value
        rule.setContent { Theme { ProtectionPage(choices, chosen) {} } }
        both()
    }

    @Test fun aPhoneWithoutABrowserGoesOn() {
        shadowOf(RuntimeEnvironment.getApplication()).checkActivities(true)
        rule.setContent { Theme { Welcome({}) {} } }
        tap("Privacy")
        rule.onNodeWithText("Privacy").assertExists()
    }

    private fun both() = assertEquals(
        listOf("https://iogrid.org/legal/mobile-privacy", "https://iogrid.org/vpn/delete"),
        listOf("Privacy", "Delete your number").map {
            tap(it)
            shadowOf(rule.activity).nextStartedActivity?.dataString
        },
    )

    private fun tap(text: String) {
        rule.onNodeWithText(text).performScrollTo().performClick()
        rule.waitForIdle()
    }
}
