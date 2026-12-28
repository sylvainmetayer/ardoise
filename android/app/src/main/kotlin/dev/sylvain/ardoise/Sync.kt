package dev.sylvain.ardoise

import org.json.JSONArray
import org.json.JSONObject

data class Label(val id: Long, val name: String, val icon: String = "") // icon : un emoji, souvent vide

/** Les deux listes d'un projet, telles que l'API les nomme. */
enum class LabelKind(val path: String) { CATEGORY("categories"), MODE("payment-modes") }

data class SyncAnswer(
    val nextSince: Long,
    val project: Project,
    val members: List<Member>,
    val categories: List<Label>,
    val paymentModes: List<Label>,
    val reimbursementCategory: Long,
    val bills: List<Bill>,
    val billIds: Set<Long>,
)

/** Une modification faite sur le téléphone, à envoyer : au plus une par dépense. */
data class Op(val seq: Long, val billId: Long, val kind: String, val key: String, val body: String) {
    companion object {
        const val CREATE = "create"
        const val PATCH = "patch"
        const val DELETE = "delete"
        /** La photo du ticket lu, à joindre à la dépense une fois celle-ci connue du serveur ; body : le chemin du fichier (#27). */
        const val PIECE = "piece"
        /** Une création jetée après un envoi resté sans réponse : le serveur l'a peut-être. La même clé la retrouve, puis elle est supprimée. */
        const val DROP = "drop"
    }
}

private fun JSONArray.longs() = (0 until length()).map { getLong(it) }
private fun <T> JSONArray.objects(f: (JSONObject) -> T) = (0 until length()).map { f(getJSONObject(it)) }

fun parseBill(o: JSONObject) = Bill(
    id = o.getLong("id"),
    what = o.getString("what"),
    comment = o.optString("comment"),
    amount = o.getDouble("amount"),
    timestamp = o.getLong("timestamp"),
    payerId = o.getLong("payer_id"),
    owerIds = o.getJSONArray("ower_ids").longs(),
    categoryId = o.optLong("category_id"),
    paymentModeId = o.optLong("payment_mode_id"),
    deleted = o.optBoolean("deleted"),
    hasAttachment = o.optBoolean("has_attachment"),
    repeat = o.optString("repeat").ifEmpty { null },
    repeatUntil = if (o.isNull("repeat_until")) null else o.optString("repeat_until").ifEmpty { null },
    repeatFreq = o.optLong("repeat_freq", 1).coerceAtLeast(1), // absent d'un ancien serveur ou d'une copie ancienne
    repeatSkip = o.optString("repeat_skip"),
    repeatResume = o.optString("repeat_resume"),
    repeatDay = o.optLong("repeat_day"),
    ticketTotal = o.optDouble("ticket_total", 0.0),
)

/** La dépense telle qu'on l'envoie au serveur, et telle qu'on la garde sur le téléphone. */
fun billJson(b: Bill): JSONObject = JSONObject()
    .put("id", b.id).put("what", b.what).put("comment", b.comment).put("amount", b.amount)
    .put("timestamp", b.timestamp).put("payer_id", b.payerId).put("ower_ids", JSONArray(b.owerIds))
    .put("category_id", b.categoryId).put("payment_mode_id", b.paymentModeId).put("deleted", b.deleted)
    .apply { if (b.repeat != null) put("repeat", b.repeat).put("repeat_until", b.repeatUntil.orEmpty()) } // vide : sans date de fin
    .put("repeat_freq", b.repeatFreq) // sentBody l'ôte du corps envoyé quand elle n'a pas changé
    .put("has_attachment", b.hasAttachment) // gardé pour la copie du téléphone ; le serveur l'ignore en entrée
    .apply { if (b.repeatSkip.isNotEmpty()) put("repeat_skip", b.repeatSkip) }
    .apply { if (b.repeatResume.isNotEmpty()) put("repeat_resume", b.repeatResume) } // copie du téléphone seulement : sentBody l'ôte
    .apply { if (b.repeatDay > 0) put("repeat_day", b.repeatDay) } // de même
    .apply { if (b.ticketTotal > 0) put("ticket_total", b.ticketTotal) } // copie du téléphone et création : Api le passe en en-tête

// Les champs simples d'une dépense : une modification n'envoie que ceux qui ont changé.
private val plainFields = listOf("what", "comment", "amount", "timestamp", "payer_id", "ower_ids", "category_id", "payment_mode_id")

/**
 * La saisie remise sur la copie actuelle. opened : la dépense à l'ouverture du formulaire. Ce que la personne n'a pas touché
 * suit ce qu'une synchronisation a apporté pendant qu'elle écrivait.
 */
fun rebase(mine: Bill, opened: Bill, now: Bill): Bill {
    fun <T> pick(f: (Bill) -> T) = if (f(mine) == f(opened)) f(now) else f(mine)
    return now.copy(
        what = pick { it.what }, comment = pick { it.comment }, amount = pick { it.amount }, timestamp = pick { it.timestamp },
        payerId = pick { it.payerId }, owerIds = pick { it.owerIds }, categoryId = pick { it.categoryId }, paymentModeId = pick { it.paymentModeId },
        repeat = pick { it.repeat }, repeatUntil = pick { it.repeatUntil }, repeatFreq = pick { it.repeatFreq }, repeatSkip = pick { it.repeatSkip },
    )
}

/**
 * Le corps d'une création ou d'une modification. Une modification ne porte que les champs changés, ici ou dans la file :
 * deux personnes qui changent chacune un champ de la même dépense, l'une hors ligne, gardent toutes deux leur changement. La répétition (repeat, repeat_until) et son pas (repeat_freq) ne partent
 * que si la personne les a changés : le serveur déplace la répétition d'une échéance à la suivante, et la copie du
 * téléphone, qui peut retarder ou ignorer le pas (ancien serveur : 1), ne doit pas écraser ce qu'il a. stored : la copie
 * du téléphone avant la saisie, nulle pour une nouvelle dépense ; queued : les corps déjà en file pour cette dépense.
 */
fun sentBody(b: Bill, stored: Bill?, queued: List<JSONObject>, restoring: Boolean): JSONObject {
    val sameRepeat = stored != null && stored.repeat == b.repeat && stored.repeatUntil == b.repeatUntil && queued.none { it.has("repeat") }
    val sameFreq = stored != null && stored.repeatFreq == b.repeatFreq && queued.none { it.has("repeat_freq") }
    return billJson(b).apply {
        remove("id"); remove("deleted"); remove("repeat_resume"); remove("repeat_day")
        if (b.id > 0) remove("ticket_total") // fixé à la création
        if (restoring) put("deleted", false)
        if (b.id > 0 && stored != null) {
            val old = billJson(stored)
            plainFields.filter { k -> get(k).toString() == old.get(k).toString() && queued.none { it.has(k) } }.forEach(::remove)
        }
        if (sameRepeat) { remove("repeat"); remove("repeat_until") }
        if (sameFreq) remove("repeat_freq")
        // Seulement s'il a changé : un serveur plus ancien refuserait ce champ. Vide : la date sautée est remise.
        if (stored != null && (stored.repeatSkip != b.repeatSkip || queued.any { it.has("repeat_skip") })) put("repeat_skip", b.repeatSkip) else remove("repeat_skip")
    }
}

private fun parseLabel(o: JSONObject) = Label(o.getLong("id"), if (o.isNull("name")) "" else o.getString("name"), if (o.isNull("icon")) "" else o.optString("icon"))

fun parseSync(json: String): SyncAnswer {
    val o = JSONObject(json)
    return SyncAnswer(
        nextSince = o.getLong("next_since"),
        project = parseProject(o.getJSONObject("project")),
        members = o.getJSONArray("members").objects {
            Member(
                it.getLong("id"), it.getString("name"), it.getDouble("weight"), it.getBoolean("activated"),
                if (it.isNull("user_id")) null else it.optString("user_id").ifEmpty { null },
            )
        },
        categories = o.getJSONArray("categories").objects(::parseLabel),
        paymentModes = o.getJSONArray("payment_modes").objects(::parseLabel),
        reimbursementCategory = o.getLong("reimbursement_category_id"),
        bills = o.getJSONArray("bills").objects(::parseBill),
        billIds = o.getJSONArray("bill_ids").longs().toSet(),
    )
}

/** Le serveur, vu de la synchronisation. */
interface Remote {
    fun sync(pid: String, since: Long?): SyncAnswer
    fun createBill(pid: String, key: String, body: String): Bill
    fun patchBill(pid: String, id: Long, body: String): Bill
    fun deleteBill(pid: String, id: Long)
    fun putAttachment(pid: String, id: Long, file: ByteArray)
}

/** La base du téléphone, vue de la synchronisation. */
interface Local {
    fun nextOp(pid: String): Op?
    /** La création part : sans réponse, le serveur l'a peut-être quand même. */
    fun sending(op: Op)
    /** L'opération est faite. Pour une création, bill remplace la dépense provisoire. */
    fun done(pid: String, op: Op, bill: Bill?)
    /** Le serveur n'en veut pas (status : sa réponse) : l'opération est retirée, et la dépense gardée avec le refus pour que la personne la corrige ou l'abandonne. */
    fun refused(pid: String, op: Op, status: Int)
    fun since(pid: String): Long?
    fun billIds(pid: String): Set<Long>
    fun applyPull(pid: String, answer: SyncAnswer)
}

// Refus définitifs : renvoyer la même demande ne changera rien. Le reste (réseau, 401, 429, 5xx) se réessaie,
// comme un 403 ou un 404 qui ne vient pas d'Ardoise (proxy pendant un déploiement, portail d'un wifi).
private val refusals = setOf(400, 403, 404, 409, 413, 422)

/**
 * Envoie ce qui attend, dans l'ordre, puis lit ce qui a changé. Une panne de réseau arrête tout par une
 * exception, sans rien perdre : la file reste, et tant qu'elle n'est pas vide rien n'est lu du serveur,
 * pour ne pas écraser une saisie pas encore envoyée.
 */
fun synchronize(pid: String, local: Local, remote: Remote) {
    var refused = false
    while (true) {
        val op = local.nextOp(pid) ?: break
        try {
            when (op.kind) {
                Op.CREATE -> {
                    local.sending(op)
                    local.done(pid, op, remote.createBill(pid, op.key, op.body))
                }
                Op.DROP -> {
                    remote.deleteBill(pid, remote.createBill(pid, op.key, op.body).id)
                    local.done(pid, op, null)
                }
                Op.PATCH -> local.done(pid, op, remote.patchBill(pid, op.billId, op.body))
                Op.PIECE -> {
                    val file = java.io.File(op.body)
                    // Identifiant encore provisoire : la création a été refusée, il n'y a plus de dépense à qui la joindre.
                    // Illisible ou disparue : la photo est abandonnée, elle ne bloque pas la file.
                    val bytes = if (op.billId > 0) runCatching { file.readBytes() }.getOrNull() else null
                    if (bytes != null) remote.putAttachment(pid, op.billId, bytes)
                    local.done(pid, op, null)
                    file.delete()
                }
                else -> {
                    remote.deleteBill(pid, op.billId)
                    local.done(pid, op, null)
                }
            }
        } catch (e: ApiException) {
            if (e.status !in refusals || !e.fromApi) throw e
            if (op.kind == Op.PIECE || op.kind == Op.DROP) {
                // Photo refusée (serveur de démonstration, fichier trop gros) : la dépense, elle, est enregistrée.
                // La compter ferait dire à l'écran que des saisies ont été annulées. De même pour une dépense déjà jetée ici.
                if (op.kind == Op.PIECE) java.io.File(op.body).delete()
                local.done(pid, op, null)
                continue
            }
            local.refused(pid, op, e.status)
            refused = true
        }
    }
    // Après un refus, la dépense du téléphone n'est plus celle du serveur : tout relire.
    val since = if (refused) null else local.since(pid)
    var answer = remote.sync(pid, since)
    if (since != null) {
        val known = local.billIds(pid) + answer.bills.map { it.id }
        if (answer.billIds.any { it !in known }) answer = remote.sync(pid, null) // une dépense manquée
    }
    local.applyPull(pid, answer)
}
