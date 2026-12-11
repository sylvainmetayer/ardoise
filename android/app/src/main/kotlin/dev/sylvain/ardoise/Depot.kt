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
    /** Envoie la file d'attente du projet puis lit ce qui a changé sur le serveur. */
    suspend fun synchronize(pid: String)
    suspend fun saveBill(pid: String, bill: Bill)
    suspend fun trashBill(pid: String, id: Long)
    suspend fun restoreBill(pid: String, bill: Bill)
    suspend fun clearRefused(pid: String)

    suspend fun attachment(pid: String, id: Long, dir: File): Piece
    suspend fun putAttachment(pid: String, id: Long, read: () -> ByteArray)
    suspend fun deleteAttachment(pid: String, id: Long)

    suspend fun budgets(pid: String): Map<Long, Double>
    suspend fun setBudgets(pid: String, budgets: Map<Long, Double>): Map<Long, Double>
    suspend fun addMember(pid: String, name: String, weight: Double)
    suspend fun patchMember(pid: String, id: Long, name: String?, weight: Double?, activated: Boolean?)
    suspend fun links(pid: String): List<GuestLink>
    suspend fun newLink(pid: String, memberId: Long, level: Int): GuestLink
    suspend fun deleteLink(pid: String, id: Long)
}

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
    override suspend fun synchronize(pid: String) = io {
        syncTurn.withLock {
            // Ouvert par une notification avant toute lecture de la liste : la copie ne connaît pas encore le projet.
            if (base.load(pid) == null) base.saveProjects(api.projects())
            synchronize(pid, base, api)
        }
    }
    override suspend fun saveBill(pid: String, bill: Bill) = io { base.saveBill(pid, bill); queued() }
    override suspend fun trashBill(pid: String, id: Long) = io { base.trashBill(pid, id); queued() }
    override suspend fun restoreBill(pid: String, bill: Bill) = io { base.restoreBill(pid, bill); queued() }
    override suspend fun clearRefused(pid: String) = io { base.clearRefused(pid) }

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

    override suspend fun budgets(pid: String) = io { api.budgets(pid) }
    override suspend fun setBudgets(pid: String, budgets: Map<Long, Double>) = io { api.setBudgets(pid, budgets) }
    override suspend fun addMember(pid: String, name: String, weight: Double) = io { api.addMember(pid, name, weight) }
    override suspend fun patchMember(pid: String, id: Long, name: String?, weight: Double?, activated: Boolean?) = io { api.patchMember(pid, id, name, weight, activated) }
    override suspend fun links(pid: String) = io { api.links(pid) }
    override suspend fun newLink(pid: String, memberId: Long, level: Int) = io { api.newLink(pid, memberId, level) }
    override suspend fun deleteLink(pid: String, id: Long) = io { api.deleteLink(pid, id) }
}
