package io.iogrid.vpn.tunnel

import android.app.PendingIntent
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.ServiceConnection
import android.content.pm.ServiceInfo
import android.net.VpnService
import android.os.Binder
import android.os.Build
import android.os.Bundle
import android.os.IBinder
import android.os.Parcel
import android.os.ParcelFileDescriptor
import android.os.RemoteException
import android.os.SystemClock
import android.util.Log
import androidx.core.app.ServiceCompat
import io.iogrid.vpn.MainActivity
import io.iogrid.vpn.core.Driver
import io.iogrid.vpn.core.Ground
import io.iogrid.vpn.core.HERE
import io.iogrid.vpn.core.Hop
import io.iogrid.vpn.core.Order
import io.iogrid.vpn.core.Phase
import io.iogrid.vpn.core.Problem
import io.iogrid.vpn.core.Proof
import io.iogrid.vpn.core.Report
import io.iogrid.vpn.core.Seen
import io.iogrid.vpn.core.Session
import io.iogrid.vpn.core.Standing
import io.iogrid.vpn.core.Trouble
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.drop
import kotlinx.coroutines.flow.filterNotNull
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull

/** The VPN, as the screen, the tile and the notification see it. */
object Vpn {
    internal val told = MutableStateFlow(Report())
    val report: StateFlow<Report> = told

    internal val toldSeen = MutableStateFlow<Seen?>(null)

    /** What a website sees, asked through the tunnel itself. null: not known yet. */
    val seen: StateFlow<Seen?> = toldSeen

    internal val standing: Standing get() = Standing.of(told.value, toldSeen.value)

    /** What the notification and the tile say, each time when it changes. */
    internal val sayings: Flow<Triple<Standing, String, Problem?>> =
        combine(told, toldSeen) { report, seen -> Triple(Standing.of(report, seen), report.place, report.problem) }.distinctUntilChanged()

    internal var running: TunnelService? = null

    /** Android asks the person once. null: it has a yes already. */
    fun permission(context: Context): Intent? = VpnService.prepare(context)

    /** Goes where the choices lead, also while it is on. */
    fun go(context: Context) {
        context.startForegroundService(Intent(context, TunnelService::class.java).setAction(TunnelService.GO))
    }

    fun leave(context: Context) {
        running?.let { return it.leave(null) }
        // After a fall the notification is there and the service is not. Only a service can take it away: one comes, and goes at once.
        Choices.of(context).isWanted = false
        if (!TunnelService.start(context, TunnelService.END)) Notice.off(context)
    }

    /** Somebody signs out. */
    fun end(context: Context) {
        if (running != null || Choices.of(context).isWanted) leave(context)
    }

    /** Goes on where nobody has switched it off and nothing of it is there any more. */
    fun resume(context: Context) {
        if (running != null) return
        if (Choices.of(context).isWanted) {
            if (TunnelService.again(context)) return
            Notice.off(context)
        }
        BackReceiver.end(context)
    }

    /** Asks once more whom a website sees. */
    fun lookAgain() {
        running?.prove()
    }

    /** Somebody looks at it. What a website has said half a minute ago still holds. */
    fun lookIfOld() {
        val at = seen.value?.at ?: return
        if (SystemClock.elapsedRealtime() - at > 30_000) running?.prove(isKept = true)
    }

    /** Somebody has just allowed it. */
    fun showNotice() {
        running?.let { Notice.show(it, report.value) }
    }

    /** What was changed under "Protection" counts at once. */
    fun adopt(context: Context) {
        if (report.value.phase != Phase.OFF) go(context)
    }

    /** Somebody has said no to Android's question. */
    fun refuse(why: Problem) {
        if (told.value.phase == Phase.OFF) told.value = told.value.copy(problem = why)
    }

    /** The service is gone. Its own last word may not have come through, and nobody may read "Protected" after the end. */
    internal fun over(last: Report) {
        running = null
        toldSeen.value = null
        told.value = if (last.phase == Phase.OFF) last else Report(place = last.place, arrivals = last.arrivals)
    }

    /** The person has read it. */
    fun forget() {
        told.value = told.value.copy(problem = null)
    }
}

/**
 * Android starts it: by the switch of the app, by the tile, and by itself where somebody has chosen "always-on VPN" in the
 * settings. It goes on when the window of the app is closed.
 */
class TunnelService : VpnService(), Ground {
    // One thread, so nothing of the driver happens twice at a time.
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default.limitedParallelism(1))
    private lateinit var choices: Choices
    private lateinit var account: Account
    private lateinit var ways: Ways
    private lateinit var driver: Driver
    private var proof: Job? = null

    /** The last start that the driver has heard of. */
    private var heard = 0

    /** A person has given the last order, nobody has answered yet, and the person looks at what comes of it. */
    private var isAsked = false

    /** The other process holds this one. It ends with this process, in whatever way. */
    private val life = Binder()
    private var keeper: IBinder? = null
    private val keeping = object : ServiceConnection {
        override fun onServiceConnected(name: ComponentName, service: IBinder) {
            fetch(service)
            tell(service)
        }
        override fun onServiceDisconnected(name: ComponentName) = tell(null)
    }

    /** The tunnel, besides the one that the engine has: for the Keeper, which holds it when this process falls. */
    private var tunnel: ParcelFileDescriptor? = null
    private var names = emptyList<String>()

    /** It is the one of before a fall, and no engine has it yet. */
    private var isLeft = false

    /** The Keeper has said what it has. */
    private val met = CompletableDeferred<Unit>()

    /** Nobody wants the VPN any more. Until then what the Keeper has of an earlier process stays as it is. */
    private var isOver = false

    override fun onCreate() {
        super.onCreate()
        choices = Choices.of(this)
        account = Account.of(this)
        ways = Ways.of(this)
        driver = Driver(this, Engine, scope)
        Vpn.running = this
        bindService(Intent(this, Keeper::class.java).putExtras(Bundle().apply { putBinder(Keeper.LIFE, life) }), keeping, BIND_AUTO_CREATE)
        scope.launch {
            ways.best.filterNotNull().distinctUntilChanged().drop(1).collect {
                driver.moved()
                prove()
            }
        }
        scope.launch {
            // While a new tunnel takes the place of the one before there may be none for a moment.
            ways.tunnel.collectLatest { there ->
                if (there != null || !driver.report.value.holds) return@collectLatest
                delay(2_000)
                driver.torn()
            }
        }
        scope.launch {
            var last = Report()
            driver.report.drop(1).collect { now ->
                if (now.phase == Phase.ON) isAsked = false
                val isNew = now.arrivals != last.arrivals || now.phase == Phase.OFF || (now.problem == Problem.OFFLINE) != (last.problem == Problem.OFFLINE)
                // What was seen at the last place, or in the last network, says nothing about this one.
                if (isNew) unprove()
                // Nobody has answered through this place, and the one before the change did not say so.
                Vpn.told.value = if (now.problem == null && now.phase == Phase.ON && Vpn.told.value.problem == Problem.SILENT && now.arrivals == last.arrivals) {
                    now.copy(problem = Problem.SILENT)
                } else {
                    now
                }
                if (isNew) prove()
                last = now
            }
        }
        scope.launch { Vpn.sayings.drop(1).collect { Notice.show(this@TunnelService, Vpn.report.value) } }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val isByHand = intent?.action == GO
        // Android wants to see the notification of everybody who was started for the foreground, also of one who goes at once.
        val type = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) ServiceInfo.FOREGROUND_SERVICE_TYPE_SYSTEM_EXEMPTED else 0
        ServiceCompat.startForeground(this, Notice.ID, Notice.of(this, Vpn.report.value), type)
        // Without an order of a person: the app was ended and is started again, by Android or by the Keeper.
        val isLeftOver = (intent == null || intent.action == AGAIN) && !choices.isWanted && !isAlwaysOn
        if (isLeftOver || intent?.action == END) {
            letGo()
            ServiceCompat.stopForeground(this, ServiceCompat.STOP_FOREGROUND_REMOVE)
            stopSelf(startId)
            return START_NOT_STICKY
        }
        choices.isWanted = true
        BackReceiver.begin(this)
        Notice.on(this)
        val isStubborn = !isByHand || isAlwaysOn
        scope.launch {
            heard = startId
            if (!isStubborn) {
                // A fresh start of the app does not know the network yet. Who is behind a tunnel first does not have to know.
                withTimeoutOrNull(1_000) { ways.best.filterNotNull().first() }
            } else if (ways.isInside) {
                // After a fall. Until the Keeper has given it back, everything ends in the tunnel all the same.
                withTimeoutOrNull(1_000) { met.await() }
            }
            // Android and the Keeper both start it after a kill, and one of them is enough.
            if (!isByHand && driver.report.value.phase != Phase.OFF) return@launch
            isAsked = isByHand
            try {
                account.settle()
                driver.go(choices.order(), isStubborn)
            } catch (error: Exception) {
                driver.stop(Problem.of(error))
            }
        }
        return START_STICKY
    }

    /** Another VPN is on now, or somebody has ended this one in the settings of the phone. */
    override fun onRevoke() = leave(Problem.TAKEN)

    fun leave(why: Problem?) {
        choices.isWanted = false
        driver.stop(why)
    }

    override fun ended() {
        // Before anything else: Android does not let a service go that has a tunnel, and the phone would have no internet.
        letGo()
        // Not when somebody has just switched it on again.
        if (!stopSelfResult(heard)) return
        choices.isWanted = false
        ServiceCompat.stopForeground(this, ServiceCompat.STOP_FOREGROUND_REMOVE)
        // Who switches on another VPN knows it.
        val why = driver.report.value.problem ?: return
        if (!isAsked && why != Problem.TAKEN) Notice.off(this, why)
    }

    override fun onDestroy() {
        scope.cancel()
        driver.end()
        letGo()
        unbindService(keeping)
        if (Vpn.running === this) Vpn.over(driver.report.value)
        super.onDestroy()
    }

    private fun unprove() {
        proof?.cancel()
        Vpn.toldSeen.value = null
    }

    /** Asks a website whom it sees, until one has said it, and then once in a while. [isKept]: the last answer stands until the next one. */
    internal fun prove(isKept: Boolean = false) {
        if (isKept) proof?.cancel() else unprove()
        if (driver.report.value.phase != Phase.ON || driver.report.value.problem == Problem.OFFLINE) return
        proof = scope.launch {
            var tries = 0
            while (isActive) {
                delay(if (tries == 0) 200 else (tries * 2_000L).coerceAtMost(15_000))
                val before = driver.received()
                val seen = ways.inside()?.let { Web.look(it) }
                tries++
                if (seen != null) {
                    val now = seen.copy(isCarried = driver.received() - before >= ANSWER, at = SystemClock.elapsedRealtime())
                    Vpn.toldSeen.value = now
                    if (Vpn.told.value.problem == Problem.SILENT) Vpn.told.value = Vpn.told.value.copy(problem = null)
                    // Another country is asked about a few times more, and then it stands.
                    if (tries >= 4 || Proof.of(Vpn.told.value, now) == Proof.GOOD) {
                        delay(HOLDS)
                        tries = 0
                    }
                } else {
                    // It may have been so until now, and nobody says it any more.
                    Vpn.toldSeen.value = null
                    if (tries >= 3 && Vpn.told.value.phase == Phase.ON) Vpn.told.value = Vpn.told.value.copy(problem = Problem.SILENT)
                }
            }
        }
    }

    // What the driver needs of the phone.

    override fun open(servers: List<String>): Int {
        takeUp(servers)?.let { return it }
        val settings = Intent(this, MainActivity::class.java)
        val descriptor = try {
            Builder().setSession("ioGrid").setMtu(1280).setBlocking(false).setMetered(false)
                .setConfigureIntent(PendingIntent.getActivity(this, 0, settings, PendingIntent.FLAG_IMMUTABLE))
                .addAddress(HERE, 32).addRoute("0.0.0.0", 0)
                // The second one is only for the phone itself, so that it has IPv6 in the tunnel and takes none beside it. It is
                // of the private kind: a server that has both is asked over IPv4 first (RFC 6724).
                .addAddress("fd69:6f67:7269:6400::2", 128).addRoute("::", 0)
                .also { servers.forEach(it::addDnsServer) }.establish()
        } catch (error: RuntimeException) {
            // An address that Android does not take, or a phone that has no VPN at all.
            Log.w("ioGrid", "no tunnel", error)
            throw Trouble(Problem.BROKEN)
        }
        // null: somebody has taken the permission back.
        return hold(descriptor ?: throw Trouble(Problem.NOT_ALLOWED), servers)
    }

    /** What the engine gets is one of its own: it closes it. */
    @Synchronized
    private fun hold(fresh: ParcelFileDescriptor, servers: List<String>): Int {
        tunnel?.close()
        tunnel = fresh
        names = servers
        isLeft = false
        isOver = false
        tell(keeper)
        return fresh.dup().detachFd()
    }

    /** After a fall the Keeper still has the tunnel. Who goes on with that one leaves the phone open at no time. */
    @Synchronized
    private fun fetch(from: IBinder) {
        val question = Parcel.obtain()
        val answer = Parcel.obtain()
        try {
            if (tunnel == null && !isOver && from.transact(Keeper.GIVE, question, answer, 0) && answer.dataAvail() > 0) {
                tunnel = answer.readFileDescriptor()
                names = answer.createStringArrayList().orEmpty()
                isLeft = true
            }
        } catch (error: RemoteException) {
            Log.w("ioGrid", "the Keeper is not there", error)
        } finally {
            question.recycle()
            answer.recycle()
        }
        met.complete(Unit)
    }

    /** null: another one is needed. Somebody else may have the VPN by now, and then this one leads nowhere. */
    @Synchronized
    private fun takeUp(servers: List<String>): Int? {
        val old = tunnel
        if (!isLeft || old == null || names != servers || !ways.isInside) return null
        isLeft = false
        return old.dup().detachFd()
    }

    @Synchronized
    private fun letGo() {
        tunnel?.close()
        tunnel = null
        isOver = true
        tell(keeper)
    }

    /** The Keeper has what this process has. */
    @Synchronized
    private fun tell(whom: IBinder?) {
        keeper = whom
        if (whom == null || tunnel == null && !isOver) return
        val words = Parcel.obtain()
        try {
            tunnel?.let {
                words.writeFileDescriptor(it.fileDescriptor)
                words.writeStringList(names)
            }
            whom.transact(if (tunnel != null) Keeper.HOLD else Keeper.LET_GO, words, null, 0)
        } catch (error: RemoteException) {
            // It has fallen, and what it had with it. Android starts it again, and then it is told anew.
            Log.w("ioGrid", "the Keeper is not there", error)
        } finally {
            words.recycle()
        }
    }

    // VpnService has it already, and its name is the same: protect(socket).
    override suspend fun ask(order: Order, question: String): Session = account.session(order, question)

    override suspend fun follow(hop: Hop): Problem? = account.follow(hop)

    override val isOnline: Boolean get() = ways.best.value != null

    override fun clock(): Long = SystemClock.elapsedRealtime()

    override fun time(): Long = System.currentTimeMillis() / 1000

    companion object {
        const val GO = "io.iogrid.vpn.GO"
        const val AGAIN = "io.iogrid.vpn.AGAIN"
        const val END = "io.iogrid.vpn.END"

        /** It goes on after a fall. false: Android does not let it start now. */
        fun again(context: Context) = start(context, AGAIN)

        fun start(context: Context, action: String): Boolean = try {
            context.startForegroundService(Intent(context, TunnelService::class.java).setAction(action))
            true
        } catch (error: IllegalStateException) {
            Log.w("ioGrid", "Android does not let the VPN start: $action", error)
            false
        }

        /** Bytes. An answer with everything around it is more, and a tunnel in which nobody speaks grows by less. */
        private const val ANSWER = 500L

        /** Nobody need look at the page for this: the notification says "Protected" too. */
        private const val HOLDS = 15 * 60_000L
    }
}
