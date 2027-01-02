package io.iogrid.vpn.newer

import android.content.Intent
import android.content.pm.PackageInfo
import android.content.pm.Signature
import android.content.pm.SigningInfo
import androidx.activity.ComponentActivity
import androidx.compose.ui.test.junit4.v2.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import io.iogrid.vpn.ui.Theme
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadow.api.Shadow
import java.io.IOException
import java.io.InputStream

/** What the app offers when our page has a newer version, and that it offers nothing that somebody else has signed. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class NewerTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()
    private val app = RuntimeEnvironment.getApplication()
    private val newer = Newer(app)
    private val asked = mutableListOf<String>()
    private val now = 1_900_000_000_000

    @Before fun thisAppIsTheFirstOneAndSignedByUs() {
        shadowOf(app.packageManager).getInternalMutablePackageInfo(app.packageName).apply {
            longVersionCode = 1
            signingInfo = signedBy("0a")
        }
    }

    @Test fun aNewerOneOfOursIsOffered() {
        there()
        look()
        assertEquals("1.1", newer.version.value)
        assertEquals(listOf(Newer.LIST, Newer.PACKAGE), asked)
        assertEquals("package", newer.ready.readText())
    }

    @Test fun itStaysAndOurPageIsAskedOnceADay() {
        there()
        look()
        val next = Newer(app)
        look(next, now + Newer.DAY - 1)
        assertEquals("1.1", next.version.value)
        assertEquals(2, asked.size)
        // The next day the list alone is read: nothing is newer than what waits here.
        look(next, now + Newer.DAY)
        assertEquals("1.1", next.version.value)
        assertEquals(listOf(Newer.LIST, Newer.PACKAGE, Newer.LIST), asked)
    }

    @Test fun afterTheUpdateNothingIsLeft() {
        there()
        look()
        shadowOf(app.packageManager).getInternalMutablePackageInfo(app.packageName).longVersionCode = 2
        look(at = now + 1)
        assertNull(newer.version.value)
        assertFalse(newer.ready.exists())
    }

    @Test fun whatSomebodyElseHasSignedIsNotOffered() {
        for (other in listOf(signedBy("0b"), signedBy("0b", before = listOf("0c")), signedBy("0a", "0b"), signedBy(), null)) {
            there(signed = other)
            nothing()
        }
    }

    @Test fun afterOurKeyHasChangedItGoesOn() {
        there(signed = signedBy("0b", before = listOf("0a")))
        look()
        assertEquals("1.1", newer.version.value)
    }

    @Test fun theKeyBeforeIsWorthNothingAnyMore() {
        shadowOf(app.packageManager).getInternalMutablePackageInfo(app.packageName).signingInfo = signedBy("0b", before = listOf("0a"))
        for (old in listOf(signedBy("0a"), signedBy("0c", before = listOf("0a")))) {
            there(signed = old)
            nothing()
        }
    }

    @Test fun anotherAppIsNotOffered() {
        there(name = "io.iogrid.other")
        nothing()
    }

    @Test fun anOlderOneThatCallsItselfNewerIsNotOffered() {
        there(code = 1)
        nothing()
    }

    @Test fun whatThisPhoneCannotUseIsNotFetched() {
        for (list in listOf("""{"code":1,"sdk":29}""", """{"code":2,"sdk":36}""", "", "[]", "{}", """{"code":"x"}""", "x".repeat(20_000))) {
            there()
            asked.clear()
            nothing(list)
            assertEquals(listOf(Newer.LIST), asked)
        }
    }

    @Test fun whereNothingIsPublicItLooksTheNextDay() {
        look { null }
        look(at = now + 1) { null }
        assertEquals(listOf(Newer.LIST), asked)
    }

    @Test fun whenOurPageIsDownItLooksAtTheNextOpening() {
        there()
        look { throw IOException("down") }
        look(at = now + 1) { if (it == Newer.LIST) LIST.byteInputStream() else throw IOException("cut off") }
        assertNull(newer.version.value)
        assertFalse(newer.part.exists())
        look(at = now + 2)
        assertEquals("1.1", newer.version.value)
    }

    @Test fun aTapAsksAndroidToPutItIn() {
        there()
        look()
        rule.setContent { Theme { NewerRow("1.1") { newer.install(rule.activity) } } }
        rule.onNodeWithText("Version 1.1 is here").assertExists()
        rule.onNodeWithText("Install").performClick()
        val go = shadowOf(rule.activity).nextStartedActivity
        assertEquals(Intent.ACTION_VIEW, go.action)
        assertEquals("application/vnd.android.package-archive", go.type)
        assertEquals("content://io.iogrid.vpn.newer/newer/iogrid-vpn.apk", go.dataString)
        assertTrue(go.flags and Intent.FLAG_GRANT_READ_URI_PERMISSION != 0)
    }

    private fun nothing(list: String = LIST) {
        // Each time as on another day, for what was looked up today is not looked up again.
        app.getSharedPreferences("newer", 0).edit().clear().commit()
        look { if (it == Newer.LIST) list.byteInputStream() else "package".byteInputStream() }
        assertNull(newer.version.value)
        assertFalse(newer.ready.exists() || newer.part.exists())
    }

    private fun look(who: Newer = newer, at: Long = now, open: (String) -> InputStream? = { (if (it == Newer.LIST) LIST else "package").byteInputStream() }) =
        who.look(at) { name -> asked += name; open(name) }

    private fun there(name: String = app.packageName, code: Long = 2, signed: SigningInfo? = signedBy("0a")) {
        val info = PackageInfo().apply {
            packageName = name
            versionName = "1.1"
            longVersionCode = code
            signingInfo = signed
        }
        for (file in listOf(newer.part, newer.ready)) shadowOf(app.packageManager).setPackageArchiveInfo(file.path, info)
    }

    /** As Android gives it: the history ends with who has signed. */
    private fun signedBy(vararg who: String, before: List<String> = emptyList()): SigningInfo = Shadow.newInstanceOf(SigningInfo::class.java).also {
        shadowOf(it).setSignatures(who.map(::Signature).toTypedArray())
        if (before.isNotEmpty()) shadowOf(it).setPastSigningCertificates((before + who).map(::Signature).toTypedArray())
    }

    private companion object {
        const val LIST = """{"code":2,"sdk":29}"""
    }
}
