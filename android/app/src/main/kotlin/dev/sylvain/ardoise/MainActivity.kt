package dev.sylvain.ardoise

import android.content.ActivityNotFoundException
import android.content.Intent
import android.content.pm.ApplicationInfo
import android.net.Uri
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.ListItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.dynamicDarkColorScheme
import androidx.compose.material3.dynamicLightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONException
import java.io.IOException

class MainActivity : ComponentActivity() {
    // Le retour du navigateur après la connexion chez le fournisseur d'identité.
    private val redirect = mutableStateOf<Uri?>(null)

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        // À la création seulement : après une rotation, le même retour ne doit pas être rejoué.
        if (savedInstanceState == null) redirect.value = intent?.data
        val session = Session(applicationContext)
        setContent {
            val context = LocalContext.current
            val colors = if (isSystemInDarkTheme()) dynamicDarkColorScheme(context) else dynamicLightColorScheme(context)
            MaterialTheme(colorScheme = colors) {
                App(session, redirect.value) { redirect.value = null }
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        redirect.value = intent.data
    }
}

/** Le message à montrer pour une erreur d'appel au serveur. */
private fun errorText(e: Throwable): Int = when {
    e is ApiException && e.status == 401 -> R.string.error_token
    e is ApiException && e.status == 429 -> R.string.error_too_many
    e is ApiException || e is JSONException -> R.string.error_not_ardoise
    e is IOException -> R.string.error_network
    else -> R.string.error_network
}

private suspend fun <T> io(block: () -> T): Result<T> = withContext(Dispatchers.IO) { runCatching(block) }

@Composable
private fun App(session: Session, redirect: Uri?, redirectDone: () -> Unit) {
    var server by remember { mutableStateOf(session.server) }
    var token by remember { mutableStateOf(session.token) }
    val s = server
    val t = token
    if (s != null && t != null) {
        Projects(Api(s, t)) {
            session.clear()
            token = null
        }
    } else {
        // Faux : le coffre du téléphone a refusé d'enregistrer le jeton, la personne reste sur la connexion.
        Login(session, redirect, redirectDone) { newServer, newToken ->
            runCatching { session.save(newServer, newToken) }.onSuccess {
                server = newServer
                token = newToken
            }.isSuccess
        }
    }
}

@Composable
private fun Loading() {
    val label = stringResource(R.string.loading)
    LinearProgressIndicator(
        Modifier.fillMaxWidth().semantics {
            contentDescription = label
            liveRegion = LiveRegionMode.Polite
        },
    )
}

@Composable
private fun ErrorLine(error: Int) {
    if (error != 0) {
        Text(
            stringResource(error),
            color = MaterialTheme.colorScheme.error,
            modifier = Modifier.semantics { liveRegion = LiveRegionMode.Polite },
        )
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun Login(session: Session, redirect: Uri?, redirectDone: () -> Unit, onDone: (String, String) -> Boolean) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    // Le HTTP en clair : seulement la version d'essai, vers le poste qui lance l'émulateur.
    val debuggable = context.applicationInfo.flags and ApplicationInfo.FLAG_DEBUGGABLE != 0
    val allowHttp = { host: String -> debuggable && (host == "10.0.2.2" || host == "localhost") }

    var input by rememberSaveable { mutableStateOf(session.server.orEmpty()) }
    var server by rememberSaveable { mutableStateOf<String?>(null) } // choisi : on montre les moyens de connexion
    var oidcIssuer by rememberSaveable { mutableStateOf<String?>(null) }
    var oidcClient by rememberSaveable { mutableStateOf<String?>(null) }
    var webLogin by rememberSaveable { mutableStateOf<String?>(null) }
    var password by remember { mutableStateOf("") } // un secret : jamais dans l'état sauvegardé
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableIntStateOf(0) }

    fun tryToken(target: String, candidate: String) {
        busy = true
        error = 0
        scope.launch {
            io { Api(target, candidate).me() }
                .onSuccess { if (!onDone(target, candidate)) error = R.string.error_storage }
                .onFailure { error = errorText(it) }
            busy = false
        }
    }

    // Retour du navigateur : le code part au serveur, qui l'échange contre un jeton Ardoise.
    LaunchedEffect(redirect) {
        if (redirect == null) return@LaunchedEffect
        redirectDone()
        val pending = session.pending ?: return@LaunchedEffect // déjà traité ou jamais demandé
        // N'importe quelle page peut ouvrir cette adresse : un retour qui ne porte pas notre état est ignoré,
        // sans toucher à la connexion en cours.
        val site = redirect.path == "/site" // retour de la page « Connecter l'appli » du site, sinon du fournisseur
        if ((!site && redirect.path != "/oidc") || redirect.getQueryParameter("state") != pending.state) return@LaunchedEffect
        session.pending = null
        val code = redirect.getQueryParameter("code")
        if (code == null) {
            error = R.string.error_oidc // refus ou abandon chez le fournisseur
            return@LaunchedEffect
        }
        busy = true
        // Dans scope et non ici : redirectDone() vient de changer la clé de cet effet, qui est annulé.
        scope.launch {
            io {
                val api = Api(pending.server)
                if (site) api.exchangeSite(code, pending.verifier) else api.exchangeOidc(code, pending.verifier, Build.MODEL.orEmpty())
            }
                .onSuccess { if (!onDone(pending.server, it)) error = R.string.error_storage }
                .onFailure { error = if (it is ApiException && it.status == 429) R.string.error_too_many else R.string.error_oidc }
            busy = false
        }
    }

    Scaffold(topBar = { TopAppBar(title = { Text(stringResource(R.string.app_name)) }) }) { padding ->
        Column(
            Modifier.padding(padding).imePadding().fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            if (busy) Loading()
            val chosen = server
            if (chosen == null) {
                fun next() {
                    val entry = parseEntry(input, allowHttp)
                    if (entry == null) {
                        error = R.string.error_server
                    } else if (entry.guestToken != null) {
                        tryToken(entry.server, entry.guestToken)
                    } else {
                        busy = true
                        error = 0
                        scope.launch {
                            io { Api(entry.server).auth() }
                                .onSuccess {
                                    oidcIssuer = it.first?.issuer
                                    oidcClient = it.first?.clientId
                                    webLogin = it.second
                                    server = entry.server
                                }
                                .onFailure { error = errorText(it) }
                            busy = false
                        }
                    }
                }
                OutlinedTextField(
                    value = input,
                    onValueChange = { input = it },
                    label = { Text(stringResource(R.string.server_label)) },
                    placeholder = { Text(stringResource(R.string.server_hint)) },
                    supportingText = { Text(stringResource(R.string.server_or_link_help)) },
                    singleLine = true,
                    enabled = !busy,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, imeAction = ImeAction.Go),
                    keyboardActions = KeyboardActions(onGo = { next() }),
                    modifier = Modifier.fillMaxWidth(),
                )
                ErrorLine(error)
                Button(onClick = { next() }, enabled = !busy, modifier = Modifier.fillMaxWidth()) {
                    Text(stringResource(R.string.continue_button))
                }
            } else {
                Text(
                    stringResource(R.string.login_title, chosen.substringAfter("://")),
                    style = MaterialTheme.typography.titleMedium,
                    modifier = Modifier.semantics { heading() },
                )
                ErrorLine(error)
                val issuer = oidcIssuer
                val client = oidcClient
                if (issuer != null && client != null) {
                    Button(
                        onClick = {
                            busy = true
                            error = 0
                            scope.launch {
                                io { Api(chosen).authorizationEndpoint(issuer) }
                                    .onSuccess { endpoint ->
                                        val pending = Pending(chosen, randomUrlSafe(), randomUrlSafe())
                                        session.pending = pending
                                        val url = authorizeUrl(endpoint, client, pending.state, pkceChallenge(pending.verifier))
                                        try {
                                            context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url)))
                                        } catch (_: ActivityNotFoundException) {
                                            session.pending = null
                                            error = R.string.error_no_browser
                                        }
                                    }
                                    .onFailure { error = errorText(it) }
                                busy = false
                            }
                        },
                        enabled = !busy,
                        modifier = Modifier.fillMaxWidth(),
                    ) { Text(stringResource(R.string.login_oidc)) }
                    Text(stringResource(R.string.login_oidc_help), style = MaterialTheme.typography.bodySmall)
                    HorizontalDivider()
                }
                val web = webLogin
                // Avec un fournisseur d'identité, le bouton du dessus fait déjà la même chose.
                if (web != null && issuer == null) {
                    Button(
                        onClick = {
                            error = 0
                            val pending = Pending(chosen, randomUrlSafe(), randomUrlSafe())
                            session.pending = pending
                            val url = webLoginUrl(chosen, web, pending.state, pkceChallenge(pending.verifier), Build.MODEL.orEmpty())
                            try {
                                context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url)))
                            } catch (_: ActivityNotFoundException) {
                                session.pending = null
                                error = R.string.error_no_browser
                            }
                        },
                        enabled = !busy,
                        modifier = Modifier.fillMaxWidth(),
                    ) { Text(stringResource(R.string.login_web)) }
                    Text(stringResource(R.string.login_web_help), style = MaterialTheme.typography.bodySmall)
                    HorizontalDivider()
                }
                OutlinedTextField(
                    value = password,
                    onValueChange = { password = it.trim() },
                    label = { Text(stringResource(R.string.login_password_label)) },
                    supportingText = { Text(stringResource(R.string.login_password_help)) },
                    singleLine = true,
                    enabled = !busy,
                    visualTransformation = PasswordVisualTransformation(),
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password, imeAction = ImeAction.Go),
                    keyboardActions = KeyboardActions(onGo = { if (password.isNotEmpty()) tryToken(chosen, password) }),
                    modifier = Modifier.fillMaxWidth(),
                )
                OutlinedButton(
                    onClick = { tryToken(chosen, password) },
                    enabled = !busy && password.isNotEmpty(),
                    modifier = Modifier.fillMaxWidth(),
                ) { Text(stringResource(R.string.login_password_button)) }
                TextButton(onClick = { server = null; password = ""; error = 0 }, enabled = !busy) {
                    Text(stringResource(R.string.change_server))
                }
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun Projects(api: Api, onLogout: () -> Unit) {
    var projects by remember { mutableStateOf<List<Project>?>(null) }
    var me by remember { mutableStateOf<Me?>(null) }
    var error by remember { mutableIntStateOf(0) }
    var reload by remember { mutableIntStateOf(0) }
    var busy by remember { mutableStateOf(true) }
    val scope = rememberCoroutineScope()

    LaunchedEffect(reload) {
        busy = true
        io { api.me() to api.projects() }
            .onSuccess { (who, list) ->
                me = who
                projects = list
                error = 0
            }
            .onFailure {
                // Jeton retiré sur le serveur (lien supprimé, mot de passe d'appli révoqué) : retour à la connexion.
                if (it is ApiException && it.status == 401) onLogout() else error = errorText(it)
            }
        busy = false
    }

    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text(stringResource(R.string.projects_title)) },
                actions = {
                    TextButton(onClick = { reload++ }, enabled = !busy) { Text(stringResource(R.string.refresh)) }
                    TextButton(
                        onClick = {
                            busy = true
                            // Le jeton est aussi retiré du serveur ; hors ligne, seul le téléphone l'oublie.
                            scope.launch {
                                io { api.revoke() }
                                onLogout()
                            }
                        },
                        enabled = !busy,
                    ) { Text(stringResource(R.string.logout)) }
                },
            )
        },
    ) { padding ->
        LazyColumn(Modifier.padding(padding).fillMaxSize(), contentPadding = PaddingValues(bottom = 16.dp)) {
            if (busy) item { Loading() }
            if (error != 0) item { Column(Modifier.padding(16.dp)) { ErrorLine(error) } }
            me?.let { who ->
                item {
                    Text(
                        stringResource(R.string.signed_in_as, who.name ?: stringResource(R.string.guest)),
                        style = MaterialTheme.typography.bodySmall,
                        modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp),
                    )
                }
            }
            val list = projects
            if (list != null && list.isEmpty()) {
                item { Text(stringResource(R.string.projects_empty), Modifier.padding(16.dp)) }
            }
            items(list.orEmpty(), key = { it.id }) { p ->
                ListItem(
                    headlineContent = { Text(p.name) },
                    supportingContent = if (p.archived) ({ Text(stringResource(R.string.project_archived)) }) else null,
                )
                HorizontalDivider()
            }
        }
    }
}
