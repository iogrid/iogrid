package io.iogrid.vpn.newer

import android.annotation.SuppressLint
import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInfo
import android.content.pm.PackageManager
import android.os.Build
import androidx.core.content.FileProvider
import androidx.core.content.edit
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.launch
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.IOException
import java.io.InputStream
import java.io.OutputStream
import java.net.HttpURLConnection
import java.net.URL

/**
 * To the app from our own page no store brings a newer version. So it looks there itself, once a day when somebody opens it, and
 * Android puts the newer one in after the person's yes. Where a package comes from proves nothing: only one that is signed by who has
 * signed this app, or by who he has named to come after him, is offered. Everything that fails means: nothing newer.
 */
class Newer internal constructor(private val appContext: Context) {
    private val kept = appContext.getSharedPreferences("newer", Context.MODE_PRIVATE)
    private val work = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private var looking: Job? = null
    private val told = MutableStateFlow<String?>(null)

    /** The version that waits on this phone for a yes. */
    val version: StateFlow<String?> = told

    internal val ready: File get() = File(appContext.filesDir, "newer/iogrid-vpn.apk")
    internal val part: File get() = File(appContext.filesDir, "newer/part")

    fun look() {
        if (looking?.isActive != true) looking = work.launch { look(System.currentTimeMillis(), ::open) }
    }

    /** [open] gives a file of our page, null where there is none. */
    internal fun look(now: Long, open: (String) -> InputStream?) {
        try {
            val here = newer(ready)
            if (here == null) ready.delete()
            told.value = here?.versionName
            if (now - kept.getLong("looked", 0) in 0 until DAY) return
            val list = open(LIST)?.use { JSONObject(ByteArrayOutputStream().apply { take(it, 10_000) }.toString()) }
            val isNewer = list != null && list.getLong("code") > (here ?: me()).longVersionCode && list.getInt("sdk") <= Build.VERSION.SDK_INT
            if (isNewer) open(PACKAGE)?.use(::bring)
            kept.edit { putLong("looked", now) }
        } catch (_: Exception) {
            // Offline, or our page is down: again when the app is opened the next time.
        } finally {
            part.delete()
        }
    }

    private fun bring(from: InputStream) {
        part.parentFile?.mkdirs()
        part.outputStream().use { it.take(from, 100_000_000) }
        val there = newer(part)
        if (there != null && part.renameTo(ready)) told.value = there.versionName
    }

    /** Android asks the person, and refuses a package with another signature itself. */
    fun install(page: Context) {
        val file = FileProvider.getUriForFile(appContext, "${appContext.packageName}.newer", ready)
        try {
            page.startActivity(Intent(Intent.ACTION_VIEW).setDataAndType(file, "application/vnd.android.package-archive").addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION))
        } catch (_: ActivityNotFoundException) {
            // A phone whose owner lets nobody install anything.
        }
    }

    private fun me(): PackageInfo = appContext.packageManager.getPackageInfo(appContext.packageName, SIGNERS)

    /** What is in this package, if it is this app in a newer version, and one of ours. */
    private fun newer(file: File): PackageInfo? {
        val there = (if (file.exists()) appContext.packageManager.getPackageArchiveInfo(file.path, SIGNERS) else null) ?: return null
        val me = me()
        return there.takeIf { it.packageName == me.packageName && it.longVersionCode > me.longVersionCode && it.comesAfter(me) }
    }

    /**
     * The history of a package has the key that signed it, and before that one the keys that have handed over to it. When our key was
     * stolen and changed (RELEASE.md), what the thief signs has an app with the new one not in its history.
     */
    private fun PackageInfo.comesAfter(me: PackageInfo): Boolean {
        val mine = me.signingInfo?.apkContentsSigners?.singleOrNull() ?: return false
        return mine in signingInfo?.signingCertificateHistory.orEmpty()
    }

    companion object {
        private const val PAGE = "https://releases.iogrid.org/latest/"
        internal const val LIST = "iogrid-vpn-android.json"
        internal const val PACKAGE = "iogrid-vpn.apk"
        internal const val DAY = 24 * 3_600_000L

        /** Android 10 reads the signature of a file only for who asks in the old way, too. */
        @Suppress("DEPRECATION")
        @SuppressLint("PackageManagerGetSignatures")
        private const val SIGNERS = PackageManager.GET_SIGNING_CERTIFICATES or PackageManager.GET_SIGNATURES

        @Volatile private var one: Newer? = null
        fun of(context: Context): Newer = one ?: synchronized(this) { one ?: Newer(context.applicationContext).also { one = it } }

        private fun open(name: String): InputStream? {
            val web = URL(PAGE + name).openConnection() as HttpURLConnection
            web.connectTimeout = 10_000
            web.readTimeout = 20_000
            web.useCaches = false
            return when (web.responseCode) {
                200 -> web.inputStream
                404 -> null
                else -> throw IOException("our page says ${web.responseCode}")
            }
        }

        private fun OutputStream.take(from: InputStream, most: Long) {
            val piece = ByteArray(65_536)
            var size = 0L
            while (true) {
                val some = from.read(piece)
                if (some < 0) return
                size += some
                if (size > most) throw IOException("longer than anything of ours")
                write(piece, 0, some)
            }
        }
    }
}
