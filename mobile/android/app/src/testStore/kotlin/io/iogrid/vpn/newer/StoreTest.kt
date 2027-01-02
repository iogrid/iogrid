package io.iogrid.vpn.newer

import android.content.pm.PackageManager
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config

/** A store takes an app out that may put packages in. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class StoreTest {
    @Test fun nothingAsksToPutPackagesIn() {
        val app = RuntimeEnvironment.getApplication()
        val asks = app.packageManager.getPackageInfo(app.packageName, PackageManager.GET_PERMISSIONS).requestedPermissions.orEmpty()
        assertTrue("android.permission.INTERNET" in asks)
        assertFalse("android.permission.REQUEST_INSTALL_PACKAGES" in asks)
    }
}
