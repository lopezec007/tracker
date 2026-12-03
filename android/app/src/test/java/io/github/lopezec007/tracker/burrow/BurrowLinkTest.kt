// The tie to the Burrow app, with a stand-in for Burrow and a stand-in for
// the server: what is taken over from Burrow, what a 401 leads to, and what
// the app is left with when Burrow gives no token any more.
package io.github.lopezec007.tracker.burrow

import io.github.lopezec007.burrow.client.BurrowSession
import io.github.lopezec007.burrow.client.BurrowUser
import io.github.lopezec007.tracker.data.api.ApiException
import io.github.lopezec007.tracker.data.api.TrackerApi
import kotlinx.coroutines.runBlocking
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Before
import org.junit.Test

/** The Burrow app: answers what the test tells it to, and remembers what it was asked. */
private class FakeBurrow : BurrowGate {
    var answer: BurrowSession = BurrowSession.SignedOut
    /** What invalidate answers; null = the same as [answer]. */
    var afterInvalidate: BurrowSession? = null
    val asked = mutableListOf<String>()

    override fun session(): BurrowSession {
        asked += "session"
        return answer
    }

    override fun invalidate(token: String): BurrowSession {
        asked += "invalidate $token"
        afterInvalidate?.let { answer = it }
        return answer
    }
}

/** Prefs, as far as the link uses them. */
private class FakeStore(var linked: Linked = Linked(false, "", "", null, "")) : LinkStore {
    var saves = 0
    override suspend fun current() = linked
    override suspend fun save(serverUrl: String, token: String, userId: Long, userName: String) {
        saves++
        linked = Linked(true, serverUrl, token, userId, userName)
    }
    override suspend fun forgetToken() {
        linked = linked.copy(token = "")
    }
}

class BurrowLinkTest {
    private val server = MockWebServer()
    private val burrow = FakeBurrow()
    private val store = FakeStore()
    private val link = BurrowLink(burrow, store)

    /** The tokens the server takes just now. */
    private val good = mutableSetOf<String>()
    private val sent = mutableListOf<String?>()

    private val alex = BurrowUser(1, "Alex", "#4e79a7", isAdmin = true)
    private val jordan = BurrowUser(2, "Jordan", null, isAdmin = false)
    private lateinit var appUrl: String

    private fun ok(token: String, user: BurrowUser = alex, url: String = appUrl) =
        BurrowSession.Ok(server.url("/").toString(), url, token, user)

    @Before
    fun setUp() {
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                val token = request.getHeader("Authorization")?.removePrefix("Bearer ")
                sent += token
                return if (token in good) {
                    MockResponse().setHeader("Content-Type", "application/json").setBody("""{"version":"2.1.3","app":"tracker","server_id":"srv-1"}""")
                } else {
                    MockResponse().setResponseCode(401).setBody("""{"error":"not signed in"}""")
                }
            }
        }
        server.start()
        appUrl = server.url("/tracker/").toString()
    }

    @After
    fun tearDown() = server.shutdown()

    private fun api() = TrackerApi(TrackerApi.parseBaseUrl(appUrl)!!, link)

    /** Set up through Burrow, as Setup leaves it. */
    private fun connect(token: String = "ba_1", user: BurrowUser = alex) = runBlocking {
        good += token
        burrow.answer = ok(token, user)
        assertTrue(link.take(burrow.answer))
    }

    // ---- taking over what Burrow says

    @Test
    fun connectingStoresTheAddressTheTokenAndTheBurrowUser() {
        connect()
        assertEquals(Linked(true, appUrl, "ba_1", 1L, "Alex"), store.linked)
        assertEquals("ba_1", link.token())
        assertEquals(BurrowStatus.OK, link.status.value)
    }

    @Test
    fun refreshDoesNothingForAnAppSetUpByHand() = runBlocking {
        store.linked = Linked(false, "http://10.8.0.1:8081/", "", null, "")
        burrow.answer = ok("ba_9")
        link.refresh()
        assertTrue(burrow.asked.isEmpty())
        assertEquals("", store.linked.token)
        assertFalse(store.linked.viaBurrow)
    }

    @Test
    fun refreshTakesOverANewTokenAndAnotherUser() = runBlocking {
        connect()
        burrow.answer = ok("ba_2", jordan)
        link.refresh()
        assertEquals(Linked(true, appUrl, "ba_2", 2L, "Jordan"), store.linked)
        assertEquals("ba_2", link.token())
    }

    @Test
    fun refreshWritesNothingWhenNothingChanged() = runBlocking {
        connect()
        val before = store.saves
        link.refresh()
        link.refresh()
        assertEquals(before, store.saves)
    }

    @Test
    fun anotherAddressIsTakenOver() = runBlocking {
        // Whether the tracker there is the pinned one is the gate's to say (ServerGate).
        connect()
        val elsewhere = "https://other.example/tracker/"
        burrow.answer = ok("ba_3", url = elsewhere)
        link.refresh()
        assertEquals(elsewhere, store.linked.serverUrl)
        assertEquals("ba_3", link.token())
    }

    @Test
    fun aSetupByHandMovesToBurrow() = runBlocking {
        store.linked = Linked(false, "http://10.8.0.1:8081/", "", null, "")
        good += "ba_1"
        assertTrue(link.take(ok("ba_1")))
        assertEquals(Linked(true, appUrl, "ba_1", 1L, "Alex"), store.linked)
    }

    @Test
    fun burrowNotBeingAbleToSayChangesNothing() = runBlocking {
        connect()
        burrow.answer = BurrowSession.Error("Burrow could not be reached")
        link.refresh()
        assertEquals("ba_1", link.token())
        assertEquals("ba_1", store.linked.token)
        assertEquals(BurrowStatus.OK, link.status.value)
    }

    // ---- when Burrow gives no token any more

    @Test
    fun aSignOutInBurrowStopsTheTokenBeingSentEvenIfTheServerWouldTakeIt() = runBlocking {
        connect()
        burrow.answer = BurrowSession.SignedOut
        link.refresh()
        assertEquals(BurrowStatus.SIGNED_OUT, link.status.value)
        assertEquals("", link.token())
        // The address and the account stay, for when Burrow gives a token again.
        assertEquals(Linked(true, appUrl, "", 1L, "Alex"), store.linked)

        try {
            api().probe()
            fail("expected a 401")
        } catch (e: ApiException) {
            assertTrue(e.isUnauthorized)
            assertEquals(BurrowLink.SIGNED_OUT, e.message)
        }
        assertFalse("ba_1" in sent)
    }

    @Test
    fun accessTakenBackIsSaidAsSuch() = runBlocking {
        connect()
        burrow.answer = BurrowSession.NotConnected
        link.refresh()
        assertEquals(BurrowStatus.NOT_CONNECTED, link.status.value)
        assertEquals(BurrowLink.NOT_CONNECTED, link.refusedMessage())
    }

    @Test
    fun withoutTheBurrowAppTheTokenHeldGoesOnBeingUsed() = runBlocking {
        connect()
        burrow.answer = BurrowSession.NotInstalled
        link.refresh()
        assertEquals(BurrowStatus.NOT_INSTALLED, link.status.value)
        assertEquals("2.1.3", api().probe().version)
        assertEquals("ba_1", store.linked.token)
    }

    @Test
    fun signingInAgainBringsTheAppBackWithoutSetup() = runBlocking {
        connect()
        burrow.answer = BurrowSession.SignedOut
        link.refresh()

        // Signed in again in Burrow; the app was not told (its process was
        // not running). The next request finds out by itself.
        good.clear()
        good += "ba_2"
        burrow.answer = ok("ba_2")
        assertEquals("2.1.3", api().probe().version)
        assertEquals(BurrowStatus.OK, link.status.value)
        assertEquals(Linked(true, appUrl, "ba_2", 1L, "Alex"), store.linked)
        assertEquals(listOf(null, "ba_2"), sent)
    }

    // ---- a token the server refuses

    @Test
    fun aRefusedTokenIsReplacedOnceAndTheRequestTriedAgain() = runBlocking {
        connect()
        good.clear()
        good += "ba_2"
        burrow.afterInvalidate = ok("ba_2")

        assertEquals("2.1.3", api().probe().version)
        assertEquals(listOf("ba_1", "ba_2"), sent)
        assertEquals(listOf("invalidate ba_1"), burrow.asked)
        assertEquals("ba_2", store.linked.token)

        // From then on the new one is sent, and Burrow is not asked again.
        assertEquals("2.1.3", api().probe().version)
        assertEquals(listOf("ba_1", "ba_2", "ba_2"), sent)
        assertEquals(1, burrow.asked.size)
    }

    @Test
    fun aTokenTheServerStillRefusesIsNotTriedAThirdTime() = runBlocking {
        connect()
        good.clear()
        burrow.afterInvalidate = ok("ba_2") // which the server does not take either
        try {
            api().probe()
            fail("expected a 401")
        } catch (e: ApiException) {
            assertTrue(e.isUnauthorized)
            assertEquals("the server refused the token Burrow gave", e.message)
        }
        assertEquals(listOf("ba_1", "ba_2"), sent)
        assertEquals(listOf("invalidate ba_1"), burrow.asked)
    }

    @Test
    fun aRefusalThatTurnsOutToBeASignOutSaysSo() = runBlocking {
        connect()
        good.clear()
        burrow.afterInvalidate = BurrowSession.SignedOut
        try {
            api().probe()
            fail("expected a 401")
        } catch (e: ApiException) {
            assertEquals(BurrowLink.SIGNED_OUT, e.message)
        }
        assertEquals(listOf<String?>("ba_1"), sent)
        assertEquals(BurrowStatus.SIGNED_OUT, link.status.value)
        assertEquals("", store.linked.token)
    }

    @Test
    fun aRequestWithATokenReplacedMeanwhileIsRetriedWithTheNewOneWithoutAskingBurrow() = runBlocking {
        connect()
        // Another request has had it renewed already.
        assertTrue(link.take(ok("ba_2")))
        assertEquals("ba_2", link.renew("ba_1"))
        assertTrue(burrow.asked.isEmpty())
    }

    @Test
    fun afterARestartTheStoredTokenIsSentWithoutAskingBurrow() = runBlocking {
        good += "ba_1"
        store.linked = Linked(true, appUrl, "ba_1", 1L, "Alex")
        link.use("ba_1")
        assertEquals("2.1.3", api().probe().version)
        assertEquals(listOf<String?>("ba_1"), sent)
        assertTrue(burrow.asked.isEmpty())
    }

    @Test
    fun whatIsStoredDoesNotReplaceWhatBurrowHasSaidSince() = runBlocking {
        connect("ba_2")
        // Prefs telling of an older state arrive late.
        link.use("ba_1")
        link.use("")
        assertEquals("ba_2", link.token())
    }

    @Test
    fun burrowBeingUnableToRenewLeavesTheTokenAndSaysWhy() = runBlocking {
        connect()
        good.clear()
        burrow.afterInvalidate = BurrowSession.Error("Burrow could not be reached (timeout)")
        try {
            api().probe()
            fail("expected a 401")
        } catch (e: ApiException) {
            assertTrue(e.message!!.contains("Burrow could not get another"))
            assertTrue(e.message!!.contains("timeout"))
        }
        assertEquals("ba_1", link.token())
        assertEquals(BurrowStatus.OK, link.status.value)
    }

    @Test
    fun anAppSetUpByHandNeverAsksBurrowForAToken() = runBlocking {
        store.linked = Linked(false, appUrl, "", null, "")
        assertNull(link.renew(""))
        assertTrue(burrow.asked.isEmpty())
    }
}
