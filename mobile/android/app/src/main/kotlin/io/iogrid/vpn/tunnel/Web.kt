package io.iogrid.vpn.tunnel

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import io.iogrid.vpn.core.Answer
import io.iogrid.vpn.core.Coordinator
import io.iogrid.vpn.core.HERE
import io.iogrid.vpn.core.Kind
import io.iogrid.vpn.core.Place
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.core.Seen
import io.iogrid.vpn.core.Trouble
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.filterNotNull
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withTimeoutOrNull
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.InetSocketAddress
import java.net.URL
import java.util.concurrent.Executors
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

/** The network of the phone itself, beside every VPN. */
class Ways private constructor(context: Context) {
    private val all = LinkedHashMap<Network, NetworkCapabilities>()
    private val told = MutableStateFlow<Network?>(null)
    private val manager = context.getSystemService(ConnectivityManager::class.java)

    /** null: the phone is offline. */
    val best: StateFlow<Network?> = told

    private val toldTunnel = MutableStateFlow<Network?>(null)

    /**
     * The tunnel, as a network, from the moment when Android says that it can be used. It is the active one a fifth of a second
     * sooner, and what is asked then goes past it.
     */
    val tunnel: StateFlow<Network?> = toldTunnel

    /** Android has a tunnel of ours. This is a question and no message, so it also holds right after the start. */
    val isInside: Boolean get() =
        manager.getLinkProperties(manager.activeNetwork)?.linkAddresses.orEmpty().any { it.address.hostAddress == HERE }

    /** null: not in five seconds. */
    suspend fun inside(): Network? = withTimeoutOrNull(5_000) { tunnel.filterNotNull().first() }

    init {
        val request = NetworkRequest.Builder().addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
            .addCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN).build()
        manager.registerNetworkCallback(request, object : ConnectivityManager.NetworkCallback() {
            override fun onCapabilitiesChanged(network: Network, capabilities: NetworkCapabilities) = change { all[network] = capabilities }
            override fun onLost(network: Network) = change { all.remove(network) }
        })
        val inside = NetworkRequest.Builder().addTransportType(NetworkCapabilities.TRANSPORT_VPN)
            .removeCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN).build()
        manager.registerNetworkCallback(inside, object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: Network) { toldTunnel.value = network }
            override fun onLost(network: Network) { toldTunnel.compareAndSet(network, null) }
        })
    }

    private fun change(what: () -> Unit) = synchronized(all) {
        what()
        // As Android chooses: one that leads somewhere, and Wi-Fi before mobile data.
        told.value = all.entries.maxByOrNull { (_, can) ->
            (if (can.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED)) 2 else 0) +
                if (can.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED)) 1 else 0
        }?.key
    }

    companion object {
        @Volatile private var one: Ways? = null
        fun of(context: Context): Ways = one ?: synchronized(this) { one ?: Ways(context.applicationContext).also { one = it } }
    }
}

/** A question to our server. No data class: [key], [access] and [body] belong into no text of an error. */
class Question(val method: String, val path: String, val body: String? = null, val key: String? = null, val access: String? = null)

/** The questions to our server go beside the tunnel, so they also arrive while nobody is at its other end. */
class Web(context: Context) {
    private val ways = Ways.of(context)

    suspend fun places(): Map<Place, Kind?> = Coordinator.places(ask(Question("GET", "v1/vpn/regions")))

    suspend fun ask(what: Question): Answer {
        val way = ways.best.value ?: throw Trouble(Problem.OFFLINE)
        try {
            return carry(what.body) {
                (way.openConnection(URL(Coordinator.BASE + what.path)) as HttpURLConnection).apply {
                    requestMethod = what.method
                    connectTimeout = 10_000
                    readTimeout = 10_000
                    // A key goes to our server and nowhere else.
                    instanceFollowRedirects = false
                    if (what.key != null) setRequestProperty("X-API-Key", what.key)
                    if (what.access != null) setRequestProperty("Authorization", "Bearer ${what.access}")
                }
            }
        } catch (_: IOException) {
            throw Trouble(if (ways.best.value == null) Problem.OFFLINE else Problem.SERVICE_DOWN)
        }
    }

    companion object {
        private val hands = Executors.newCachedThreadPool()

        /** Nothing that is asked here has a longer answer. */
        internal const val LONGEST = 1_000_000

        /** Asks a server in the internet whom it sees, over the tunnel and nothing else. */
        suspend fun look(tunnel: Network): Seen? = coroutineScope {
            val delay = async { delay(tunnel) }
            try {
                // Whose name server the tunnel asks anyway, unless something is blocked.
                val answer = carry(null) {
                    (tunnel.openConnection(URL("https://1.1.1.1/cdn-cgi/trace")) as HttpURLConnection).apply {
                        connectTimeout = 6_000
                        readTimeout = 6_000
                    }
                }
                Seen.of(answer.text, delay.await())
            } catch (_: IOException) {
                delay.cancel()
                null
            }
        }

        /** How long a word takes to the internet and back. */
        private suspend fun delay(tunnel: Network): Int? {
            val socket = try {
                tunnel.socketFactory.createSocket()
            } catch (_: IOException) {
                // The tunnel has gone just now.
                return null
            }
            return suspendCancellableCoroutine { done ->
                done.invokeOnCancellation { hands.execute { socket.close() } }
                hands.execute {
                    val begun = System.nanoTime()
                    val took = try {
                        socket.use { it.connect(InetSocketAddress("1.1.1.1", 443), 4_000) }
                        ((System.nanoTime() - begun) / 1_000_000).toInt()
                    } catch (_: Exception) {
                        null
                    }
                    done.resume(took)
                }
            }
        }

        internal suspend fun carry(body: String?, open: () -> HttpURLConnection): Answer = suspendCancellableCoroutine { done ->
            hands.execute {
                var web: HttpURLConnection? = null
                try {
                    web = open()
                    done.invokeOnCancellation { hands.execute { web.disconnect() } }
                    web.useCaches = false
                    // Past the tunnel Android lets only what was opened since this app is the phone's VPN. One kept from before
                    // would go into it and never get an answer, and one through the tunnel would show the place of before.
                    web.setRequestProperty("Connection", "close")
                    if (body != null) {
                        web.doOutput = true
                        web.setRequestProperty("Content-Type", "application/json")
                        web.outputStream.use { it.write(body.toByteArray()) }
                    }
                    val status = web.responseCode
                    val text = (if (status < 400) web.inputStream else web.errorStream)?.use(::read).orEmpty()
                    done.resume(Answer(status, text))
                } catch (error: Exception) {
                    // On a thread of its own whatever is not caught ends the app.
                    done.resumeWithException(error as? IOException ?: IOException(error))
                } finally {
                    web?.disconnect()
                }
            }
        }

        private fun read(from: InputStream): String {
            val all = ByteArrayOutputStream()
            val part = ByteArray(8_192)
            while (all.size() <= LONGEST) {
                val some = from.read(part)
                if (some < 0) return all.toByteArray().decodeToString()
                all.write(part, 0, some)
            }
            throw IOException("an answer without an end")
        }
    }
}
