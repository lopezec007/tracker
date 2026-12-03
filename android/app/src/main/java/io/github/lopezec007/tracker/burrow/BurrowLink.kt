// The app's tie to the Burrow app, when Setup was done with "Connect with
// Burrow": Burrow says where the tracker is, who is signed in and which
// token to send, and this keeps what the app has stored in step with that.
//
//   refresh()   asks Burrow now (at start, when the app comes to the front,
//               and when Burrow says something changed): another token,
//               another user or another address is taken over at once.
//   renew()     the server refused the token (401): Burrow is told, once,
//               and the request is tried again with what it gives
//               (TrackerApi calls this, as its Credentials).
//   status      what Burrow last said when it did not give a token: the
//               phone is signed out, or the app is no longer let in.
//
// Asking Burrow is a call into its process, which the system starts when it
// is not running; so the location service goes on reporting with the Burrow
// app closed. Between two answers of Burrow's the token last given is used
// as it is: nothing is asked per request.
//
// An address that changes by itself (the phone was signed in to another
// portal in Burrow) changes neither the pinned server identity nor the
// queue: when the tracker there is another one, the gate refuses it and the
// fixes wait (README "Server identity"). Only Setup pins anew.
package io.github.lopezec007.tracker.burrow

import android.content.Context
import android.content.Intent
import android.os.Handler
import android.os.Looper
import io.github.lopezec007.burrow.client.BurrowAuth
import io.github.lopezec007.burrow.client.BurrowSession
import io.github.lopezec007.tracker.data.api.Credentials
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext

/** The Burrow app, as far as this app needs it (so that tests can stand in for it). The calls block. */
interface BurrowGate {
    fun session(): BurrowSession
    fun invalidate(token: String): BurrowSession
}

/** The Burrow app on this phone, asked as the portal's app "tracker". */
class DeviceBurrow(context: Context) : BurrowGate {
    private val auth = BurrowAuth(context, APP)

    override fun session(): BurrowSession = auth.session()
    override fun invalidate(token: String): BurrowSession = auth.invalidate(token)

    val isInstalled: Boolean get() = auth.isInstalled

    /** Burrow's screen that lets this app in (signing in first when nobody is); null without Burrow. Start it for a result. */
    fun connectIntent(): Intent? = auth.connectIntent()

    /** Calls [onChange] on the main thread when Burrow's account changes; null without Burrow. */
    fun observe(onChange: () -> Unit): AutoCloseable? = auth.observe(Handler(Looper.getMainLooper()), onChange)

    companion object {
        /** The tracker's name on the portal: its path there, and what Burrow's tokens are made for. */
        const val APP = "tracker"
    }
}

/** What the app has stored about its server (Prefs), as the link reads and writes it. */
data class Linked(
    val viaBurrow: Boolean,
    val serverUrl: String,
    val token: String,
    val userId: Long?,
    val userName: String,
)

interface LinkStore {
    suspend fun current(): Linked

    /** Stores what Burrow gave: the app is (still) connected through Burrow, and reports as Burrow's user. */
    suspend fun save(serverUrl: String, token: String, userId: Long, userName: String)

    /** Drops the stored token; the address and the user stay, for when Burrow gives one again. */
    suspend fun forgetToken()
}

enum class BurrowStatus {
    /** Burrow gives a token, or has not been asked yet. */
    OK,
    /** Nobody is signed in to Burrow on this phone (or the portal ended the session). */
    SIGNED_OUT,
    /** The user took this app's access back in Burrow. */
    NOT_CONNECTED,
    /** The Burrow app is gone from the phone. */
    NOT_INSTALLED,
}

class BurrowLink(
    private val gate: BurrowGate,
    private val store: LinkStore,
) : Credentials {
    private val mutex = Mutex()

    /** The token requests carry: what is stored, until Burrow gives another. */
    @Volatile private var token = ""

    private val _status = MutableStateFlow(BurrowStatus.OK)
    val status: StateFlow<BurrowStatus> = _status

    /** Why Burrow could not say the last time it was asked (it could not reach the portal); null when it could. */
    @Volatile private var lastError: String? = null

    /** Whether Burrow has been heard since the app started: from then on the token here is the newer one. */
    @Volatile private var heard = false

    /** The stored token, for the time between the app's start and Burrow's first answer. */
    fun use(stored: String) {
        if (!heard) token = stored
    }

    /**
     * Asks Burrow who is signed in and takes over what differs from what is
     * stored. Nothing happens unless the app was set up through Burrow, or
     * when Burrow cannot say just now (what is stored goes on being used).
     */
    suspend fun refresh() {
        if (!store.current().viaBurrow) return
        take(withContext(Dispatchers.IO) { gate.session() })
    }

    /** Takes over what Burrow answered; true when it gave a token. */
    suspend fun take(s: BurrowSession): Boolean = mutex.withLock {
        when (s) {
            is BurrowSession.Ok -> {
                adopt(s)
                true
            }
            BurrowSession.SignedOut -> lost(BurrowStatus.SIGNED_OUT)
            BurrowSession.NotConnected -> lost(BurrowStatus.NOT_CONNECTED)
            // Without the Burrow app nobody can say that the token is still
            // meant to be used; what is held goes on until the server refuses it.
            BurrowSession.NotInstalled -> {
                lastError = null
                _status.value = BurrowStatus.NOT_INSTALLED
                false
            }
            is BurrowSession.Error -> {
                lastError = s.message
                false
            }
        }
    }

    /**
     * Burrow gives this app no token any more. The one held is not sent
     * again, even where the server would still take it (a sign-out the
     * portal could not be told of): signed out is signed out. The fixes
     * wait in the queue.
     */
    private suspend fun lost(why: BurrowStatus): Boolean {
        lastError = null
        heard = true
        token = ""
        if (store.current().let { it.viaBurrow && it.token.isNotEmpty() }) store.forgetToken()
        _status.value = why
        return false
    }

    private suspend fun adopt(s: BurrowSession.Ok) {
        val cur = store.current()
        lastError = null
        heard = true
        token = s.token
        if (!cur.viaBurrow || cur.serverUrl != s.appUrl || cur.token != s.token || cur.userId != s.user.id || cur.userName != s.user.name) {
            store.save(s.appUrl, s.token, s.user.id, s.user.name)
        }
        _status.value = BurrowStatus.OK
    }

    // ---------------------------------------------------------------- Credentials

    override fun token(): String = token

    /**
     * The server refused [refused]. When another token has been taken over
     * since, that is the one to try; otherwise Burrow is told, which gets a
     * new token from the portal, or the news that the phone is signed out.
     * A request that carried no token (none is held since Burrow stopped
     * giving one) asks Burrow whether it gives one again.
     */
    override fun renew(refused: String): String? = runBlocking {
        val held = token
        if (held.isNotEmpty() && held != refused) return@runBlocking held
        if (!store.current().viaBurrow) return@runBlocking null
        val answer = if (refused.isEmpty()) gate.session() else gate.invalidate(refused)
        if (take(answer)) token else null
    }

    override fun refusedMessage(): String = problem(_status.value)
        ?: lastError?.let { "the server refused the token, and Burrow could not get another ($it)" }
        ?: "the server refused the token Burrow gave"

    companion object {
        const val SIGNED_OUT = "Burrow has signed this phone out: open Burrow and sign in; fixes are kept until then"
        const val NOT_CONNECTED = "Burrow no longer lets Tracker in: open Burrow and allow it again; fixes are kept until then"
        const val NOT_INSTALLED = "the Burrow app is not on this phone any more: install it and connect again (Settings, Server); fixes are kept until then"

        /** What is wrong, for the user to mend; null while Burrow gives a token. */
        fun problem(status: BurrowStatus): String? = when (status) {
            BurrowStatus.OK -> null
            BurrowStatus.SIGNED_OUT -> SIGNED_OUT
            BurrowStatus.NOT_CONNECTED -> NOT_CONNECTED
            BurrowStatus.NOT_INSTALLED -> NOT_INSTALLED
        }
    }
}
