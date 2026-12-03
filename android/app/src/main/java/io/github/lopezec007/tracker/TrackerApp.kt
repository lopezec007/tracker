// Application: owns the object graph (no DI framework) and configures
// WorkManager by hand so workers can reach the graph.
package io.github.lopezec007.tracker

import android.app.Application
import android.content.Context
import androidx.work.Configuration
import io.github.lopezec007.tracker.burrow.BurrowLink
import io.github.lopezec007.tracker.burrow.DeviceBurrow
import io.github.lopezec007.tracker.burrow.LinkStore
import io.github.lopezec007.tracker.burrow.Linked
import io.github.lopezec007.tracker.data.api.NoToken
import io.github.lopezec007.tracker.data.api.TrackerApi
import io.github.lopezec007.tracker.data.db.TrackerDatabase
import io.github.lopezec007.tracker.data.sync.EntityPoller
import io.github.lopezec007.tracker.data.sync.Identity
import io.github.lopezec007.tracker.data.sync.ServerGate
import io.github.lopezec007.tracker.data.sync.SyncEngine
import io.github.lopezec007.tracker.data.sync.SyncScheduler
import io.github.lopezec007.tracker.location.ServiceStatus
import io.github.lopezec007.tracker.location.TrackingNotifier
import io.github.lopezec007.tracker.osmand.OsmAndBridge
import io.github.lopezec007.tracker.osmand.PointFormat
import io.github.lopezec007.tracker.prefs.Prefs
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.drop
import kotlinx.coroutines.flow.filterNotNull
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch

class Graph(app: Application) {
    val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
    val prefs = Prefs(app)
    val db = TrackerDatabase.build(app)

    /** The API for the configured server; rebuilt when the address or the token changes. */
    @Volatile private var api: TrackerApi? = null
    private var apiKey: Triple<String, String, Boolean>? = null

    fun api(): TrackerApi? = api

    private suspend fun setServer(url: String, token: String, viaBurrow: Boolean) {
        val key = Triple(url, token, viaBurrow)
        if (key == apiKey) return
        apiKey = key
        // What Burrow gave is sent through the link, which can replace it
        // when the server refuses it (and starts from what is stored, until
        // Burrow has been asked); the tracker's own port asks for no token.
        if (viaBurrow) burrow.use(token)
        api = TrackerApi.parseBaseUrl(url)?.let { TrackerApi(it, if (viaBurrow) burrow else NoToken) }
        gate.invalidate()
    }

    /** The Burrow app on this phone, and the app's tie to it when Setup was done through it. */
    val burrowApp = DeviceBurrow(app)
    val burrow = BurrowLink(
        burrowApp,
        object : LinkStore {
            override suspend fun current() = prefs.current().let { Linked(it.viaBurrow, it.serverUrl, it.burrowToken, it.burrowUserId, it.burrowUser) }
            override suspend fun save(serverUrl: String, token: String, userId: Long, userName: String) =
                prefs.setBurrow(serverUrl, token, userId, userName).let { }
            override suspend fun forgetToken() = prefs.forgetToken().let { }
        },
    )
    private var burrowWatch: AutoCloseable? = null

    /** Every request is gated by the server's pinned identity (README "Server identity"). */
    val gate = ServerGate({ api }, pinned = { prefs.current().pinnedServerId }, pin = { prefs.setPinnedServerId(it) })
    val syncEngine = SyncEngine(db, { api }, { identity() }, gate, onClaimed = { prefs.setClaimOwner(false) })
    val scheduler = SyncScheduler(app, syncEngine, scope)
    val poller = EntityPoller({ api }, gate)
    val osmand = OsmAndBridge(app)
    val notifier = TrackingNotifier(app)

    /** What the location service reports about itself (it is the only writer). */
    val serviceStatus: StateFlow<ServiceStatus> get() = _serviceStatus
    internal val _serviceStatus = MutableStateFlow(ServiceStatus())

    /** This phone's identity for the server, or null until setup is done. */
    suspend fun identity(): Identity? {
        val p = prefs.current()
        if (!p.isConfigured || p.entityId.isBlank()) return null
        return Identity(p.entityId, p.name, claimFor = if (p.viaBurrow && p.claimOwner) p.burrowUserId else null)
    }

    /** One poll of the server's entities followed by a push into OsmAnd; the service loop and the Refresh button. */
    suspend fun refreshEntities(): Boolean {
        val polled = poller.poll()
        val myId = prefs.current().entityId
        osmand.push(PointFormat.points(poller.state.value.entities, myId, System.currentTimeMillis()))
        return polled
    }

    init {
        scope.launch { prefs.ensureEntityId() }
        scope.launch {
            prefs.flow.map { Triple(it.serverUrl, it.burrowToken, it.viaBurrow) }.distinctUntilChanged().collect { (url, token, viaBurrow) ->
                setServer(url, token, viaBurrow)
                if (url.isNotBlank()) {
                    scheduler.ensurePeriodic()
                    scheduler.requestNow()
                }
            }
        }
        // While the app is connected through Burrow: ask it now (a sign-out,
        // another user or a new token since the app last ran), and again
        // whenever it says its account changed.
        scope.launch {
            prefs.flow.map { it.viaBurrow }.distinctUntilChanged().collect { viaBurrow ->
                burrowWatch?.close()
                burrowWatch = null
                if (viaBurrow) {
                    // Another token (or none any more) is another server
                    // setting, which starts a sync by itself (above).
                    burrowWatch = burrowApp.observe { scope.launch { burrow.refresh() } }
                    burrow.refresh()
                }
            }
        }
        scope.launch {
            // A rename goes to the server at once (every sync run PUTs the entity).
            prefs.flow.map { it.name }.distinctUntilChanged().drop(1).collect { scheduler.requestSoon() }
        }
        scope.launch {
            syncEngine.state.map { it.lastSuccess }.filterNotNull().distinctUntilChanged().collect { prefs.setLastSyncAt(it) }
        }
        scope.launch { syncEngine.refreshPending() }
    }
}

class TrackerApp : Application(), Configuration.Provider {
    lateinit var graph: Graph
        private set

    override fun onCreate() {
        super.onCreate()
        graph = Graph(this)
        graph.notifier.ensureChannel()
    }

    override val workManagerConfiguration: Configuration
        get() = Configuration.Builder().setMinimumLoggingLevel(android.util.Log.INFO).build()

    companion object {
        fun graph(context: Context): Graph = (context.applicationContext as TrackerApp).graph
    }
}
