// Burrow for Android, from the side of an app that uses it: who is signed
// in, where the app's server is, and the token to send it.
//
// This one file is the whole client. It needs nothing but the platform, so
// an app either depends on the :client module or keeps a copy of this file
// (same package), and adds to its manifest:
//
//     <queries>
//         <package android:name="io.github.lopezec007.burrow" />
//         <package android:name="io.github.lopezec007.burrow.debug" />
//     </queries>
//
// What the two apps say to each other is in docs/android.md ("The contract",
// version [BurrowContract.VERSION]); the names in [BurrowContract] are that
// contract and do not change within a version.
//
// In short:
//
//     val burrow = BurrowAuth(context, "planner")          // the app's name on the portal
//     when (val s = burrow.session()) {                    // not on the main thread
//         is BurrowSession.Ok -> ...                       // s.appUrl, s.token, s.user
//         BurrowSession.NotConnected,
//         BurrowSession.SignedOut -> startActivityForResult(burrow.connectIntent(), ...)
//         BurrowSession.NotInstalled -> ...                // say that Burrow is needed
//         is BurrowSession.Error -> ...                    // s.message; try again later
//     }
//
// Every request to the server carries "Authorization: Bearer <token>". When
// the server answers 401, call invalidate(token) once and use what it
// returns: a new token, or the news that the phone is signed out.
package io.github.lopezec007.burrow.client

import android.content.ContentResolver
import android.content.Context
import android.content.Intent
import android.database.ContentObserver
import android.net.Uri
import android.os.Bundle
import android.os.Handler

/** The names the Burrow app and its clients share. */
object BurrowContract {
    const val VERSION = 1

    /** The Burrow app's package: the release build, then the debug build. */
    const val PACKAGE = "io.github.lopezec007.burrow"
    const val PACKAGE_DEBUG = "$PACKAGE.debug"

    /** The provider's authority is the installed package's name and this. */
    const val AUTHORITY_SUFFIX = ".auth"

    /** What a change of account, sign-out or new token is notified on: content://<authority>/session. */
    const val PATH_SESSION = "session"

    /** call(): arg is the app's name on the portal. */
    const val METHOD_SESSION = "session"

    /** call(): arg is the app's name, extras hold [KEY_TOKEN], the token the server refused. */
    const val METHOD_INVALIDATE = "invalidate"

    /** The activity that asks the user to let the calling app in; start it for a result, with [EXTRA_APP]. */
    const val ACTION_CONNECT = "$PACKAGE.action.CONNECT"
    const val EXTRA_APP = "app"

    const val KEY_CONTRACT = "contract"
    const val KEY_STATUS = "status"
    const val KEY_ERROR = "error"
    const val KEY_PORTAL_URL = "portal_url"
    const val KEY_APP_URL = "app_url"
    const val KEY_TOKEN = "token"
    const val KEY_USER_ID = "user_id"
    const val KEY_USER_NAME = "user_name"
    const val KEY_USER_COLOR = "user_color"
    const val KEY_USER_IS_ADMIN = "user_is_admin"

    const val STATUS_OK = "ok"
    /** Nobody is signed in to Burrow on this phone (never, or the session was ended). */
    const val STATUS_SIGNED_OUT = "signed_out"
    /** The user has not let this app in (or has taken that back). */
    const val STATUS_NOT_CONNECTED = "not_connected"
    /** It could not be found out just now ([KEY_ERROR] says why): the server was not reached, usually. */
    const val STATUS_ERROR = "error"

    /** An app's name on the portal, as the portal's registry has it. */
    val APP_NAME = Regex("^[a-z][a-z0-9-]{0,30}$")
}

/** The user signed in to Burrow, as the portal knows them. */
data class BurrowUser(val id: Long, val name: String, val color: String?, val isAdmin: Boolean)

sealed interface BurrowSession {
    /**
     * Signed in and let in. [appUrl] is the app's own address behind the
     * portal, ending in a slash ("https://burrow.example.com/planner/");
     * [token] goes in "Authorization: Bearer" on every request to it, and
     * the server sees those requests as [user]'s.
     */
    data class Ok(val portalUrl: String, val appUrl: String, val token: String, val user: BurrowUser) : BurrowSession {
        // The token stays out of logs.
        override fun toString() = "Ok(appUrl=$appUrl, user=${user.name})"
    }

    /** The Burrow app is not on this phone. */
    data object NotInstalled : BurrowSession

    /** Nobody is signed in to Burrow: [BurrowAuth.connectIntent] signs in and connects in one go. */
    data object SignedOut : BurrowSession

    /** The user has not let this app in yet: start [BurrowAuth.connectIntent] for a result. */
    data object NotConnected : BurrowSession

    /** Not known just now; nothing has changed, so what the app had goes on being used. */
    data class Error(val message: String) : BurrowSession
}

/**
 * [app] is the calling app's name on the portal ("planner"). The methods
 * that ask Burrow block (they may make it talk to the server, for some
 * seconds at worst): call them off the main thread.
 */
class BurrowAuth(context: Context, private val app: String) {
    private val context = context.applicationContext

    init {
        require(BurrowContract.APP_NAME.matches(app)) { "not an app name: $app" }
    }

    /** The installed Burrow app's package, or null when there is none. */
    fun burrowPackage(): String? = listOf(BurrowContract.PACKAGE, BurrowContract.PACKAGE_DEBUG).firstOrNull { pkg ->
        context.packageManager.resolveContentProvider(pkg + BurrowContract.AUTHORITY_SUFFIX, 0) != null
    }

    val isInstalled: Boolean get() = burrowPackage() != null

    /** What Burrow has for this app now. */
    fun session(): BurrowSession = call(BurrowContract.METHOD_SESSION, null)

    /**
     * Tells Burrow that the server refused [token] (a 401), and returns what
     * holds now: a new token when the old one had merely been replaced, or
     * [BurrowSession.SignedOut] when the phone's session is over. Call it
     * once for a refusal, not in a loop.
     */
    fun invalidate(token: String): BurrowSession =
        call(BurrowContract.METHOD_INVALIDATE, Bundle().apply { putString(BurrowContract.KEY_TOKEN, token) })

    /**
     * The screen where the user lets this app in (signing in to Burrow first
     * when nobody is), or null when Burrow is not installed. Start it with
     * startActivityForResult (Burrow tells who is asking from that);
     * RESULT_OK means [session] will now answer [BurrowSession.Ok].
     */
    fun connectIntent(): Intent? {
        val pkg = burrowPackage() ?: return null
        return Intent(BurrowContract.ACTION_CONNECT).setPackage(pkg).putExtra(BurrowContract.EXTRA_APP, app)
    }

    /**
     * Calls [onChange] (on [handler]) whenever the answer of [session] may
     * have changed: a sign-in or sign-out, another account, a new token.
     * Close what is returned to stop. Null when Burrow is not installed.
     */
    fun observe(handler: Handler, onChange: () -> Unit): AutoCloseable? {
        val uri = uri(BurrowContract.PATH_SESSION) ?: return null
        val observer = object : ContentObserver(handler) {
            override fun onChange(selfChange: Boolean) = onChange()
        }
        return try {
            context.contentResolver.registerContentObserver(uri, false, observer)
            AutoCloseable { context.contentResolver.unregisterContentObserver(observer) }
        } catch (_: SecurityException) {
            null
        }
    }

    private fun uri(path: String): Uri? {
        val pkg = burrowPackage() ?: return null
        return Uri.Builder().scheme(ContentResolver.SCHEME_CONTENT).authority(pkg + BurrowContract.AUTHORITY_SUFFIX).appendPath(path).build()
    }

    private fun call(method: String, extras: Bundle?): BurrowSession {
        val uri = uri(BurrowContract.PATH_SESSION) ?: return BurrowSession.NotInstalled
        val out = try {
            context.contentResolver.call(uri, method, app, extras)
        } catch (_: IllegalArgumentException) {
            return BurrowSession.NotInstalled // uninstalled between the look and the call
        } catch (e: Exception) {
            return BurrowSession.Error(e.message ?: "Burrow did not answer")
        } ?: return BurrowSession.Error("Burrow did not answer")
        return parse(out)
    }

    companion object {
        /** A provider answer as a [BurrowSession]. */
        fun parse(b: Bundle): BurrowSession = when (b.getString(BurrowContract.KEY_STATUS)) {
            BurrowContract.STATUS_OK -> {
                val portal = b.getString(BurrowContract.KEY_PORTAL_URL)
                val appUrl = b.getString(BurrowContract.KEY_APP_URL)
                val token = b.getString(BurrowContract.KEY_TOKEN)
                val name = b.getString(BurrowContract.KEY_USER_NAME)
                if (portal.isNullOrEmpty() || appUrl.isNullOrEmpty() || token.isNullOrEmpty() || name == null) {
                    BurrowSession.Error("Burrow's answer was incomplete")
                } else {
                    BurrowSession.Ok(
                        portal, appUrl, token,
                        BurrowUser(
                            b.getLong(BurrowContract.KEY_USER_ID), name,
                            b.getString(BurrowContract.KEY_USER_COLOR), b.getBoolean(BurrowContract.KEY_USER_IS_ADMIN),
                        ),
                    )
                }
            }
            BurrowContract.STATUS_SIGNED_OUT -> BurrowSession.SignedOut
            BurrowContract.STATUS_NOT_CONNECTED -> BurrowSession.NotConnected
            else -> BurrowSession.Error(b.getString(BurrowContract.KEY_ERROR) ?: "Burrow could not say")
        }
    }
}
