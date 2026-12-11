package dev.sylvain.ardoise

import android.content.ActivityNotFoundException
import android.content.Intent
import android.content.pm.ApplicationInfo
import android.net.Uri
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.SystemBarStyle
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.clickable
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
import androidx.compose.material3.AlertDialog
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
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.pluralStringResource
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

    // Un fichier partagé par une autre appli, en attente d'une dépense à laquelle le joindre.
    private val shared = mutableStateOf<Uri?>(null)

    private fun read(intent: Intent?) {
        if (intent?.action != Intent.ACTION_SEND) return run { redirect.value = intent?.data }
        // Un fichier prêté par une autre appli seulement : ni chemin de fichier, ni fichier de cette appli-ci.
        shared.value = intent.getParcelableExtra(Intent.EXTRA_STREAM, Uri::class.java)
            ?.takeIf { it.scheme == "content" && it.authority?.startsWith(packageName) != true }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        // La barre du haut est une ardoise sombre dans les deux modes : icônes d'état claires.
        enableEdgeToEdge(statusBarStyle = SystemBarStyle.dark(android.graphics.Color.TRANSPARENT))
        // À la création seulement : après une rotation, le même retour ne doit pas être rejoué.
        if (savedInstanceState == null) read(intent) else shared.value = savedInstanceState.getParcelable("shared", Uri::class.java)
        val session = Session(applicationContext)
        val base = Base.get(applicationContext)
        setContent {
            ArdoiseTheme {
                App(session, base, redirect.value, { redirect.value = null }, shared.value) { shared.value = null }
            }
        }
    }

    // Le fichier reçu survit à une rotation, et à l'activité tuée pendant que l'appareil photo est devant.
    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        outState.putParcelable("shared", shared.value)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        read(intent)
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
private fun App(session: Session, base: Base, redirect: Uri?, redirectDone: () -> Unit, shared: Uri?, sharedDone: () -> Unit) {
    var server by remember { mutableStateOf(session.server) }
    var token by remember { mutableStateOf(session.token) }
    val s = server
    val t = token
    // On arrive sur le dernier projet ouvert ; « Retour » mène à la liste.
    var open by rememberSaveable { mutableStateOf(session.lastProject) }
    val pid = open
    // Le bouton « Appli » d'une notification ntfy : dev.sylvain.ardoise:/p/<projet>. Retenu à part : hors
    // connexion, le retour du navigateur remplace ce lien avant que le projet ne puisse s'ouvrir.
    var wanted by rememberSaveable { mutableStateOf<String?>(null) }
    LaunchedEffect(redirect) {
        if (redirect?.path?.startsWith("/p/") == true) {
            wanted = redirect.lastPathSegment
            redirectDone()
        }
    }
    if (s != null && t != null) {
        val api = remember(s, t) { Api(s, t) }
        LaunchedEffect(wanted) {
            wanted?.let { session.lastProject = it; open = it; wanted = null }
        }
        // Jeton retiré sur le serveur : retour à la connexion, la copie du téléphone et ses saisies en attente restent.
        val lost = {
            session.clear()
            session.lastProject = null
            open = null
            token = null
        }
        if (pid != null) {
            // key : une notification peut changer de projet sans repasser par la liste ; l'écran repart de zéro.
            key(pid) {
                ProjectScreen(api, base, pid, session.who, session.guestMember, shared, sharedDone, onBack = { open = null }, onGone = { session.lastProject = null; open = null }, onSessionLost = lost)
            }
        } else {
            Projects(api, base, shared != null, onOpen = { session.lastProject = it; open = it }, onSessionLost = lost) {
                session.clear()
                session.lastProject = null // la copie du téléphone vient d'être effacée par l'écran
                token = null
            }
        }
    } else {
        // Faux : le coffre du téléphone a refusé d'enregistrer le jeton, la personne reste sur la connexion.
        Login(session, redirect, redirectDone) { newServer, newToken, me ->
            io {
                // La copie et ses saisies en attente ne servent qu'au même compte du même serveur (jeton
                // révoqué puis reconnexion) ; pour tout autre, et pour un invité, elles sont effacées.
                val who = if (me.guest) null else me.name
                if (newServer != session.server || who == null || who != session.who) {
                    base.clear()
                    session.lastProject = null // le dernier projet d'un autre compte ne se rouvre pas
                }
                session.save(newServer, newToken)
                session.who = who
                session.guestMember = if (me.guest) me.memberId else 0
            }.onSuccess {
                open = session.lastProject
                server = newServer
                token = newToken
            }.isSuccess
        }
    }
}

@Composable
internal fun Loading() {
    val label = stringResource(R.string.loading)
    LinearProgressIndicator(
        Modifier.fillMaxWidth().semantics {
            contentDescription = label
            liveRegion = LiveRegionMode.Polite
        },
    )
}

@Composable
internal fun ErrorLine(error: Int) {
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
private fun Login(session: Session, redirect: Uri?, redirectDone: () -> Unit, onDone: suspend (String, String, Me) -> Boolean) {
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
                .onSuccess { if (!onDone(target, candidate, it)) error = R.string.error_storage }
                .onFailure { error = errorText(it) }
            busy = false
        }
    }

    // Retour du navigateur : le code part au serveur, qui l'échange contre un jeton Ardoise.
    LaunchedEffect(redirect) {
        // Le lien d'une notification n'est pas un retour de connexion : App le retient.
        if (redirect == null || redirect.path?.startsWith("/p/") == true) return@LaunchedEffect
        redirectDone()
        val pending = session.pending ?: return@LaunchedEffect // déjà traité ou jamais demandé
        // N'importe quelle page peut ouvrir cette adresse : un retour qui ne porte pas notre état est ignoré,
        // sans toucher à la connexion en cours.
        val site = pending.site // retour de la page « Connecter l'appli » du site, sinon du fournisseur
        if (redirect.path != (if (site) "/site" else "/oidc") || redirect.getQueryParameter("state") != pending.state) return@LaunchedEffect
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
                val got = if (site) api.exchangeSite(code, pending.verifier) else api.exchangeOidc(code, pending.verifier, Build.MODEL.orEmpty())
                got to Api(pending.server, got).me()
            }
                .onSuccess { (got, me) -> if (!onDone(pending.server, got, me)) error = R.string.error_storage }
                .onFailure { error = if (it is ApiException && it.status == 429) R.string.error_too_many else R.string.error_oidc }
            busy = false
        }
    }

    Scaffold(topBar = { BoardBar(stringResource(R.string.app_name)) }) { padding ->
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
                            val pending = Pending(chosen, randomUrlSafe(), randomUrlSafe(), site = true)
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
private fun Projects(api: Api, base: Base, shared: Boolean, onOpen: (String) -> Unit, onSessionLost: () -> Unit, onLogout: () -> Unit) {
    var projects by remember { mutableStateOf<List<Project>?>(null) }
    var me by remember { mutableStateOf<Me?>(null) }
    var error by remember { mutableIntStateOf(0) }
    var reload by remember { mutableIntStateOf(0) }
    var busy by remember { mutableStateOf(true) }
    val scope = rememberCoroutineScope()
    var notRevoked by remember { mutableStateOf(false) }
    var losing by remember { mutableIntStateOf(0) } // saisies pas encore envoyées qu'une déconnexion effacerait
    var creating by remember { mutableStateOf(false) }

    if (creating) {
        var name by remember { mutableStateOf("") }
        AlertDialog(
            onDismissRequest = { creating = false },
            title = { Text(stringResource(R.string.project_new)) },
            text = { OutlinedTextField(name, { name = it }, label = { Text(stringResource(R.string.project_name)) }, singleLine = true) },
            confirmButton = {
                TextButton(enabled = name.isNotBlank() && !busy, onClick = {
                    creating = false
                    busy = true
                    scope.launch {
                        // La copie du téléphone apprend le nouveau projet avant que son écran ne s'ouvre.
                        io { api.createProject(name.trim()) }.fold({ p ->
                            // Projet créé mais liste illisible : recharger la liste plutôt que d'annoncer un échec.
                            io { base.saveProjects(api.projects()) }.fold({ onOpen(p.id) }, { busy = false; reload++ })
                        }, { e ->
                            busy = false
                            if (e is ApiException && e.status == 401) onSessionLost() else error = errorText(e)
                        })
                    }
                }) { Text(stringResource(R.string.project_create)) }
            },
            dismissButton = { TextButton(onClick = { creating = false }) { Text(stringResource(R.string.cancel)) } },
        )
    }

    fun logout() {
        busy = true
        scope.launch {
            // 401 : le jeton était déjà retiré. Autre échec : il reste valable, il faut le dire.
            val e = io { api.revoke() }.exceptionOrNull()
            io { base.clear() } // se déconnecter efface la copie du téléphone
            if (e == null || (e is ApiException && e.status == 401)) onLogout() else notRevoked = true
        }
    }

    if (losing > 0) {
        AlertDialog(
            onDismissRequest = { losing = 0 },
            confirmButton = { TextButton(onClick = { losing = 0; logout() }) { Text(stringResource(R.string.logout)) } },
            dismissButton = { TextButton(onClick = { losing = 0 }) { Text(stringResource(R.string.cancel)) } },
            text = { Text(pluralStringResource(R.plurals.logout_loses, losing, losing)) },
        )
    }

    if (notRevoked) {
        AlertDialog(
            onDismissRequest = onLogout,
            confirmButton = { TextButton(onClick = onLogout) { Text(stringResource(R.string.ok)) } },
            title = { Text(stringResource(R.string.logout_local_title)) },
            text = { Text(stringResource(R.string.logout_local_text)) },
        )
    }

    LaunchedEffect(reload) {
        busy = true
        io { base.projects() }.onSuccess { if (projects == null && it.isNotEmpty()) projects = it } // la copie d'abord
        io { api.me() to api.projects().also(base::saveProjects) }
            .onSuccess { (who, _) ->
                me = who
                error = 0
            }
            .onFailure {
                if (it is ApiException && it.status == 401) return@LaunchedEffect onSessionLost()
                error = if (it is IOException && projects != null) R.string.offline_copy else errorText(it)
            }
        io { base.projects() }.onSuccess { if (error == 0 || it.isNotEmpty()) projects = it }
        busy = false
    }

    Scaffold(
        topBar = {
            BoardBar(stringResource(R.string.projects_title), actions = {
                    TextButton(onClick = { reload++ }, enabled = !busy) { Text(stringResource(R.string.refresh)) }
                    TextButton(
                        onClick = {
                            scope.launch {
                                val n = io { base.waitingCount() }.getOrDefault(0)
                                if (n > 0) losing = n else logout()
                            }
                        },
                        enabled = !busy,
                    ) { Text(stringResource(R.string.logout)) }
            })
        },
    ) { padding ->
        LazyColumn(Modifier.padding(padding).fillMaxSize(), contentPadding = PaddingValues(bottom = 16.dp)) {
            if (busy) item { Loading() }
            if (shared) item { Text(stringResource(R.string.piece_shared), Modifier.padding(16.dp)) }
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
                    modifier = Modifier.clickable { onOpen(p.id) },
                    headlineContent = { Text(p.name) },
                    supportingContent = if (p.archived) ({ Text(stringResource(R.string.project_archived)) }) else null,
                )
                HorizontalDivider()
            }
            // Un invité n'a que le projet de son lien.
            if (me?.guest == false) {
                item { TextButton(onClick = { creating = true }, modifier = Modifier.padding(horizontal = 4.dp)) { Text(stringResource(R.string.project_new)) } }
            }
        }
    }
}
