// The server's JSON API over OkHttp. Every network request of the app goes
// through here, to the one base URL the app was set up with (README:
// "Network policy"): the tracker behind the Burrow portal, with the token
// the Burrow app gives on every request (Credentials, BearerAuth), or the
// tracker's own port as typed in Setup, which asks for none. Network
// failures surface as IOException, HTTP errors as ApiException; callers
// decide what is retryable.
package io.github.lopezec007.tracker.data.api

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import okhttp3.Authenticator
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.Interceptor
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okhttp3.Route
import java.io.IOException
import java.util.concurrent.TimeUnit

/** An HTTP error answer: [code] and the server's "error" message. */
class ApiException(val code: Int, message: String) : Exception(message) {
    /** 4xx: the request itself is wrong and will not succeed on retry. */
    val isClientError get() = code in 400..499

    /**
     * 401: the Burrow portal in front of the tracker does not know who is
     * asking (the token is missing or was refused). Nothing is wrong with
     * the request itself; it will succeed once the phone is signed in.
     */
    val isUnauthorized get() = code == 401

    /**
     * 502 to 504: the portal answered, but the tracker behind it did not (it
     * is restarting, or being updated). As good as offline.
     */
    val isGatewayError get() = code in 502..504

    companion object {
        const val TOKEN_REFUSED = "the server refused the token"
        const val TOKEN_MISSING = "the server asks who is reporting: this address is behind the Burrow portal; connect with Burrow (Settings, Server)"
    }
}

/**
 * Where the token of a request comes from, and what is done when the server
 * refuses it. The tracker's own port asks for none ([NoToken]); behind the
 * portal it is the one the Burrow app gives, which can be replaced while the
 * app runs (burrow/BurrowLink.kt).
 */
interface Credentials {
    /** The token to send now; "" for none. */
    fun token(): String

    /**
     * The server answered 401 to a request that carried [refused] ("" when
     * it carried none). Returns another token to try that request with,
     * once, or null when there is none to be had. Called on the thread the
     * request is made on, never the main one; it may block.
     */
    fun renew(refused: String): String? = null

    /** What a 401 that could not be put right is called (ApiException's message). */
    fun refusedMessage(): String = if (token().isEmpty()) ApiException.TOKEN_MISSING else ApiException.TOKEN_REFUSED
}

/** No token: the tracker's own port, as typed in Setup. */
object NoToken : Credentials {
    override fun token() = ""
}

/** One token, as it is (Setup's probe of what Burrow just gave; tests). */
class FixedToken(private val token: String) : Credentials {
    override fun token() = token
}

/**
 * Adds "Authorization: Bearer <token>" to every request. With no token
 * nothing is added, which is what the tracker's own port expects. (When a
 * redirect leads to another host or scheme, OkHttp drops the header itself.)
 */
class BearerAuth(private val credentials: Credentials) : Interceptor {
    override fun intercept(chain: Interceptor.Chain): Response {
        val token = credentials.token()
        if (token.isEmpty()) return chain.proceed(chain.request())
        return chain.proceed(chain.request().newBuilder().header("Authorization", "Bearer $token").build())
    }
}

/**
 * What OkHttp asks when the server answers 401: the request once more with
 * the token [Credentials.renew] gives, or nothing (and the 401 stands) when
 * it gives none, the same one, or this already is that second try.
 */
class RenewOn401(private val credentials: Credentials) : Authenticator {
    override fun authenticate(route: Route?, response: Response): Request? {
        if (response.priorResponse != null) return null
        val sent = response.request.header("Authorization")?.removePrefix("Bearer ").orEmpty()
        val next = credentials.renew(sent)
        if (next.isNullOrEmpty() || next == sent) return null
        return response.request.newBuilder().header("Authorization", "Bearer $next").build()
    }
}

class TrackerApi(val baseUrl: HttpUrl, private val credentials: Credentials = NoToken, client: OkHttpClient? = null) {
    private val json = Json { ignoreUnknownKeys = true; coerceInputValues = true }
    private val jsonType = "application/json; charset=utf-8".toMediaType()

    // Every request of this class goes through this one client (the probe's
    // is derived from it), so the token is on all of them, and a refused one
    // is renewed for all of them.
    private val client: OkHttpClient = (
        client ?: OkHttpClient.Builder()
            .connectTimeout(8, TimeUnit.SECONDS)
            .readTimeout(30, TimeUnit.SECONDS)
            .writeTimeout(60, TimeUnit.SECONDS)
            .build()
        ).newBuilder().addInterceptor(BearerAuth(credentials)).authenticator(RenewOn401(credentials)).build()

    /** A client with short timeouts for the reachability probe. */
    private val probeClient: OkHttpClient by lazy {
        this.client.newBuilder()
            .connectTimeout(3, TimeUnit.SECONDS)
            .readTimeout(3, TimeUnit.SECONDS)
            .build()
    }

    companion object {
        /** The largest batch POST /fixes accepts. */
        const val MAX_BATCH = 500

        /** The largest page GET /fixes returns. */
        const val MAX_HISTORY_PAGE = 10_000

        /** What the server tags entities created by this app with. */
        const val SOURCE_PHONE = "phone"

        /**
         * Builds the base URL from what the user typed ("10.0.0.2:8081",
         * "http://tracker.lan/", "tracker:8081") or from what the Burrow app
         * gave ("https://burrow.example:8443/tracker/": the path is kept).
         * Returns null when it cannot be parsed. Only http and https are
         * accepted.
         */
        fun parseBaseUrl(text: String): HttpUrl? {
            var s = text.trim().trimEnd('/')
            if (s.isEmpty()) return null
            if (!s.contains("://")) s = "http://$s"
            val url = s.toHttpUrlOrNull() ?: return null
            if (url.scheme != "http" && url.scheme != "https") return null
            return url.newBuilder().addPathSegment("").build() // trailing slash
        }
    }

    private fun url(vararg segments: String): HttpUrl {
        val b = baseUrl.newBuilder().addPathSegment("api")
        for (s in segments) b.addPathSegment(s)
        return b.build()
    }

    private fun jsonBody(text: String): RequestBody = text.toRequestBody(jsonType)

    private suspend fun exec(req: Request, client: OkHttpClient = this.client): Response = withContext(Dispatchers.IO) {
        val res = client.newCall(req).execute()
        if (!res.isSuccessful) {
            val body = try { res.body?.string().orEmpty() } catch (_: IOException) { "" }
            res.close()
            val msg = if (res.code == 401) {
                // The portal's own words ("not signed in") say less than who can mend it.
                credentials.refusedMessage()
            } else {
                try {
                    json.decodeFromString<ErrorDto>(body).error.ifBlank { "HTTP ${res.code}" }
                } catch (_: Exception) {
                    "HTTP ${res.code}"
                }
            }
            throw ApiException(res.code, msg)
        }
        res
    }

    private suspend inline fun <reified T> call(req: Request, client: OkHttpClient = this.client): T {
        val res = exec(req, client)
        return withContext(Dispatchers.IO) {
            res.use { r -> json.decodeFromString<T>(r.body?.string().orEmpty()) }
        }
    }

    // ---- reachability

    /** GET /api/version with short timeouts; throws IOException when the server cannot be seen. */
    suspend fun probe(): VersionDto = call(Request.Builder().url(url("version")).get().build(), probeClient)

    // ---- entities

    suspend fun listEntities(): List<EntityDto> = call(Request.Builder().url(url("entities")).get().build())

    suspend fun getEntity(id: String): EntityDto = call(Request.Builder().url(url("entities", id)).get().build())

    /**
     * Creates or renames the entity (idempotent). Deliberately sends no
     * "icon"/"color": a field that is absent leaves the server's value alone.
     */
    suspend fun putEntity(id: String, name: String, source: String = SOURCE_PHONE): EntityDto {
        val body = buildJsonObject { put("name", name); put("source", source) }.toString()
        return call(Request.Builder().url(url("entities", id)).put(jsonBody(body)).build())
    }

    /**
     * Says whose the entity is: the portal's user [userId]. Only the tracker
     * behind the portal takes this; its own port passes it over.
     */
    suspend fun putOwner(id: String, userId: Long): EntityDto {
        val body = buildJsonObject { put("owner_id", userId) }.toString()
        return call(Request.Builder().url(url("entities", id)).put(jsonBody(body)).build())
    }

    /**
     * Sets the entity's icon and colour ("" clears either). [name] is sent
     * too when given (this phone's own entity); for another entity only the
     * appearance goes, so its name is left as it is.
     */
    suspend fun putAppearance(id: String, icon: String, color: String, name: String? = null, source: String = SOURCE_PHONE): EntityDto {
        val body = buildJsonObject {
            if (name != null) { put("name", name); put("source", source) }
            put("icon", icon)
            put("color", color)
        }.toString()
        return call(Request.Builder().url(url("entities", id)).put(jsonBody(body)).build())
    }

    // ---- fixes

    /** GET /api/entities/{id}/fixes?from&to&limit: fixes in [from, to], oldest first, at most [limit] (1..[MAX_HISTORY_PAGE]). */
    suspend fun listFixes(entityId: String, from: String, to: String, limit: Int): List<FixDto> {
        require(limit in 1..MAX_HISTORY_PAGE) { "limit is 1..$MAX_HISTORY_PAGE" }
        val u = url("entities", entityId, "fixes").newBuilder()
            .addQueryParameter("from", from)
            .addQueryParameter("to", to)
            .addQueryParameter("limit", limit.toString())
            .build()
        return call(Request.Builder().url(u).get().build())
    }

    /** POST 1..[MAX_BATCH] fixes in order; the server takes all of them or none (400). */
    suspend fun postFixes(entityId: String, fixes: List<FixInput>): PostFixesDto {
        require(fixes.isNotEmpty() && fixes.size <= MAX_BATCH) { "a batch holds 1..$MAX_BATCH fixes" }
        val body = json.encodeToString(ListSerializer(FixInput.serializer()), fixes)
        return call(Request.Builder().url(url("entities", entityId, "fixes")).post(jsonBody(body)).build())
    }
}
