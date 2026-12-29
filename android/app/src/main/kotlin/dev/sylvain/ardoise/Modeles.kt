package dev.sylvain.ardoise

import androidx.lifecycle.ViewModel
import androidx.lifecycle.ViewModelStore
import androidx.lifecycle.viewModelScope
import java.io.File
import java.io.IOException
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import org.json.JSONException

// L'état des écrans. Un écran lit uiState et appelle les méthodes ; ce qu'il doit faire une
// fois (ouvrir un projet, montrer une pièce) est un champ de l'état, qu'il remet à zéro après l'avoir fait.

/** Le message à montrer pour une erreur d'appel au serveur. */
internal fun errorText(e: Throwable): Int = when {
    e is ApiException && e.status == 401 -> R.string.error_token
    e is ApiException && e.status == 429 -> R.string.error_too_many
    e is ApiException || e is JSONException -> R.string.error_not_ardoise
    else -> R.string.error_network
}

private fun Throwable.lostSession() = this is ApiException && status == 401

/** Tient les ViewModel de l'écran d'un projet le temps d'une visite : en sortir les efface, une rotation non. */
class Screens : ViewModel() {
    val project = ViewModelStore()

    override fun onCleared() = project.clear()
}

data class LoginUi(
    val server: String? = null, // choisi : l'écran montre ses moyens de connexion
    val oidc: Oidc? = null,
    val webLogin: String? = null,
    val busy: Boolean = false,
    val error: Int = 0,
    val browse: String? = null, // l'adresse à ouvrir dans le navigateur
    val entered: Pair<String, String>? = null, // connecté : le serveur et son jeton
)

/** allowHttp : les hôtes joignables en clair (la version d'essai, vers le poste qui lance l'émulateur). */
class LoginViewModel(private val gate: Gate, private val device: String, private val allowHttp: (String) -> Boolean = { false }) : ViewModel() {
    private val _uiState = MutableStateFlow(LoginUi())
    val uiState: StateFlow<LoginUi> = _uiState.asStateFlow()

    private val turn = Mutex() // un travail à la fois : deux connexions ne se croisent pas
    private var running = 0

    // Pas de garde « déjà occupé » : l'écran désactive ses boutons, et un retour du navigateur ne se perd jamais.
    private fun work(failed: (Throwable) -> Int = ::errorText, block: suspend () -> Unit) {
        running++
        _uiState.update { it.copy(busy = true, error = 0) }
        viewModelScope.launch {
            try {
                turn.withLock { block() }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                _uiState.update { it.copy(error = failed(e)) }
            }
            running--
            _uiState.update { it.copy(busy = running > 0) }
        }
    }

    private suspend fun enter(server: String, token: String) {
        val me = gate.me(server, token)
        runCatching { gate.enter(server, token, me) }.fold(
            { _uiState.update { it.copy(entered = server to token) } },
            { e ->
                if (e is CancellationException) throw e
                _uiState.update { it.copy(error = R.string.error_storage) }
            },
        )
    }

    /** L'adresse d'un serveur, ou un lien d'invité qui connecte tout de suite. */
    fun next(input: String) {
        val entry = parseEntry(input, allowHttp) ?: return _uiState.update { it.copy(error = R.string.error_server) }
        if (entry.guestToken != null) return work { enter(entry.server, entry.guestToken) }
        work {
            val (oidc, web) = gate.auth(entry.server)
            _uiState.update { it.copy(server = entry.server, oidc = oidc, webLogin = web) }
        }
    }

    /** Oublie aussi la connexion partie dans le navigateur : son retour tardif ne connectera pas à l'ancien serveur. */
    fun changeServer() {
        gate.pending = null
        _uiState.update { LoginUi() }
    }

    fun password(candidate: String) {
        val server = _uiState.value.server ?: return
        work { enter(server, candidate) }
    }

    /** Connexion chez le fournisseur d'identité : prépare l'adresse à ouvrir. */
    fun oidc() {
        val server = _uiState.value.server ?: return
        val oidc = _uiState.value.oidc ?: return
        work {
            val endpoint = gate.authorizationEndpoint(server, oidc.issuer)
            val pending = Pending(server, randomUrlSafe(), randomUrlSafe())
            gate.pending = pending
            _uiState.update { it.copy(browse = authorizeUrl(endpoint, oidc.clientId, pending.state, pkceChallenge(pending.verifier))) }
        }
    }

    /** Connexion par la page « Connecter l'appli » du site. */
    fun web() {
        val server = _uiState.value.server ?: return
        val path = _uiState.value.webLogin ?: return
        val pending = Pending(server, randomUrlSafe(), randomUrlSafe(), site = true)
        gate.pending = pending
        _uiState.update { it.copy(error = 0, browse = webLoginUrl(server, path, pending.state, pkceChallenge(pending.verifier), device)) }
    }

    /** L'écran a ouvert le navigateur, ou n'en a trouvé aucun. */
    fun browsed(opened: Boolean) {
        if (!opened) gate.pending = null
        _uiState.update { it.copy(browse = null, error = if (opened) it.error else R.string.error_no_browser) }
    }

    /**
     * Retour du navigateur : le code part au serveur, qui l'échange contre un jeton Ardoise. N'importe quelle
     * page peut ouvrir cette adresse : un retour qui ne porte pas notre état est ignoré, sans toucher à la
     * connexion en cours.
     */
    fun returned(path: String?, state: String?, code: String?) {
        val pending = gate.pending ?: return // déjà traité ou jamais demandé
        // Retour de la page « Connecter l'appli » du site, sinon du fournisseur.
        if (path != (if (pending.site) "/site" else "/oidc") || state != pending.state) return
        gate.pending = null
        if (code == null) return _uiState.update { it.copy(error = R.string.error_oidc) } // refus ou abandon
        work({ if (it is ApiException && it.status == 429) R.string.error_too_many else R.string.error_oidc }) {
            // L'appli a été arrêtée pendant le passage au navigateur : en cas d'échec, l'écran doit retrouver
            // le serveur et ses boutons de connexion.
            if (_uiState.value.server == null) {
                runCatching { gate.auth(pending.server) }
                    .onSuccess { (oidc, web) -> _uiState.update { it.copy(server = pending.server, oidc = oidc, webLogin = web) } }
                    .onFailure { if (it is CancellationException) throw it }
            }
            enter(pending.server, gate.exchange(pending, code, device))
        }
    }
}

data class ProjectsUi(
    val projects: List<Project>? = null,
    val me: Me? = null,
    val busy: Boolean = true,
    val error: Int = 0,
    val losing: Int = 0, // saisies pas encore envoyées qu'une déconnexion effacerait : à confirmer
    val notRevoked: Boolean = false, // déconnecté ici, mais le jeton reste valable sur le serveur
    val created: String? = null, // le projet tout juste créé, à ouvrir
    val sessionLost: Boolean = false,
    val loggedOut: Boolean = false,
)

class ProjectsViewModel(private val depot: Depot) : ViewModel() {
    private val _uiState = MutableStateFlow(ProjectsUi())
    val uiState: StateFlow<ProjectsUi> = _uiState.asStateFlow()
    private var loading: Job? = null
    private var leaving = false // déconnexion en cours : plus rien ne s'écrit dans la copie du téléphone

    fun reload() {
        if (loading?.isActive == true || leaving) return
        loading = viewModelScope.launch {
            _uiState.update { it.copy(busy = true) }
            // La copie d'abord.
            runCatching { depot.localProjects() }.onSuccess { local -> _uiState.update { if (it.projects == null && local.isNotEmpty()) it.copy(projects = local) else it } }
            val failure = runCatching { depot.refreshProjects() }.onSuccess { who -> _uiState.update { it.copy(me = who, error = 0) } }.exceptionOrNull()
            if (failure != null && failure.lostSession()) return@launch _uiState.update { it.copy(sessionLost = true) }
            val local = runCatching { depot.localProjects() }.getOrNull()
            _uiState.update {
                val error = when {
                    failure == null -> 0
                    failure is IOException && it.projects != null -> R.string.offline_copy
                    else -> errorText(failure)
                }
                it.copy(busy = false, error = error, projects = if (local != null && (error == 0 || local.isNotEmpty())) local else it.projects)
            }
        }
    }

    fun create(name: String) {
        if (_uiState.value.busy) return
        _uiState.update { it.copy(busy = true) }
        viewModelScope.launch {
            runCatching { depot.createProject(name) }.fold(
                { p -> _uiState.update { it.copy(created = p.id) } },
                { e -> _uiState.update { if (e.lostSession()) it.copy(sessionLost = true) else it.copy(busy = false, error = errorText(e)) } },
            )
        }
    }

    /** Le projet créé est ouvert : au retour, la liste se relit. */
    fun createdOpened() {
        _uiState.update { it.copy(created = null, busy = false) }
        reload()
    }

    /** Se déconnecter : demande confirmation si des saisies attendent encore leur envoi. */
    fun askLogout() {
        viewModelScope.launch {
            val n = runCatching { depot.waitingCount() }.getOrDefault(0)
            if (n > 0) _uiState.update { it.copy(losing = n) } else logout()
        }
    }

    fun keepSession() = _uiState.update { it.copy(losing = 0) }

    fun logout() {
        _uiState.update { it.copy(losing = 0, busy = true) }
        leaving = true
        viewModelScope.launch {
            loading?.join()
            val e = runCatching { depot.logout() }.exceptionOrNull()
            _uiState.update { if (e == null) it.copy(loggedOut = true) else it.copy(notRevoked = true) }
        }
    }
}

/** Un déplacement refusé ; missing : les personnes à ajouter d'abord dans project. */
data class MoveFailed(val message: Int, val project: String = "", val missing: List<String> = emptyList())

/** Le journal lu, ou le message à montrer à sa place. */
data class Journal(val rows: List<HistoryRow>? = null, val error: Int = 0)

data class ProjectUi(
    val moveFailed: MoveFailed? = null,
    val data: ProjectData? = null,
    val busy: Boolean = true,
    val status: Int = 0, // le message sous les onglets
    val budgets: Map<Long, Double>? = null, // pas dans la copie du téléphone : nul hors ligne
    val links: List<GuestLink>? = null, // pour les administrateurs seulement
    val access: Access? = null, // pour les administrateurs ; nul hors ligne ou serveur plus ancien
    val notifications: Notifications? = null, // de même
    val managing: Boolean = false, // une action de l'onglet Projet est en cours
    val manageError: Int = 0,
    val piece: Piece? = null, // une pièce téléchargée, à montrer
    val share: String? = null, // l'adresse d'un lien d'invité tout juste créé, à envoyer
    val sharedUsed: Boolean = false, // le fichier reçu d'une autre appli est joint
    val gone: Boolean = false, // le projet n'existe plus pour ce compte
    val sessionLost: Boolean = false,
)

class ProjectViewModel(private val depot: Depot, private val pid: String) : ViewModel() {
    private val _uiState = MutableStateFlow(ProjectUi())
    val uiState: StateFlow<ProjectUi> = _uiState.asStateFlow()
    private var syncing: Job? = null
    private var piecing: Job? = null
    private var extras: Job? = null
    private var again = false

    val site get() = depot.webProject(pid)

    init {
        viewModelScope.launch { show() }
    }

    /** L'écran arrive devant la personne, ou le quitte : les bornes d'une visite, d'où partent les repères « nouvelle ». */
    fun visible() = viewModelScope.launch { runCatching { depot.visit(pid) }; show() }
    fun hidden() = CoroutineScope(Dispatchers.IO).launch { runCatching { depot.left(pid) } } // pas viewModelScope : le retour à la liste ferme aussi ce modèle

    // Une lecture ratée garde ce qui est à l'écran.
    private suspend fun show() {
        runCatching { depot.load(pid) }.onSuccess { d -> _uiState.update { it.copy(data = d) } }
    }

    /** Synchronise ; demandée pendant une synchronisation, elle la fait suivre d'une autre, qui verra le changement. */
    fun refresh() {
        if (syncing?.isActive == true) return run { again = true }
        val before = _uiState.value.status
        syncing = viewModelScope.launch {
            do {
                again = false
                syncOnce(before)
            } while (again)
        }
    }

    // before : le message affiché quand la synchronisation est partie. Un autre venu entre-temps reste : au retour de
    // l'appareil photo, la photo refusée et la synchronisation partent ensemble, et le refus disparaissait aussitôt.
    private suspend fun syncOnce(before: Int) {
        _uiState.update { it.copy(busy = true) }
        val failure = runCatching { depot.synchronize(pid) }.exceptionOrNull()
        show()
        val d = _uiState.value.data
        _uiState.update {
            when {
                failure == null -> it.copy(
                    busy = piecing?.isActive == true,
                    status = if (it.status in setOf(before, R.string.offline_copy, R.string.sync_failed)) 0 else it.status,
                )
                failure.lostSession() -> it.copy(busy = false, sessionLost = true)
                // Le projet n'existe plus, ou n'est plus partagé avec ce compte : retour à la liste.
                // Sauf si des saisies viennent d'y être refusées : la personne doit d'abord le lire.
                failure is ApiException && failure.status == 404 && failure.fromApi && (d?.refused ?: 0) == 0 -> it.copy(busy = false, gone = true)
                failure is ApiException -> it.copy(busy = false, status = R.string.sync_failed)
                else -> it.copy(busy = false, status = R.string.offline_copy)
            }
        }
        if (failure != null || d == null) return
        // Hors de la copie du téléphone, et hors de la synchronisation : une saisie n'attend pas ces lectures.
        extras?.cancel()
        extras = viewModelScope.launch {
            runCatching { depot.budgets(pid) }.onSuccess { b -> _uiState.update { it.copy(budgets = b) } }
            if (d.project.accessLevel >= 4) {
                // Absents d'un serveur plus ancien : l'écran le dit, sans message d'erreur sur les autres.
                runCatching { depot.access(pid) }.onSuccess { a -> _uiState.update { it.copy(access = a) } }
                runCatching { depot.notifications(pid) }.onSuccess { n -> _uiState.update { it.copy(notifications = n) } }
                runCatching { depot.links(pid) }
                    .onSuccess { l -> _uiState.update { it.copy(links = l) } }
                    .onFailure { e -> if (e !is CancellationException) _uiState.update { it.copy(manageError = R.string.error_network) } }
            }
        }
    }

    // Une saisie : visible tout de suite depuis la copie du téléphone, puis envoyée.
    private fun change(work: suspend () -> Unit) {
        viewModelScope.launch {
            runCatching { work() }
            show()
            refresh()
        }
    }

    fun saveBill(b: Bill) = change { depot.saveBill(pid, b) }
    // Une modification en masse passe par la même file, dépense par dépense : elle marche hors ligne.
    // ticket : la photo du ticket lu, jointe à chacune (une dépense par personne : chacun retrouve le ticket sur la sienne).
    fun saveBills(bs: List<Bill>, ticket: File? = null, opened: List<Bill> = emptyList()) = change {
        try { bs.forEach { depot.saveBill(pid, it, ticket, opened.firstOrNull { o -> o.id == it.id }) } } finally { ticket?.delete() }
    }
    fun trashBill(id: Long) = change { depot.trashBill(pid, id) }
    fun restoreBill(b: Bill) = change { depot.restoreBill(pid, b) }

    /** La personne abandonne une saisie refusée. */
    fun dropRefusal(seq: Long) {
        viewModelScope.launch {
            runCatching { depot.dropRefusal(pid, seq) }
            show()
        }
    }

    /** La saisie refusée est corrigée et renvoyée : l'ancienne ne se montre plus. */
    fun correct(refusal: Refusal, bills: List<Bill>, ticket: File?) = change {
        try { bills.forEach { depot.saveBill(pid, it, ticket, refusal.bill.takeIf { r -> r.id == it.id }, refusal.asked) } } finally { ticket?.delete() }
        depot.dropRefusal(pid, refusal.seq)
    }

    /** Les autres projets en cours où ce compte peut saisir. */
    suspend fun moveTargets(): List<Project> =
        runCatching { depot.localProjects() }.getOrDefault(emptyList()).filter { it.id != pid && !it.archived && it.accessLevel >= 2 }

    fun moveBill(id: Long, to: Project) {
        viewModelScope.launch {
            _uiState.update { it.copy(busy = true) }
            val e = runCatching { depot.moveBill(pid, id, to.id) }.exceptionOrNull()
            _uiState.update {
                val failed = when {
                    e == null || e.lostSession() -> null
                    e is RefusedFirst -> MoveFailed(R.string.move_refused_first)
                    e !is ApiException -> MoveFailed(R.string.error_network)
                    e.missing.isNotEmpty() -> MoveFailed(R.string.move_missing, to.name, e.missing)
                    // Un serveur d'avant le déplacement ne connaît pas la route.
                    e.status == 404 -> MoveFailed(R.string.manage_missing)
                    e.status == 403 -> MoveFailed(R.string.manage_forbidden)
                    e.status == 422 -> MoveFailed(R.string.move_refused)
                    else -> MoveFailed(R.string.sync_failed) // panne du serveur, trop de demandes : la destination n'y est pour rien
                }
                it.copy(busy = false, sessionLost = it.sessionLost || (e != null && e.lostSession()), moveFailed = failed)
            }
            refresh()
        }
    }

    fun moveSeen() = _uiState.update { it.copy(moveFailed = null) }

    fun clearRefused() {
        viewModelScope.launch {
            runCatching { depot.clearRefused(pid) }
            show()
        }
    }

    // Les pièces jointes passent par le réseau, sans file d'attente : hors ligne, l'erreur s'affiche.
    private fun piece(work: suspend () -> Unit, then: () -> Unit = {}) {
        if (piecing?.isActive == true) return // une pièce à la fois : elles partagent le dossier du cache
        piecing = viewModelScope.launch {
            _uiState.update { it.copy(busy = true) }
            val failure = runCatching { work() }.exceptionOrNull()
            _uiState.update {
                val idle = it.copy(busy = syncing?.isActive == true)
                when {
                    failure == null -> idle.copy(status = 0)
                    failure.lostSession() -> idle.copy(sessionLost = true)
                    failure is ApiException && failure.status == 413 -> idle.copy(status = R.string.piece_too_big)
                    failure is ApiException && failure.status == 415 -> idle.copy(status = R.string.piece_type)
                    failure is ApiException && failure.status == 403 -> idle.copy(status = R.string.piece_forbidden)
                    failure is Unreadable -> idle.copy(status = R.string.piece_unreadable)
                    failure is ApiException -> idle.copy(status = R.string.sync_failed)
                    else -> idle.copy(status = R.string.error_network)
                }
            }
            if (failure == null) then()
        }
    }

    /** Télécharge la pièce dans dir ; l'écran la montre puis appelle pieceShown. */
    fun viewPiece(id: Long, dir: File) = piece({
        val p = depot.attachment(pid, id, dir)
        _uiState.update { it.copy(piece = p) }
    })

    /** status : 0, ou le message si le téléphone n'a pas pu ouvrir la pièce. */
    fun pieceShown(status: Int) = _uiState.update { it.copy(piece = null, status = if (status == 0) it.status else status) }

    /** read rend le contenu du fichier ; fromShare : c'est le fichier reçu d'une autre appli ; sent : une fois la pièce envoyée. */
    fun attachPiece(id: Long, fromShare: Boolean, read: () -> ByteArray, sent: () -> Unit = {}) = piece({ depot.putAttachment(pid, id, read) }) {
        sent()
        if (fromShare) _uiState.update { it.copy(sharedUsed = true) }
        refresh()
    }

    fun sharedCleared() = _uiState.update { it.copy(sharedUsed = false) }

    fun removePiece(id: Long) = piece({ depot.deleteAttachment(pid, id) }) { refresh() }

    // L'onglet Projet : par le réseau, une action à la fois.
    private fun manage(work: suspend () -> Unit) {
        if (_uiState.value.managing) return
        _uiState.update { it.copy(managing = true) }
        viewModelScope.launch {
            val e = runCatching { work() }.exceptionOrNull()
            _uiState.update {
                it.copy(
                    managing = false,
                    sessionLost = it.sessionLost || (e != null && e.lostSession()),
                    manageError = when {
                        e == null || e.lostSession() -> 0
                        e is Unsent -> R.string.trash_unsent
                        e is ApiException && e.status == 409 -> R.string.manage_name_taken
                        e is ApiException && e.status == 422 -> R.string.manage_refused
                        e is ApiException && e.status == 403 -> R.string.manage_forbidden
                        e is ApiException && e.status == 404 -> R.string.manage_missing
                        e is ApiException -> R.string.sync_failed
                        else -> R.string.error_network
                    },
                )
            }
            if (e == null || e is Unsent) refresh() // l'envoi qui a précédé a pu laisser un refus à montrer
        }
    }

    /** Une saisie que l'écran a refusée avant tout envoi. */
    fun refuse() = _uiState.update { it.copy(manageError = R.string.manage_refused) }

    /** L'onglet Projet est quitté : son message ne se remontre pas au retour. */
    fun manageLeft() = _uiState.update { it.copy(manageError = 0) }

    fun addMember(name: String, weight: Double) = manage { depot.addMember(pid, name, weight) }
    fun patchMember(id: Long, name: String?, weight: Double?, activated: Boolean?) = manage { depot.patchMember(pid, id, name, weight, activated) }
    fun saveLabel(kind: LabelKind, id: Long, name: String, icon: String? = null) = manage { depot.saveLabel(pid, kind, id, name, icon) }
    fun deleteLabel(kind: LabelKind, id: Long) = manage { depot.deleteLabel(pid, kind, id) }
    /** Nul sans réseau, ou si le serveur est d'avant l'historique. */
    suspend fun history(id: Long): History? = runCatching { depot.history(pid, id) }.getOrNull()
    /** Lu au serveur à l'ouverture du journal : il n'est pas dans la copie du téléphone. */
    suspend fun journal(): Journal = runCatching { Journal(rows = depot.journal(pid)) }.getOrElse { e ->
        if (e.lostSession()) _uiState.update { it.copy(sessionLost = true) }
        Journal(error = if (e !is ApiException) R.string.error_network else if (e.status == 404) R.string.manage_missing else R.string.sync_failed)
    }
    suspend fun phrase(text: String): PhraseRead = runCatching { depot.phrase(pid, text) }.getOrElse { e ->
        if (e is CancellationException) throw e
        if (e.lostSession()) _uiState.update { it.copy(sessionLost = true) }
        PhraseRead(error = if (e !is ApiException) R.string.error_network else if (e.status == 404) R.string.phrase_missing else R.string.sync_failed)
    }
    fun setBudgets(budgets: Map<Long, Double>) = manage {
        val saved = depot.setBudgets(pid, budgets)
        _uiState.update { it.copy(budgets = saved) }
    }
    fun newLink(memberId: Long, level: Int) = manage {
        val l = depot.newLink(pid, memberId, level)
        _uiState.update { it.copy(links = it.links.orEmpty() + l, share = l.url) }
    }
    fun deleteLink(id: Long) = manage {
        depot.deleteLink(pid, id)
        _uiState.update { it.copy(links = it.links.orEmpty().filter { l -> l.id != id }) }
    }

    fun claim(member: Long) = manage { depot.claim(pid, member) }
    fun rename(name: String) = manage { depot.updateProject(pid, name, null) }
    fun archive(on: Boolean) = manage { depot.updateProject(pid, null, on) }
    fun setShare(user: String, level: Int) = manage {
        val a = depot.setShare(pid, user, level)
        _uiState.update { it.copy(access = a) }
    }
    fun setNotifications(ntfy: Boolean? = null, remind: String? = null) = manage {
        val n = depot.setNotifications(pid, ntfy, remind)
        _uiState.update { it.copy(notifications = n) }
    }
    // Suppressions définitives : par le réseau, jamais mises en file ; l'écran les confirme.
    fun purge(id: Long) = manage { depot.purge(pid, id) }
    fun emptyTrash() = manage { depot.emptyTrash(pid) }

    fun shareDone() = _uiState.update { it.copy(share = null) }

    /** L'écran a quitté le projet disparu : y revenir plus tard réessaie. */
    fun goneSeen() = _uiState.update { it.copy(gone = false) }
}
