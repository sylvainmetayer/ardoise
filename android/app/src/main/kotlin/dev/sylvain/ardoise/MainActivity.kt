package dev.sylvain.ardoise

import android.Manifest
import android.content.ActivityNotFoundException
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ApplicationInfo
import android.net.Uri
import android.app.LocaleManager
import android.os.Build
import android.hardware.biometrics.BiometricManager
import android.hardware.biometrics.BiometricPrompt
import android.os.Bundle
import android.os.LocaleList
import android.os.CancellationSignal
import android.os.SystemClock
import androidx.activity.ComponentActivity
import androidx.activity.compose.BackHandler
import androidx.activity.compose.LocalActivity
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.activity.compose.setContent
import androidx.activity.SystemBarStyle
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.material3.FilterChip
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.toggleable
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
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import androidx.lifecycle.ViewModel
import androidx.lifecycle.ViewModelProvider
import androidx.lifecycle.ViewModelStore
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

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

    internal val session by lazy { Session(applicationContext) }

    // Le verrou : l'appli demande l'empreinte ou le code du téléphone à l'ouverture, et au retour après une absence.
    private val locked = mutableStateOf(false)

    override fun onStart() {
        super.onStart()
        // Un aller-retour court (appareil photo, choix d'un fichier, rotation) ne redemande rien.
        if (session.lock && (!unlocked || SystemClock.elapsedRealtime() - leftAt > 60_000)) {
            unlocked = false
            locked.value = true
        }
    }

    override fun onStop() {
        super.onStop()
        leftAt = SystemClock.elapsedRealtime()
    }

    /** Demande l'empreinte ou le code du téléphone. failed : le téléphone n'a aucun verrouillage d'écran. */
    private fun authenticate(done: () -> Unit, failed: () -> Unit) {
        val allowed = BiometricManager.Authenticators.BIOMETRIC_WEAK or BiometricManager.Authenticators.DEVICE_CREDENTIAL
        if (getSystemService(BiometricManager::class.java).canAuthenticate(allowed) != BiometricManager.BIOMETRIC_SUCCESS) return failed()
        asking.cancel() // une seule demande à la fois
        asking = CancellationSignal()
        BiometricPrompt.Builder(this)
            .setTitle(getString(R.string.app_name))
            .setAllowedAuthenticators(allowed)
            .build()
            .authenticate(asking, mainExecutor, object : BiometricPrompt.AuthenticationCallback() {
                override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) = done()
                override fun onAuthenticationError(code: Int, message: CharSequence) {
                    if (code == BiometricPrompt.BIOMETRIC_ERROR_NO_DEVICE_CREDENTIAL) failed()
                }
            })
    }

    private var asking = CancellationSignal()

    // Une rotation pendant la demande : l'activité suivante posera la sienne.
    override fun onDestroy() {
        asking.cancel()
        super.onDestroy()
    }

    private fun unlock() {
        val open = { unlocked = true; locked.value = false }
        // Le verrouillage d'écran a été retiré du téléphone depuis : rien ne peut plus être demandé.
        authenticate(open, open)
    }

    /** Le verrou ne s'active qu'après une vérification réussie ; failed : le téléphone n'a aucun verrouillage d'écran. */
    internal fun setLock(on: Boolean, done: () -> Unit, failed: () -> Unit) {
        val apply = {
            session.lock = on
            unlocked = true
            setRecentsScreenshotEnabled(!on) // pas de soldes dans l'aperçu des applis récentes
            Widget.refresh(applicationContext) // le widget masque ou remontre le solde
            done()
        }
        if (on) authenticate(apply, failed) else apply()
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setRecentsScreenshotEnabled(!session.lock)
        Envoi.schedulePeriodic(applicationContext)
        // La barre du haut est une ardoise sombre dans les deux modes : icônes d'état claires.
        enableEdgeToEdge(statusBarStyle = SystemBarStyle.dark(android.graphics.Color.TRANSPARENT))
        // À la création seulement : après une rotation, le même retour ne doit pas être rejoué.
        if (savedInstanceState == null) read(intent) else shared.value = savedInstanceState.getParcelable("shared", Uri::class.java)
        val base = Base.get(applicationContext)
        setContent {
            ArdoiseTheme {
                // Verrouillée, l'appli sort de l'écran mais garde ce que ses écrans sauvegardent (formulaire, recherche, filtres).
                val holder = rememberSaveableStateHolder()
                if (locked.value) Locked(::unlock)
                else holder.SaveableStateProvider("appli") { App(session, base, redirect.value, { redirect.value = null }, shared.value) { shared.value = null } }
            }
        }
    }

    private companion object {
        // Pour le processus : une rotation ne reverrouille pas, un processus tué si.
        var unlocked = false
        var leftAt = 0L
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

@Composable
private fun Locked(unlock: () -> Unit) {
    LaunchedEffect(Unit) { unlock() }
    Scaffold(topBar = { BoardBar(stringResource(R.string.app_name)) }) { padding ->
        Column(Modifier.padding(padding).fillMaxSize().padding(16.dp), verticalArrangement = Arrangement.spacedBy(16.dp)) {
            Text(stringResource(R.string.lock_locked))
            Button(onClick = unlock, modifier = Modifier.fillMaxWidth()) { Text(stringResource(R.string.lock_unlock)) }
        }
    }
}

/** Le ViewModel d'un écran, gardé par store : il survit à une rotation. */
@Composable
private inline fun <reified T : ViewModel> model(store: ViewModelStore, key: String, crossinline make: () -> T): T {
    return remember(store, key) {
        ViewModelProvider(
            store,
            object : ViewModelProvider.Factory {
                @Suppress("UNCHECKED_CAST")
                override fun <V : ViewModel> create(modelClass: Class<V>): V = make() as V
            },
        )[key, T::class.java]
    }
}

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
    // Le raccourci de l'icône, dev.sylvain.ardoise:/ajouter : gardé jusqu'à ce qu'un projet soit à l'écran.
    var adding by rememberSaveable { mutableStateOf(false) }
    // Le projet où la saisie est demandée (widget d'un projet choisi) ; nul : celui qui est à l'écran.
    var addingIn by rememberSaveable { mutableStateOf<String?>(null) }
    // De retour à la liste, une saisie demandée et jamais ouverte est oubliée.
    LaunchedEffect(open) { if (open == null) adding = false }
    LaunchedEffect(redirect) {
        val link = projectLink(redirect?.path)
        if (link != null) {
            wanted = link.first
            if (link.second && token != null) {
                addingIn = link.first
                adding = true
            }
            redirectDone()
        } else if (redirect?.path == "/ajouter") {
            // Dans le dernier projet ouvert, même depuis la liste. Hors connexion ou sans projet connu, la
            // demande est oubliée : elle ne doit pas ouvrir un formulaire plus tard, dans un autre projet.
            val last = open ?: session.lastProject
            if (token != null && last != null) {
                open = last
                addingIn = null
                adding = true
            }
            redirectDone()
        }
    }
    val activity = LocalActivity.current as ComponentActivity
    if (s != null && t != null) {
        val app = LocalContext.current.applicationContext
        val depot = remember(s, t) { DefaultDepot(base, Api(s, t)) { Envoi.schedule(app) } }
        val screens = model(activity.viewModelStore, "ecrans") { Screens() }
        // Quitter un projet oublie l'état de son écran : y revenir repart de la copie du téléphone.
        val leave = { screens.project.clear() }
        LaunchedEffect(wanted) {
            wanted?.let { if (it != open) leave(); session.lastProject = it; open = it; wanted = null }
        }
        // Jeton retiré sur le serveur : retour à la connexion, la copie du téléphone et ses saisies en attente restent.
        val lost = {
            activity.viewModelStore.clear() // l'état des écrans d'un compte ne sert pas au suivant
            session.clear()
            session.lastProject = null
            Widget.refresh(app) // aucune écriture en base ici : sans cela le widget garderait le solde
            publishShortcuts(app, emptyList())
            open = null
            token = null
        }
        if (pid != null) {
            // key : une notification peut changer de projet sans repasser par la liste ; l'écran repart de zéro.
            key(pid) {
                ProjectScreen(model(screens.project, "projet:$pid") { ProjectViewModel(depot, pid) }, session.who, session.guestMember, shared, sharedDone, adding && (addingIn ?: pid) == pid, { adding = false }, onBack = { open = null; leave() }, onGone = { session.lastProject = null; open = null; leave() }, onSessionLost = lost)
            }
        } else {
            Projects(model(activity.viewModelStore, "projets") { ProjectsViewModel(depot) }, shared != null, onOpen = { session.lastProject = it; open = it }, onSessionLost = lost) {
                activity.viewModelStore.clear()
                session.clear()
                session.lastProject = null // la copie du téléphone vient d'être effacée par l'écran
                publishShortcuts(app, emptyList())
                token = null
            }
        }
    } else {
        val gate = remember { DefaultGate(session, base) }
        // Le HTTP en clair : seulement la version d'essai, vers le poste qui lance l'émulateur.
        val debuggable = activity.applicationInfo.flags and ApplicationInfo.FLAG_DEBUGGABLE != 0
        val vm = model(activity.viewModelStore, "connexion") { LoginViewModel(gate, Build.MODEL.orEmpty()) { debuggable && (it == "10.0.2.2" || it == "localhost") } }
        Login(vm, session.server.orEmpty(), redirect, redirectDone) { newServer, newToken ->
            activity.viewModelStore.clear() // la prochaine connexion repartira d'un écran neuf
            open = session.lastProject
            server = newServer
            token = newToken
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

private const val DEMO = "https://demo-ardoise.sylvain.dev"

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun Login(vm: LoginViewModel, lastServer: String, redirect: Uri?, redirectDone: () -> Unit, onDone: (String, String) -> Unit) {
    val context = LocalContext.current
    val uriHandler = LocalUriHandler.current
    val ui by vm.uiState.collectAsStateWithLifecycle()
    var input by rememberSaveable { mutableStateOf(lastServer) }
    var password by remember { mutableStateOf("") } // un secret : jamais dans l'état sauvegardé
    val busy = ui.busy
    // Le QR code d'un lien d'invité, lu en direct par l'appareil photo.
    var qrError by rememberSaveable { mutableIntStateOf(0) }
    var scanning by rememberSaveable { mutableStateOf(false) }
    // Permission retirée dans les réglages pendant le scan : l'écran restauré serait noir, sans message.
    if (scanning && context.checkSelfPermission(Manifest.permission.CAMERA) != PackageManager.PERMISSION_GRANTED) scanning = false
    val askCamera = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        if (granted) scanning = true else qrError = R.string.camera_denied
    }
    if (scanning) {
        BackHandler { scanning = false }
        Scaffold(topBar = { BoardBar(stringResource(R.string.qr_scan), navigation = { TextButton(onClick = { scanning = false }) { Text(stringResource(R.string.cancel)) } }) }) { padding ->
            Column(Modifier.padding(padding).fillMaxSize()) {
                Text(stringResource(R.string.qr_scan_help), Modifier.padding(16.dp))
                QrScanner(Modifier.fillMaxSize(), onFailed = { scanning = false; qrError = R.string.qr_no_camera }) { link ->
                    scanning = false
                    input = link
                    vm.next(link)
                }
            }
        }
        return
    }

    LaunchedEffect(redirect) {
        // Le lien d'une notification n'est pas un retour de connexion : App le retient.
        if (redirect == null || redirect.path?.startsWith("/p/") == true || redirect.path == "/ajouter") return@LaunchedEffect
        redirectDone()
        vm.returned(redirect.path, redirect.getQueryParameter("state"), redirect.getQueryParameter("code"))
    }
    LaunchedEffect(ui.browse) {
        val url = ui.browse ?: return@LaunchedEffect
        vm.browsed(
            try {
                context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url)))
                true
            } catch (_: ActivityNotFoundException) {
                false
            },
        )
    }
    LaunchedEffect(ui.entered) { ui.entered?.let { onDone(it.first, it.second) } }

    Scaffold(topBar = { BoardBar(stringResource(R.string.app_name)) }) { padding ->
        Column(
            Modifier.padding(padding).imePadding().fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            if (busy) Loading()
            val chosen = ui.server
            if (chosen == null) {
                OutlinedTextField(
                    value = input,
                    onValueChange = { input = it },
                    label = { Text(stringResource(R.string.server_label)) },
                    placeholder = { Text(stringResource(R.string.server_hint)) },
                    supportingText = { Text(stringResource(R.string.server_or_link_help)) },
                    singleLine = true,
                    enabled = !busy,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, imeAction = ImeAction.Go),
                    keyboardActions = KeyboardActions(onGo = { vm.next(input) }),
                    modifier = Modifier.fillMaxWidth(),
                )
                ErrorLine(ui.error)
                Button(onClick = { vm.next(input) }, enabled = !busy, modifier = Modifier.fillMaxWidth()) {
                    Text(stringResource(R.string.continue_button))
                }
                OutlinedButton(onClick = { qrError = 0; askCamera.launch(Manifest.permission.CAMERA) }, enabled = !busy, modifier = Modifier.fillMaxWidth()) { Text(stringResource(R.string.qr_scan)) }
                Text(stringResource(R.string.qr_scan_help), style = MaterialTheme.typography.bodySmall)
                ErrorLine(qrError)
                // Sans serveur à soi : la démonstration publique, où la connexion par le site ne demande aucun compte.
                HorizontalDivider()
                OutlinedButton(onClick = { input = DEMO; vm.next(DEMO) }, enabled = !busy, modifier = Modifier.fillMaxWidth()) { Text(stringResource(R.string.demo_try)) }
                Text(stringResource(R.string.demo_help), style = MaterialTheme.typography.bodySmall)
            } else {
                Text(
                    stringResource(R.string.login_title, chosen.substringAfter("://")),
                    style = MaterialTheme.typography.titleMedium,
                    modifier = Modifier.semantics { heading() },
                )
                ErrorLine(ui.error)
                if (ui.oidc != null) {
                    Button(onClick = { vm.oidc() }, enabled = !busy, modifier = Modifier.fillMaxWidth()) { Text(stringResource(R.string.login_oidc)) }
                    Text(stringResource(R.string.login_oidc_help), style = MaterialTheme.typography.bodySmall)
                    HorizontalDivider()
                }
                // Avec un fournisseur d'identité, le bouton du dessus fait déjà la même chose.
                if (ui.webLogin != null && ui.oidc == null) {
                    Button(onClick = { vm.web() }, enabled = !busy, modifier = Modifier.fillMaxWidth()) { Text(stringResource(R.string.login_web)) }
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
                    keyboardActions = KeyboardActions(onGo = { if (password.isNotEmpty()) vm.password(password) }),
                    modifier = Modifier.fillMaxWidth(),
                )
                OutlinedButton(
                    onClick = { vm.password(password) },
                    enabled = !busy && password.isNotEmpty(),
                    modifier = Modifier.fillMaxWidth(),
                ) { Text(stringResource(R.string.login_password_button)) }
                TextButton(onClick = { password = ""; vm.changeServer() }, enabled = !busy) {
                    Text(stringResource(R.string.change_server))
                }
            }
            // La page vie privée du site d'Ardoise : les magasins d'applis la demandent dans l'appli aussi.
            val privacy = stringResource(R.string.privacy_url)
            TextButton(onClick = { runCatching { uriHandler.openUri(privacy) } }) { Text(stringResource(R.string.privacy_label)) }
        }
    }
}

@Composable
private fun balanceSentence(exact: Double, currency: String, owed: Int, owe: Int, even: Int) = roundBalance(exact).let { v ->
    when {
        v > 0 -> stringResource(owed, money(v, currency))
        v < 0 -> stringResource(owe, money(-v, currency))
        else -> stringResource(even)
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun Projects(vm: ProjectsViewModel, shared: Boolean, onOpen: (String) -> Unit, onSessionLost: () -> Unit, onLogout: () -> Unit) {
    val ui by vm.uiState.collectAsStateWithLifecycle()
    val projects = ui.projects
    val me = ui.me
    val error = ui.error
    val busy = ui.busy
    var creating by rememberSaveable { mutableStateOf(false) }
    val main = LocalActivity.current as MainActivity
    var lock by remember { mutableStateOf(main.session.lock) }
    var lockError by remember { mutableIntStateOf(0) }
    var sync by remember { mutableStateOf(main.session.backgroundSync) }
    val app = LocalContext.current.applicationContext
    LaunchedEffect(projects) { projects?.let { publishShortcuts(app, it) } }

    // À l'ouverture, au retour d'un projet et au retour dans l'appli.
    LifecycleResumeEffect(vm) {
        vm.reload()
        onPauseOrDispose {}
    }
    val created = ui.created
    LaunchedEffect(ui.sessionLost, ui.loggedOut, created) {
        if (ui.sessionLost) onSessionLost()
        else if (ui.loggedOut) onLogout()
        else if (created != null) {
            vm.createdOpened()
            onOpen(created)
        }
    }

    if (creating) {
        var name by rememberSaveable { mutableStateOf("") }
        AlertDialog(
            onDismissRequest = { creating = false },
            title = { Text(stringResource(R.string.project_new)) },
            text = { OutlinedTextField(name, { name = it }, label = { Text(stringResource(R.string.project_name)) }, singleLine = true) },
            confirmButton = {
                TextButton(enabled = name.isNotBlank() && !busy, onClick = {
                    creating = false
                    vm.create(name.trim())
                }) { Text(stringResource(R.string.project_create)) }
            },
            dismissButton = { TextButton(onClick = { creating = false }) { Text(stringResource(R.string.cancel)) } },
        )
    }

    if (ui.losing > 0) {
        AlertDialog(
            onDismissRequest = { vm.keepSession() },
            confirmButton = { TextButton(onClick = { vm.logout() }) { Text(stringResource(R.string.logout)) } },
            dismissButton = { TextButton(onClick = { vm.keepSession() }) { Text(stringResource(R.string.cancel)) } },
            text = { Text(pluralStringResource(R.plurals.logout_loses, ui.losing, ui.losing)) },
        )
    }

    if (ui.notRevoked) {
        AlertDialog(
            onDismissRequest = onLogout,
            confirmButton = { TextButton(onClick = onLogout) { Text(stringResource(R.string.ok)) } },
            title = { Text(stringResource(R.string.logout_local_title)) },
            text = { Text(stringResource(R.string.logout_local_text)) },
        )
    }

    Scaffold(
        topBar = {
            BoardBar(stringResource(R.string.projects_title), actions = {
                    TextButton(onClick = { vm.reload() }, enabled = !busy) { Text(stringResource(R.string.refresh)) }
                    TextButton(
                        onClick = { vm.askLogout() },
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
            // Comme la page « Projets » du site : ce qu'on me doit, ou ce que je dois, en tout puis par projet.
            items(totalBalances(list.orEmpty()).entries.toList(), key = { "total " + it.key }) { (currency, total) ->
                Text(balanceSentence(total, currency, R.string.total_owed, R.string.total_owe, R.string.total_even), Modifier.padding(horizontal = 16.dp, vertical = 8.dp), style = MaterialTheme.typography.titleMedium)
            }
            items(list.orEmpty(), key = { it.id }) { p ->
                ListItem(
                    modifier = Modifier.clickable { onOpen(p.id) },
                    headlineContent = { Text(p.name) },
                    supportingContent = if (p.archived) ({ Text(stringResource(R.string.project_archived)) }) else null,
                    trailingContent = p.balance?.let { b ->
                        {
                            // Le lecteur d'écran dit le sens, que le signe seul ne porte pas.
                            val said = balanceSentence(b, p.currency, R.string.mine_owed, R.string.mine_owe, R.string.mine_even)
                            Text(signed(b, p.currency), Modifier.semantics { contentDescription = said })
                        }
                    },
                )
                HorizontalDivider()
            }
            // Un invité n'a que le projet de son lien.
            if (me?.guest == false) {
                item { TextButton(onClick = { creating = true }, modifier = Modifier.padding(horizontal = 4.dp)) { Text(stringResource(R.string.project_new)) } }
            }
            item {
                HorizontalDivider()
                Row(
                    Modifier.fillMaxWidth().toggleable(lock, role = Role.Switch) { on -> lockError = 0; main.setLock(on, { lock = on }) { lockError = R.string.lock_none } }.padding(16.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(Modifier.weight(1f)) {
                        Text(stringResource(R.string.lock_setting))
                        Text(stringResource(R.string.lock_help), style = MaterialTheme.typography.bodySmall)
                        ErrorLine(lockError)
                    }
                    Switch(checked = lock, onCheckedChange = null)
                }
            }
            item {
                Row(
                    Modifier.fillMaxWidth().toggleable(sync, role = Role.Switch) { on -> sync = on; main.session.backgroundSync = on; Envoi.schedulePeriodic(app) }.padding(16.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(Modifier.weight(1f)) {
                        Text(stringResource(R.string.sync_setting))
                        Text(stringResource(R.string.sync_help), style = MaterialTheme.typography.bodySmall)
                    }
                    Switch(checked = sync, onCheckedChange = null)
                }
            }
            item {
                // La langue de l'appli, quelle que soit celle du téléphone ; Android la propose aussi dans ses réglages.
                val locales = main.getSystemService(LocaleManager::class.java)
                var tag by remember { mutableStateOf(locales.applicationLocales.toLanguageTags().take(2)) }
                Column(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
                    val group = stringResource(R.string.language_setting)
                    Text(group)
                    // Un choix exclusif : TalkBack l'annonce comme des boutons radio, pas comme les cases à cocher des puces.
                    FlowRow(Modifier.selectableGroup().semantics { contentDescription = group }, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        listOf("" to R.string.language_system, "fr" to R.string.language_fr, "en" to R.string.language_en).forEach { (t, label) ->
                            FilterChip(
                                selected = tag == t,
                                onClick = { tag = t; locales.applicationLocales = LocaleList.forLanguageTags(t) },
                                label = { Text(stringResource(label)) },
                                modifier = Modifier.semantics { role = Role.RadioButton },
                            )
                        }
                    }
                }
            }
            item {
                // À propos : ce qu'est l'appli, sa version, le site, le code et les crédits.
                val uriHandler = LocalUriHandler.current
                val site = stringResource(R.string.about_site_url)
                HorizontalDivider()
                Column(Modifier.padding(horizontal = 16.dp, vertical = 12.dp)) {
                    Text(stringResource(R.string.about_title), style = MaterialTheme.typography.titleMedium, modifier = Modifier.semantics { heading() })
                    Text(stringResource(R.string.about_text), style = MaterialTheme.typography.bodySmall)
                    Text(
                        stringResource(R.string.about_version, runCatching { main.packageManager.getPackageInfo(main.packageName, 0).versionName }.getOrNull().orEmpty()),
                        style = MaterialTheme.typography.bodySmall,
                    )
                    Text(stringResource(R.string.about_thanks), style = MaterialTheme.typography.bodySmall)
                }
                Column(Modifier.padding(horizontal = 4.dp)) {
                    TextButton(onClick = { runCatching { uriHandler.openUri(site) } }) { Text(stringResource(R.string.about_site)) }
                    TextButton(onClick = { runCatching { uriHandler.openUri("https://github.com/sylvainmetayer/ardoise") } }) { Text(stringResource(R.string.about_source)) }
                    TextButton(onClick = { runCatching { uriHandler.openUri("https://github.com/sylvainmetayer") } }) { Text(stringResource(R.string.about_author)) }
                }
            }
        }
    }
}
