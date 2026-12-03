// First-run screen (also reached from Settings > Server > Change…): the
// display name, and one of two ways to say where the tracker is:
//
//   Connect with Burrow   the Burrow app on this phone gives the address
//                         (the tracker behind the portal) and the token,
//                         and the phone reports as whoever is signed in
//                         there. Nothing is typed; the user is asked once,
//                         in Burrow, whether to let Tracker in.
//   By hand               the address of the tracker's own port, where that
//                         is still open (plain HTTP, no login), and a
//                         reachability probe against it, which must answer
//                         like a tracker server with an identity (README
//                         "Server identity"). Finish pins the identity the
//                         probe saw.
//
// Either way the address is the only host the app ever talks to (README
// "Network policy").
package io.github.lopezec007.tracker.ui.setup

import android.app.Activity
import android.content.Intent
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.lopezec007.burrow.client.BurrowSession
import io.github.lopezec007.tracker.data.api.TrackerApi
import io.github.lopezec007.tracker.data.sync.ServerIdentity
import io.github.lopezec007.tracker.prefs.AppPrefs
import io.github.lopezec007.tracker.ui.TrackerViewModel
import io.github.lopezec007.tracker.ui.theme.LocalPalette
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import okhttp3.HttpUrl
import java.io.IOException

/** Where the reachability probe stands. */
private sealed class Probe {
    object Idle : Probe()
    object Running : Probe()
    /** No answer at all (no network, tunnel down, wrong host). */
    data class Unreachable(val address: String) : Probe()
    /** Something answered, but not like a tracker server. */
    data class Failed(val message: String) : Probe()
    data class Found(val version: String, val serverId: String) : Probe()
}

/** Where "Connect with Burrow" stands. */
private sealed class Link {
    object Idle : Link()
    object Asking : Link()
    /** The Burrow app is not on the phone. */
    object NotInstalled : Link()
    /** The user came back from Burrow without having let Tracker in. */
    object Declined : Link()
    data class Failed(val message: String) : Link()
}

/** The stored base URL as something short to type: no "http://", no trailing slash. */
private fun displayAddress(stored: String): String =
    stored.trim().trimEnd('/').removePrefix("http://")

@Composable
fun SetupScreen(vm: TrackerViewModel, onDone: () -> Unit) {
    val prefs by vm.prefs.collectAsStateWithLifecycle()
    val p = prefs ?: return
    val scope = rememberCoroutineScope()

    // The form starts from what was typed before; what Burrow gave is not
    // something to type.
    var address by remember { mutableStateOf(if (p.viaBurrow) "" else displayAddress(p.serverUrl)) }
    var name by remember { mutableStateOf(p.name) }
    var parseError by remember { mutableStateOf<String?>(null) }
    var url by remember { mutableStateOf<HttpUrl?>(null) }
    var probe by remember { mutableStateOf<Probe>(Probe.Idle) }

    val nameOk = AppPrefs.cleanName(name).isNotBlank()

    var link by remember { mutableStateOf<Link>(Link.Idle) }
    // By hand is folded away until asked for, unless that is how the app is set up now.
    var byHand by remember { mutableStateOf(p.serverUrl.isNotBlank() && !p.viaBurrow) }

    /**
     * Asks Burrow. When it has nobody signed in, or has not been told to
     * let Tracker in, its own screen is opened for that with [open]; null
     * once that has been done: coming back from it without a yes is the
     * user's no.
     */
    fun askBurrow(open: ((Intent) -> Unit)?) {
        link = Link.Asking
        scope.launch {
            link = when (val s = vm.connectBurrow(name)) {
                is BurrowSession.Ok -> {
                    onDone()
                    Link.Idle
                }
                BurrowSession.NotInstalled -> Link.NotInstalled
                BurrowSession.SignedOut, BurrowSession.NotConnected -> {
                    val intent = if (open != null) vm.burrowConnectIntent() else null
                    if (intent != null && open != null) {
                        open(intent)
                        Link.Asking
                    } else {
                        Link.Declined
                    }
                }
                is BurrowSession.Error -> Link.Failed(s.message)
            }
        }
    }
    // Started for a result: that is how Burrow knows which app is asking.
    val burrowScreen = rememberLauncherForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
        if (result.resultCode == Activity.RESULT_OK) askBurrow(null) else link = Link.Declined
    }

    fun connect() {
        val parsed = TrackerApi.parseBaseUrl(address)
        if (parsed == null) {
            parseError = "That does not look like a server address"
            return
        }
        parseError = null
        url = parsed
        probe = Probe.Running
        scope.launch {
            val result = withContext(Dispatchers.IO) {
                try {
                    val v = TrackerApi(parsed).probe()
                    if (ServerIdentity.isTracker(v)) Probe.Found(v.version, v.server_id) else Probe.Failed(ServerIdentity.NOT_A_TRACKER)
                } catch (e: CancellationException) {
                    throw e
                } catch (e: IOException) {
                    val port = if (parsed.port != HttpUrl.defaultPort(parsed.scheme)) ":${parsed.port}" else ""
                    Probe.Unreachable(parsed.host + port)
                } catch (e: Exception) {
                    Probe.Failed("that address does not answer like a tracker server: ${e.message ?: e}")
                }
            }
            probe = result
        }
    }

    fun finish() {
        val u = url ?: return
        if (!nameOk) return
        vm.setName(name)
        // Pin what the probe saw; "Use anyway" pins nothing (the first successful probe will).
        vm.setServer(u.toString(), (probe as? Probe.Found)?.serverId ?: "")
        onDone()
    }

    Box(
        modifier = Modifier
            .fillMaxSize()
            .safeDrawingPadding()
            .imePadding(),
        contentAlignment = Alignment.Center,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(24.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Text("Tracker", style = MaterialTheme.typography.headlineMedium)
            Spacer(Modifier.height(8.dp))
            Text(
                if (p.viaBurrow) {
                    "Connected through Burrow" + (if (p.burrowUser.isNotBlank()) " as ${p.burrowUser}" else "") +
                        ". Connecting again takes over whoever is signed in there now."
                } else {
                    "The Burrow app on this phone knows where your tracker is and who you are. " +
                        "Sign in there once, and there is no address to type here."
                },
                style = MaterialTheme.typography.bodyMedium,
                textAlign = TextAlign.Center,
            )
            Spacer(Modifier.height(16.dp))
            OutlinedTextField(
                value = name,
                onValueChange = { name = it.take(AppPrefs.NAME_MAX) },
                label = { Text("Your name") },
                singleLine = true,
                supportingText = {
                    Text(
                        "The label of this phone on everyone's map. It can be changed later; the phone keeps its identity. " +
                            "Left empty, Burrow's name for you is used.",
                    )
                },
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Text, imeAction = ImeAction.Done),
                modifier = Modifier.fillMaxWidth(),
            )
            Spacer(Modifier.height(12.dp))
            Button(
                onClick = { askBurrow { burrowScreen.launch(it) } },
                enabled = link != Link.Asking && probe !is Probe.Running,
                modifier = Modifier.fillMaxWidth(),
            ) { Text(if (p.viaBurrow) "Connect with Burrow again" else "Connect with Burrow") }
            when (val l = link) {
                Link.Idle -> {}
                Link.Asking -> {
                    Spacer(Modifier.height(12.dp))
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        CircularProgressIndicator(modifier = Modifier.width(20.dp).height(20.dp), strokeWidth = 2.dp)
                        Spacer(Modifier.width(12.dp))
                        Text("Asking Burrow…", style = MaterialTheme.typography.bodyMedium)
                    }
                }
                else -> {
                    Spacer(Modifier.height(12.dp))
                    Text(
                        when (l) {
                            Link.NotInstalled -> "The Burrow app is not on this phone. Install it and sign in there, or set the server up by hand below."
                            Link.Declined -> "Burrow did not let Tracker in. Connect again and choose Allow there, or set the server up by hand below."
                            is Link.Failed -> "Burrow could not say just now: ${l.message}"
                            else -> ""
                        },
                        color = MaterialTheme.colorScheme.error,
                        style = MaterialTheme.typography.bodyMedium,
                        textAlign = TextAlign.Center,
                    )
                }
            }
            Spacer(Modifier.height(20.dp))
            HorizontalDivider()
            if (!byHand) {
                Spacer(Modifier.height(4.dp))
                TextButton(onClick = { byHand = true }) { Text("Set the server up by hand instead") }
                return@Column
            }
            Spacer(Modifier.height(16.dp))
            Text("By hand", style = MaterialTheme.typography.titleMedium)
            Spacer(Modifier.height(8.dp))
            Text(
                "For a tracker whose own port is still open (no login): enter its address. " +
                    "Examples: 10.8.0.1:8081 or tracker.lan:8081",
                style = MaterialTheme.typography.bodyMedium,
                textAlign = TextAlign.Center,
            )
            Spacer(Modifier.height(16.dp))
            OutlinedTextField(
                value = address,
                onValueChange = {
                    address = it
                    parseError = null
                    if (probe !is Probe.Running) probe = Probe.Idle
                },
                label = { Text("Server address") },
                placeholder = { Text("host:port") },
                singleLine = true,
                isError = parseError != null,
                supportingText = { Text(parseError ?: "The app only ever talks to this address.") },
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, imeAction = ImeAction.Go),
                keyboardActions = KeyboardActions(onGo = { connect() }),
                enabled = probe !is Probe.Running && link != Link.Asking,
                modifier = Modifier.fillMaxWidth(),
            )
            Spacer(Modifier.height(12.dp))

            when (val s = probe) {
                Probe.Idle -> {
                    OutlinedButton(onClick = { connect() }, enabled = address.isNotBlank() && link != Link.Asking) { Text("Connect") }
                }
                Probe.Running -> {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        CircularProgressIndicator(modifier = Modifier.width(20.dp).height(20.dp), strokeWidth = 2.dp)
                        Spacer(Modifier.width(12.dp))
                        Text("Looking for the server…", style = MaterialTheme.typography.bodyMedium)
                    }
                }
                is Probe.Unreachable -> {
                    Text(
                        "Cannot reach the server at ${s.address} (is the tunnel up?)",
                        color = MaterialTheme.colorScheme.error,
                        style = MaterialTheme.typography.bodyMedium,
                        textAlign = TextAlign.Center,
                    )
                    Spacer(Modifier.height(12.dp))
                    Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                        OutlinedButton(onClick = { connect() }) { Text("Retry") }
                        Button(onClick = { finish() }, enabled = nameOk) { Text("Use anyway") }
                    }
                    Spacer(Modifier.height(8.dp))
                    Text(
                        "Fixes are queued on the phone and sent once the server can be reached.",
                        style = MaterialTheme.typography.bodySmall,
                        color = LocalPalette.current.subtle,
                        textAlign = TextAlign.Center,
                    )
                }
                is Probe.Failed -> {
                    Text(
                        s.message.replaceFirstChar { it.uppercase() },
                        color = MaterialTheme.colorScheme.error,
                        style = MaterialTheme.typography.bodyMedium,
                        textAlign = TextAlign.Center,
                    )
                    Spacer(Modifier.height(12.dp))
                    Button(onClick = { connect() }) { Text("Retry") }
                }
                is Probe.Found -> {
                    Text(
                        "Tracker ${s.version.ifBlank { "?" }} found",
                        style = MaterialTheme.typography.titleMedium,
                        color = MaterialTheme.colorScheme.primary,
                    )
                    Text(
                        "Server identity ${ServerIdentity.shortId(s.serverId)}… will be remembered; a different server at this address is never sent anything.",
                        style = MaterialTheme.typography.bodySmall,
                        color = LocalPalette.current.subtle,
                        textAlign = TextAlign.Center,
                    )
                    Spacer(Modifier.height(16.dp))
                    Button(onClick = { finish() }, enabled = nameOk, modifier = Modifier.fillMaxWidth()) { Text("Finish") }
                    if (!nameOk) {
                        Spacer(Modifier.height(4.dp))
                        Text("Enter a name first.", style = MaterialTheme.typography.bodySmall, color = LocalPalette.current.subtle)
                    }
                }
            }
        }
    }
}
