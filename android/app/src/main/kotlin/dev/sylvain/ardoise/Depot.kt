package dev.sylvain.ardoise

import java.io.File
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext

// Une synchronisation à la fois dans toute l'appli : deux envois de la même file se marcheraient dessus.
internal val syncTurn = Mutex()

internal const val PIECE_MAX = 10 shl 20 // la limite du serveur
internal val PIECE_TYPES = arrayOf("image/jpeg", "image/png", "image/webp", "image/heic", "image/heif", "application/pdf")

/** Un fichier que le téléphone ne laisse pas lire, ou une réponse qui n'est pas une pièce. */
class Unreadable : Exception()

/** Une pièce jointe téléchargée, prête à être montrée. */
data class Piece(val file: File, val type: String)

/**
 * Les données d'un compte connecté : la copie du téléphone d'abord, le serveur ensuite. Les écrans ne
 * connaissent que lui, par leur ViewModel. Tout appel peut lever ApiException ou IOException.
 */
interface Depot {
    /** La page du projet sur le site, pour ce que l'appli ne fait pas. */
    fun webProject(pid: String): String

    suspend fun localProjects(): List<Project>
    /** Lit le compte et la liste des projets sur le serveur, et met la copie à jour. */
    suspend fun refreshProjects(): Me
    suspend fun createProject(name: String): Project
    /** Les saisies pas encore envoyées, qu'une déconnexion effacerait. */
    suspend fun waitingCount(): Int
    /** Efface la copie du téléphone et retire le jeton du serveur ; lève si le jeton y reste valable. */
    suspend fun logout()

    suspend fun load(pid: String): ProjectData?
    /** La personne ouvre le projet : c'est un passage, d'où partent les repères « nouveau ». */
    suspend fun visit(pid: String) {}
    suspend fun left(pid: String) {}
    /** Envoie la file d'attente du projet puis lit ce qui a changé sur le serveur. */
    suspend fun synchronize(pid: String)
    /** ticket : la photo du ticket lu, jointe à la dépense une fois celle-ci envoyée ; le fichier est copié, pas pris. opened, asked : voir [rebase]. */
    suspend fun saveBill(pid: String, bill: Bill, ticket: File? = null, opened: Bill? = null, asked: Set<String> = emptySet())
    suspend fun trashBill(pid: String, id: Long)
    suspend fun restoreBill(pid: String, bill: Bill)
    suspend fun clearRefused(pid: String)
    suspend fun dropRefusal(pid: String, seq: Long)
    /** Par le réseau, après l'envoi de ce qui attend : la dépense part avec ses dernières saisies. */
    suspend fun moveBill(pid: String, id: Long, to: String)

    suspend fun attachment(pid: String, id: Long, dir: File): Piece
    suspend fun putAttachment(pid: String, id: Long, read: () -> ByteArray)
    suspend fun deleteAttachment(pid: String, id: Long)

    suspend fun history(pid: String, id: Long): History
    suspend fun journal(pid: String): List<HistoryRow>
    suspend fun budgets(pid: String): Map<Long, Double>
    suspend fun setBudgets(pid: String, budgets: Map<Long, Double>): Map<Long, Double>
    suspend fun addMember(pid: String, name: String, weight: Double)
    suspend fun patchMember(pid: String, id: Long, name: String?, weight: Double?, activated: Boolean?)
    suspend fun saveLabel(pid: String, kind: LabelKind, id: Long, name: String, icon: String?)
    suspend fun deleteLabel(pid: String, kind: LabelKind, id: Long)
    suspend fun links(pid: String): List<GuestLink>
    suspend fun newLink(pid: String, memberId: Long, level: Int): GuestLink
    suspend fun deleteLink(pid: String, id: Long)
    suspend fun claim(pid: String, member: Long)
    suspend fun phrase(pid: String, text: String): PhraseRead
    suspend fun updateProject(pid: String, name: String?, archived: Boolean?)
    suspend fun access(pid: String): Access
    suspend fun setShare(pid: String, user: String, level: Int): Access
    suspend fun notifications(pid: String): Notifications
    suspend fun setNotifications(pid: String, ntfy: Boolean?, remind: String?): Notifications
    suspend fun purge(pid: String, id: Long)
    suspend fun emptyTrash(pid: String)
}

/** Le projet a une modification en file, ou refusée : vider la corbeille attend. */
class Unsent : Exception()

internal fun unsent(d: ProjectData?) = d != null && (d.waiting.isNotEmpty() || d.refused > 0 || d.refusals.isNotEmpty())

/** La dépense à déplacer a une modification que le serveur a refusée. */
class RefusedFirst : Exception()

/** queued : une saisie attend son envoi, à programmer pour qu'il parte même l'appli fermée. */
class DefaultDepot(private val base: Base, private val api: Api, private val queued: () -> Unit) : Depot {
    private suspend fun <T> io(block: suspend () -> T): T = withContext(Dispatchers.IO) { block() }

    override fun webProject(pid: String) = api.webProject(pid)

    override suspend fun localProjects() = io { base.projects() }
    override suspend fun refreshProjects() = io { api.me().also { base.saveProjects(api.projects()) } }
    // La liste relue apprend le projet à la copie ; illisible, l'écran du projet la relira.
    override suspend fun createProject(name: String) = io { api.createProject(name).also { runCatching { base.saveProjects(api.projects()) } } }
    override suspend fun waitingCount() = io { base.waitingCount() }
    override suspend fun logout() = io {
        // 401 : le jeton était déjà retiré.
        val e = runCatching { api.revoke() }.exceptionOrNull()
        syncTurn.withLock { base.clear() } // jamais au milieu d'une synchronisation, qui réécrirait la copie
        if (e != null && !(e is ApiException && e.status == 401)) throw e
    }

    override suspend fun load(pid: String) = io { base.load(pid) }
    override suspend fun visit(pid: String) = io { base.visit(pid); Unit }
    override suspend fun left(pid: String) = io { base.left(pid); Unit }
    override suspend fun synchronize(pid: String) = io {
        syncTurn.withLock {
            // Ouvert par une notification avant toute lecture de la liste : la copie ne connaît pas encore le projet.
            if (base.projects().none { it.id == pid }) base.saveProjects(api.projects())
            synchronize(pid, base, api)
            base.sweepPieces()
        }
    }
    override suspend fun saveBill(pid: String, bill: Bill, ticket: File?, opened: Bill?, asked: Set<String>) = io {
        val id = base.saveBill(pid, bill, opened, asked)
        // Une copie ratée (disque plein) perd la photo, pas la dépense ni celles qui suivent.
        if (ticket != null && ticket.isFile) runCatching {
            val copy = File(ticket.parentFile, "envoi-${System.nanoTime()}.jpg")
            ticket.copyTo(copy)
            base.queuePiece(pid, id, copy.path)
        }
        queued()
    }
    override suspend fun trashBill(pid: String, id: Long) = io { base.trashBill(pid, id); queued() }
    override suspend fun restoreBill(pid: String, bill: Bill) = io { base.restoreBill(pid, bill); queued() }
    override suspend fun clearRefused(pid: String) = io { base.clearRefused(pid) }
    override suspend fun dropRefusal(pid: String, seq: Long) = io { base.dropRefusal(pid, seq) }
    override suspend fun moveBill(pid: String, id: Long, to: String) = io {
        syncTurn.withLock {
            synchronize(pid, base, api)
            // Une modification refusée de cette dépense partirait avec l'ancienne version : la corriger d'abord.
            if (base.load(pid)?.refusals.orEmpty().any { it.bill.id == id }) throw RefusedFirst()
            api.moveBill(pid, id, to)
        }
    }

    override suspend fun attachment(pid: String, id: Long, dir: File) = io {
        dir.deleteRecursively()
        dir.mkdirs()
        val raw = File(dir, "piece")
        val type = api.attachment(pid, id, raw)
        // Autre chose qu'une pièce (la page d'un portail Wi-Fi…) ne s'ouvre pas.
        if (type !in PIECE_TYPES) throw Unreadable().also { raw.delete() }
        val ext = mapOf("application/pdf" to "pdf", "image/jpeg" to "jpg", "image/png" to "png", "image/webp" to "webp", "image/heic" to "heic", "image/heif" to "heif")[type] ?: "bin"
        Piece(File(dir, "piece.$ext").also { raw.renameTo(it) }, type)
    }
    override suspend fun putAttachment(pid: String, id: Long, read: () -> ByteArray) = io {
        // Un fichier que le téléphone ne laisse pas lire n'est pas une panne de réseau.
        val bytes = runCatching(read).getOrElse { throw Unreadable() }
        if (bytes.size > PIECE_MAX) throw ApiException(413, "trop gros", false)
        api.putAttachment(pid, id, bytes)
    }
    override suspend fun deleteAttachment(pid: String, id: Long) = io { api.deleteAttachment(pid, id) }

    override suspend fun history(pid: String, id: Long) = io { api.history(pid, id) }
    override suspend fun journal(pid: String) = io { api.journal(pid) }
    override suspend fun budgets(pid: String) = io { api.budgets(pid) }
    override suspend fun setBudgets(pid: String, budgets: Map<Long, Double>) = io { api.setBudgets(pid, budgets) }
    override suspend fun addMember(pid: String, name: String, weight: Double) = io { api.addMember(pid, name, weight) }
    override suspend fun patchMember(pid: String, id: Long, name: String?, weight: Double?, activated: Boolean?) = io { api.patchMember(pid, id, name, weight, activated) }
    override suspend fun saveLabel(pid: String, kind: LabelKind, id: Long, name: String, icon: String?) = io { api.saveLabel(pid, kind, id, name, icon) }
    override suspend fun deleteLabel(pid: String, kind: LabelKind, id: Long) = io { api.deleteLabel(pid, kind, id) }
    override suspend fun links(pid: String) = io { api.links(pid) }
    override suspend fun newLink(pid: String, memberId: Long, level: Int) = io { api.newLink(pid, memberId, level) }
    override suspend fun deleteLink(pid: String, id: Long) = io { api.deleteLink(pid, id) }
    override suspend fun phrase(pid: String, text: String) = io { api.phrase(pid, text) }
    override suspend fun claim(pid: String, member: Long) = io { api.claim(pid, member) }
    override suspend fun updateProject(pid: String, name: String?, archived: Boolean?) = io { api.updateProject(pid, name, archived) }
    override suspend fun access(pid: String) = io { api.access(pid) }
    override suspend fun setShare(pid: String, user: String, level: Int) = io { api.setShare(pid, user, level) }
    override suspend fun notifications(pid: String) = io { api.notifications(pid) }
    override suspend fun setNotifications(pid: String, ntfy: Boolean?, remind: String?) = io { api.setNotifications(pid, ntfy, remind) }
    override suspend fun purge(pid: String, id: Long) = io { api.purge(pid, id) }
    override suspend fun emptyTrash(pid: String) = io {
        // Une restauration pas encore envoyée laisse la dépense à la corbeille du serveur : elle y serait détruite.
        syncTurn.withLock {
            synchronize(pid, base, api)
            if (unsent(base.load(pid))) throw Unsent()
            api.emptyTrash(pid)
        }
    }
}

/** Ce que l'écran de connexion demande au serveur choisi et au téléphone. */
interface Gate {
    /** La connexion partie dans le navigateur, gardée sur le téléphone : l'appli peut être arrêtée entre-temps. */
    var pending: Pending?

    /** Les moyens de connexion du serveur : son fournisseur d'identité, le chemin de sa page « Connecter l'appli ». */
    suspend fun auth(server: String): Pair<Oidc?, String?>
    suspend fun me(server: String, token: String): Me
    suspend fun authorizationEndpoint(server: String, issuer: String): String
    /** Échange le code rapporté par le navigateur contre un jeton Ardoise. */
    suspend fun exchange(pending: Pending, code: String, device: String): String
    /** Enregistre la connexion ; lève une exception si le coffre du téléphone refuse. */
    suspend fun enter(server: String, token: String, me: Me)
}

/**
 * La copie du téléphone et ses saisies en attente ne servent qu'au même compte du même serveur (jeton
 * révoqué puis reconnexion) ; pour tout autre, et pour un invité (who nul), elles sont effacées.
 */
internal fun keepsCopy(server: String, who: String?, lastServer: String?, lastWho: String?) =
    server == lastServer && who != null && who == lastWho

class DefaultGate(private val session: Session, private val base: Base) : Gate {
    private suspend fun <T> io(block: suspend () -> T): T = withContext(Dispatchers.IO) { block() }

    override var pending: Pending?
        get() = session.pending
        set(p) { session.pending = p }

    override suspend fun auth(server: String) = io { Api(server).auth() }
    override suspend fun me(server: String, token: String) = io { Api(server, token).me() }
    override suspend fun authorizationEndpoint(server: String, issuer: String) = io { Api(server).authorizationEndpoint(issuer) }
    override suspend fun exchange(pending: Pending, code: String, device: String) = io {
        val api = Api(pending.server)
        if (pending.site) api.exchangeSite(code, pending.verifier) else api.exchangeOidc(code, pending.verifier, device)
    }
    override suspend fun enter(server: String, token: String, me: Me) = io {
        val who = if (me.guest) null else me.name
        if (!keepsCopy(server, who, session.server, session.who)) {
            syncTurn.withLock { base.clear() } // jamais au milieu d'un envoi en arrière-plan
            session.lastProject = null // le dernier projet d'un autre compte ne se rouvre pas
        }
        session.save(server, token)
        session.who = who
        session.guestMember = if (me.guest) me.memberId else 0
    }
}
