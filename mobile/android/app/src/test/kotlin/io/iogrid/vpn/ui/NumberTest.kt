package io.iogrid.vpn.ui

import android.content.ClipboardManager
import android.view.WindowManager
import androidx.activity.ComponentActivity
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.v2.createAndroidComposeRule
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import io.iogrid.vpn.core.Numbers
import io.iogrid.vpn.tunnel.Choices
import io.iogrid.vpn.tunnel.Identity
import io.iogrid.vpn.tunnel.Safe
import io.iogrid.vpn.tunnel.SafeProvider
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowDialog
import java.security.Security

/** The number of this phone is its key at our server. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class NumberTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()
    private val app = RuntimeEnvironment.getApplication()

    @Before fun begin() {
        Security.addProvider(SafeProvider())
    }

    @After fun clean() {
        Security.removeProvider("AndroidKeyStore")
        Safe.keys.clear()
    }

    @Test fun whoeverTapsItSeesItAndNoPictureHasIt() {
        val number = Numbers.shown(Identity.number(app))
        val choices = Choices.of(app)
        val chosen = choices.chosen.value
        rule.setContent { Theme { ProtectionPage(choices, chosen) {} } }
        rule.waitUntil(10_000) { count(number.takeLast(4)) == 1 }
        assertEquals(0, count(number))
        assertEquals(0, secure())
        rule.onNode(hasText("Show")).performScrollTo().performClick()
        rule.waitForIdle()
        assertEquals(1, count(number))
        assertTrue(secure() != 0)
        rule.onNode(hasText("Copy")).performClick()
        rule.waitForIdle()
        val clip = app.getSystemService(ClipboardManager::class.java).primaryClip!!
        assertEquals(number, clip.getItemAt(0).text.toString())
        assertTrue(clip.description.extras.getBoolean("android.content.extra.IS_SENSITIVE"))
    }

    private fun secure() = ShadowDialog.getLatestDialog().window!!.attributes.flags and WindowManager.LayoutParams.FLAG_SECURE

    private fun count(text: String) = rule.onAllNodes(hasText(text, substring = true), useUnmergedTree = true).fetchSemanticsNodes().size
}
