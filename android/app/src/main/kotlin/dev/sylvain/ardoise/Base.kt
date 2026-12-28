package dev.sylvain.ardoise

import android.annotation.SuppressLint
import android.content.ContentValues
import android.content.Context
import android.database.sqlite.SQLiteDatabase
import android.database.sqlite.SQLiteOpenHelper
import org.json.JSONObject
import java.util.UUID

/** Une saisie que le serveur a refusée : la dépense telle que la personne l'avait saisie, et la réponse du serveur. */
/** asked : les champs que la saisie refusée demandait de changer. */
data class Refusal(val seq: Long, val kind: String, val bill: Bill, val status: Int, val asked: Set<String> = emptySet())

/** Ce que l'écran d'un projet montre, lu d'un coup dans la base du téléphone. */
/** Un remboursement : la catégorie que le serveur réserve à cet usage, inconnue (0) avant la première lecture. */
fun ProjectData.isReimbursement(b: Bill) = reimbursementCategory != 0L && b.categoryId == reimbursementCategory

data class ProjectData(
    val project: Project,
    val members: List<Member>,
    val categories: List<Label>,
    val paymentModes: List<Label>,
    val reimbursementCategory: Long,
    val bills: List<Bill>, // hors corbeille, la plus récente d'abord
    val trashed: List<Bill>, // la corbeille
    val waiting: Set<Long>, // dépenses dont une modification n'est pas encore envoyée
    val refused: Int, // modifications que le serveur a refusées depuis la dernière lecture
    val synced: Boolean, // déjà lu une fois du serveur
    val fresh: Map<Long, Int> = emptyMap(), // dépenses (hors corbeille) arrivées ou changées sans que ce téléphone les ait envoyées depuis la visite précédente : MARK_NEW ou MARK_CHANGED
    val refusals: List<Refusal> = emptyList(), // celles dont la dépense est gardée, avec ce qu'il faut pour les montrer
)

/**
 * La copie des projets sur le téléphone, et la file des modifications à envoyer.
 * Une dépense est gardée telle que le serveur la décrit (JSON). Appels bloquants.
 */
private const val RESTORE = """{"deleted":false}"""

/** Ce qui se compte comme modification en attente : pas la photo d'une dépense jetée avant son envoi, qui ne partira pas. */
private const val SHOWN = "NOT (kind='piece' AND bill_id<0)"

internal const val MARK_NEW = 1
internal const val MARK_CHANGED = 2

/** Tant que le dernier accès à un projet date de moins que cela, c'est la même visite : rotation, retour d'une dépense, retour d'une appli quittée un instant. */
internal const val VISIT_WINDOW = 30 * 60_000L

/** (précédente, dernière) après une ouverture à l'instant now. Première ouverture : rien de plus ancien, donc aucun repère. */
internal fun visitAt(old: Pair<Long, Long>?, now: Long): Pair<Long, Long> = when {
    old == null -> now to now
    now - old.second >= VISIT_WINDOW -> old.second to now
    else -> old.first to now
}

private fun same(old: Bill?, b: Bill) =
    old?.copy(repeat = b.repeat, repeatUntil = b.repeatUntil, repeatFreq = b.repeatFreq, repeatSkip = b.repeatSkip, repeatResume = b.repeatResume, repeatDay = b.repeatDay, hasAttachment = b.hasAttachment) == b

/**
 * Les repères d'une lecture du serveur : les dépenses qu'elle apporte ou change sans que ce téléphone les ait envoyées
 * (ses envois reviennent identiques à ce que done a gardé). known : la copie avant la lecture ; tracking faux pour un
 * projet encore jamais lu ou relu en entier après une mise à jour : tout y serait « nouveau ».
 * La répétition et la pièce jointe ne comptent pas : à chaque échéance, le serveur retire la répétition de l'ancienne dépense.
 * shortcut: une modification faite par la même personne depuis le site ou un autre téléphone est repérée aussi.
 */
internal fun marksOf(known: Map<Long, Bill>, incoming: List<Bill>, waiting: Set<Long>, tracking: Boolean): Map<Long, Int> =
    if (!tracking) emptyMap()
    else incoming.filter { !it.deleted && it.id !in waiting && !same(known[it.id], it) }.associate { it.id to if (it.id in known) MARK_CHANGED else MARK_NEW }

/** Les champs d'un corps envoyé ; tous si le corps n'a pas été gardé (refus d'avant la version 11). */
internal fun askedIn(body: String): Set<String> =
    if (body.isEmpty()) setOf("what", "comment", "amount", "timestamp", "payer_id", "ower_ids", "category_id", "payment_mode_id", "repeat", "repeat_until", "repeat_freq", "repeat_skip")
    else JSONObject(body).keys().asSequence().toSet()

/** La version du schéma. La changer demande une étape dans [schema], et sa ligne dans SchemaTest à la publication. */
internal const val SCHEMA = 11

/** Les ordres qui créent la base (from = 0), ou qui l'amènent de la version from à [SCHEMA]. Sans Android : testé sur le poste. */
internal fun schema(from: Int): List<String> = buildList {
    val modes = "CREATE TABLE mode(pid TEXT NOT NULL, id INTEGER NOT NULL, name TEXT NOT NULL, PRIMARY KEY(pid, id))"
    val marks = "CREATE TABLE mark(pid TEXT NOT NULL, id INTEGER NOT NULL, kind INTEGER NOT NULL, ts INTEGER NOT NULL, PRIMARY KEY(pid, id))"
    val visits = "CREATE TABLE visit(pid TEXT PRIMARY KEY, prev INTEGER NOT NULL, last INTEGER NOT NULL)"
    // Icône des catégories et des moyens de paiement (7) : vide jusqu'au prochain passage, qui relit toutes les lignes.
    // Saisies refusées par le serveur (8), gardées pour être montrées : la file ne les garde plus.
    val refusals = "CREATE TABLE refusal(seq INTEGER PRIMARY KEY, pid TEXT NOT NULL, kind TEXT NOT NULL, json TEXT NOT NULL, status INTEGER NOT NULL)"
    val icons = listOf("category", "mode").map { "ALTER TABLE $it ADD COLUMN icon TEXT NOT NULL DEFAULT ''" }
    val balance = "ALTER TABLE project ADD COLUMN my_balance REAL" // mon solde par projet (10), rempli à la prochaine lecture de la liste
    // (11) Le corps du premier envoi d'une création, nul tant que rien n'est parti ; et ce que demandait une saisie refusée.
    val sent = listOf("ALTER TABLE outbox ADD COLUMN sent TEXT", "ALTER TABLE refusal ADD COLUMN body TEXT NOT NULL DEFAULT ''")
    if (from == 0) {
        add(
            "CREATE TABLE project(id TEXT PRIMARY KEY, name TEXT NOT NULL, currency TEXT NOT NULL, archived INTEGER NOT NULL, " +
                "deletion_disabled INTEGER NOT NULL, access_level INTEGER NOT NULL, reimb INTEGER NOT NULL DEFAULT 0, " +
                "since INTEGER, refused INTEGER NOT NULL DEFAULT 0)",
        )
        add("CREATE TABLE member(pid TEXT NOT NULL, id INTEGER NOT NULL, name TEXT NOT NULL, weight REAL NOT NULL, activated INTEGER NOT NULL, user_id TEXT, PRIMARY KEY(pid, id))")
        add(modes)
        add("CREATE TABLE category(pid TEXT NOT NULL, id INTEGER NOT NULL, name TEXT NOT NULL, PRIMARY KEY(pid, id))")
        add("CREATE TABLE bill(pid TEXT NOT NULL, id INTEGER NOT NULL, json TEXT NOT NULL, PRIMARY KEY(pid, id))")
        add("CREATE TABLE outbox(seq INTEGER PRIMARY KEY AUTOINCREMENT, pid TEXT NOT NULL, bill_id INTEGER NOT NULL, kind TEXT NOT NULL, key TEXT NOT NULL, body TEXT NOT NULL)")
        add(marks)
        add(visits)
        addAll(icons)
        add(refusals)
        add(balance)
        addAll(sent)
        return@buildList
    }
    // Avant la 3, aucune version publiée : ces deux étapes ne sont pas dans SchemaTest.
    if (from < 2) { // compte lié à chaque personne, moyens de paiement ; remplis à la prochaine lecture
        add("ALTER TABLE member ADD COLUMN user_id TEXT")
        add(modes)
    }
    // Répétition et pièce jointe (3), pas de la répétition (4), date sautée (6), puis sortie des archives (9) : tout est relu au prochain passage, sans rien repérer (marksOf).
    if (from < 9) add("UPDATE project SET since=NULL")
    if (from < 5) {
        add(marks)
        add(visits)
    }
    if (from < 7) addAll(icons)
    if (from < 8) add(refusals)
    if (from < 10) add(balance)
    if (from < 11) {
        addAll(sent)
        add("UPDATE outbox SET sent='' WHERE kind='create'") // peut-être déjà parties, on ne sait pas avec quoi (leftover)
    }
}

class Base private constructor(private val app: Context) : SQLiteOpenHelper(app, NAME, null, SCHEMA), Local {
    override fun onCreate(db: SQLiteDatabase) = schema(0).forEach(db::execSQL)

    override fun onUpgrade(db: SQLiteDatabase, old: Int, new: Int) = schema(old).forEach(db::execSQL)

    // Dépenses provisoires déjà envoyées : (projet, identifiant provisoire) vers celui du serveur.
    // En mémoire : un écran de saisie ne survit pas non plus à l'arrêt de l'appli.
    private val renamed = java.util.concurrent.ConcurrentHashMap<Pair<String, Long>, Long>()

    private val provisional = java.util.concurrent.atomic.AtomicLong()

    // Par projet, les dépenses déjà décodées, retrouvées par leur texte exact : ouvrir un projet le relit plusieurs fois.
    private val decoded = HashMap<String, Map<String, Bill>>()

    /** Les dépenses d'un projet, corbeille comprise. La base se lit hors du verrou : une écriture en cours la fait attendre. */
    private fun SQLiteDatabase.bills(pid: String): List<Bill> {
        val texts = rows("SELECT json FROM bill WHERE pid=?", pid) { it.getString(0) }
        return synchronized(decoded) {
            val known = decoded[pid].orEmpty()
            texts.associateWith { known[it] ?: parseBill(JSONObject(it)) }.also { decoded[pid] = it }.values.toList()
        }
    }

    /** Efface toute la copie : déconnexion, autre compte, autre serveur. */
    fun clear() = tx { db ->
        renamed.clear()
        synchronized(decoded) { decoded.clear() }
        listOf("project", "member", "category", "mode", "bill", "outbox", "mark", "visit", "refusal").forEach { db.delete(it, null, null) }
    }

    private fun <T> tx(block: (SQLiteDatabase) -> T): T {
        val db = writableDatabase
        db.beginTransaction()
        val result = try {
            block(db).also { db.setTransactionSuccessful() }
        } finally {
            db.endTransaction()
        }
        Widget.refresh(app) // toute écriture (saisie, corbeille, lecture du serveur) peut changer le solde affiché
        return result
    }

    private fun <T> SQLiteDatabase.rows(sql: String, vararg args: String, f: (android.database.Cursor) -> T): List<T> =
        rawQuery(sql, args).use { c -> generateSequence { if (c.moveToNext()) f(c) else null }.toList() }

    private fun projectValues(p: Project) = ContentValues().apply {
        put("name", p.name); put("currency", p.currency); put("archived", p.archived)
        put("deletion_disabled", p.deletionDisabled); put("access_level", p.accessLevel)
    }

    private fun SQLiteDatabase.upsertProject(p: Project) {
        if (update("project", projectValues(p), "id=?", arrayOf(p.id)) == 0) insert("project", null, projectValues(p).apply { put("id", p.id) })
    }

    private fun SQLiteDatabase.forget(pid: String) =
        listOf("project" to "id", "member" to "pid", "category" to "pid", "mode" to "pid", "bill" to "pid", "outbox" to "pid", "mark" to "pid", "visit" to "pid", "refusal" to "pid").forEach { (t, c) -> delete(t, "$c=?", arrayOf(pid)) }

    private fun readProject(c: android.database.Cursor) =
        Project(c.getString(0), c.getString(1), c.getInt(3) != 0, c.getString(2), c.getInt(4) != 0, c.getInt(5), if (c.isNull(6)) null else c.getDouble(6))

    private val projectColumns = "id, name, currency, archived, deletion_disabled, access_level, my_balance"

    fun projects(): List<Project> = readableDatabase.rows("SELECT $projectColumns FROM project ORDER BY archived, name COLLATE NOCASE", f = ::readProject)

    /** La liste lue du serveur remplace celle du téléphone ; un projet qui n'y est plus est oublié avec ses dépenses. */
    fun saveProjects(list: List<Project>) = tx { db ->
        val keep = list.map { it.id }.toSet()
        db.rows("SELECT id FROM project") { it.getString(0) }.filter { it !in keep }.forEach { db.forget(it) }
        list.forEach { db.upsertProject(it) }
        // Le solde ne vient que de la liste : la synchronisation d'un projet ne l'efface pas.
        list.forEach { p -> db.update("project", ContentValues().apply { put("my_balance", p.balance) }, "id=?", arrayOf(p.id)) }
    }

    /** Les projets qui ont des modifications à envoyer. */
    fun waitingProjects(): List<String> = readableDatabase.rows("SELECT DISTINCT pid FROM outbox") { it.getString(0) }

    /** Nombre de modifications pas encore envoyées, et de saisies refusées pas encore corrigées ni abandonnées, tous projets confondus : ce qu'une déconnexion effacerait. */
    fun waitingCount(): Int = readableDatabase.rows("SELECT (SELECT COUNT(*) FROM outbox WHERE $SHOWN) + (SELECT COUNT(*) FROM refusal)") { it.getInt(0) }[0]

    fun load(pid: String): ProjectData? {
        val db = readableDatabase
        val head = db.rows("SELECT $projectColumns, reimb, since, refused FROM project WHERE id=?", pid) {
            Triple(readProject(it), it.getLong(7) to !it.isNull(8), it.getInt(9))
        }.firstOrNull() ?: return null
        val all = db.bills(pid).sortedWith(compareByDescending<Bill> { it.timestamp }.thenByDescending { it.id })
        val live = all.filter { !it.deleted }.map { it.id }.toSet()
        val prev = db.rows("SELECT prev FROM visit WHERE pid=?", pid) { it.getLong(0) }.firstOrNull()
        val fresh = if (prev == null) emptyMap() else db.rows("SELECT id, kind FROM mark WHERE pid=? AND ts>?", pid, prev.toString()) { it.getLong(0) to it.getInt(1) }
            .filter { it.first in live }.toMap()
        return ProjectData(
            fresh = fresh,
            project = head.first,
            members = db.rows("SELECT id, name, weight, activated, user_id FROM member WHERE pid=? ORDER BY rowid", pid) {
                Member(it.getLong(0), it.getString(1), it.getDouble(2), it.getInt(3) != 0, it.getString(4))
            },
            paymentModes = db.rows("SELECT id, name, icon FROM mode WHERE pid=? ORDER BY rowid", pid) { Label(it.getLong(0), it.getString(1), it.getString(2)) },
            categories = db.rows("SELECT id, name, icon FROM category WHERE pid=? ORDER BY rowid", pid) { Label(it.getLong(0), it.getString(1), it.getString(2)) },
            reimbursementCategory = head.second.first,
            bills = all.filter { !it.deleted },
            trashed = all.filter { it.deleted },
            waiting = db.rows("SELECT bill_id FROM outbox WHERE pid=? AND $SHOWN", pid) { it.getLong(0) }.toSet(),
            refused = head.third,
            refusals = db.rows("SELECT seq, kind, json, status, body FROM refusal WHERE pid=? ORDER BY seq", pid) {
                runCatching { Refusal(it.getLong(0), it.getString(1), parseBill(JSONObject(it.getString(2))), it.getInt(3), askedIn(it.getString(4))) }.getOrNull()
            }.filterNotNull(),
            synced = head.second.second,
        )
    }

    /** La personne ouvre le projet : un passage, ou la suite du précédent s'il date de moins de [VISIT_WINDOW]. Pas la synchronisation en arrière-plan, ni le widget. */
    fun visit(pid: String, now: Long = System.currentTimeMillis()) = tx { db ->
        val old = db.rows("SELECT prev, last FROM visit WHERE pid=?", pid) { it.getLong(0) to it.getLong(1) }.firstOrNull()
        val (prev, last) = visitAt(old, now)
        db.insertWithOnConflict("visit", null, ContentValues().apply { put("pid", pid); put("prev", prev); put("last", last) }, SQLiteDatabase.CONFLICT_REPLACE)
        db.delete("mark", "pid=? AND ts<=?", arrayOf(pid, prev.toString()))
    }

    /** La personne quitte l'écran : ce que la synchronisation a apporté pendant la visite est vu, et ne reviendra pas à la suivante. */
    fun left(pid: String, now: Long = System.currentTimeMillis()) = tx { db -> db.execSQL("UPDATE visit SET last=? WHERE pid=?", arrayOf<Any>(now, pid)) }

    fun clearRefused(pid: String) { tx { db ->
        db.execSQL("UPDATE project SET refused=0 WHERE id=?", arrayOf(pid))
        db.delete("refusal", "pid=?", arrayOf(pid))
    } }

    /** La personne abandonne une saisie refusée, ou vient de la corriger : elle ne se montre plus. */
    fun dropRefusal(pid: String, seq: Long) { tx { db ->
        if (db.delete("refusal", "pid=? AND seq=?", arrayOf(pid, seq.toString())) > 0) {
            db.execSQL("UPDATE project SET refused=MAX(refused-1, 0) WHERE id=?", arrayOf(pid))
        }
    } }

    private fun SQLiteDatabase.putBill(pid: String, b: Bill) =
        insertWithOnConflict("bill", null, ContentValues().apply { put("pid", pid); put("id", b.id); put("json", billJson(b).toString()) }, SQLiteDatabase.CONFLICT_REPLACE)

    private fun SQLiteDatabase.queue(pid: String, billId: Long, kind: String, body: String) =
        insert("outbox", null, ContentValues().apply {
            put("pid", pid); put("bill_id", billId); put("kind", kind); put("key", UUID.randomUUID().toString()); put("body", body)
        })

    /**
     * Enregistre une saisie et la met dans la file. id 0 : nouvelle dépense, qui reçoit un identifiant
     * provisoire négatif. Une dépense garde au plus une opération en attente : la dernière saisie la remplace.
     * opened, asked : la dépense telle que le formulaire l'a ouverte, et les champs d'une saisie refusée ([rebase]).
     */
    fun saveBill(pid: String, bill: Bill, opened: Bill? = null, asked: Set<String> = emptySet()) = tx { db ->
        // Provisoire : l'opposé de l'heure, jamais réutilisé, même pour plusieurs dépenses créées dans la même
        // milliseconde (un ticket saisi par articles). Une dépense ouverte sous son identifiant provisoire
        // et envoyée entre-temps est retrouvée sous celui du serveur.
        val typed = if (bill.id == 0L) bill.copy(id = provisional.updateAndGet { minOf(-System.currentTimeMillis(), it - 1) }) else bill.copy(id = renamed[pid to bill.id] ?: bill.id)
        // Modifiée juste après sa sortie de la corbeille, avant l'envoi : la restauration part avec la modification.
        val queued = db.rows("SELECT body FROM outbox WHERE pid=? AND bill_id=? AND kind<>'piece'", pid, typed.id.toString()) { it.getString(0) }
            .mapNotNull { runCatching { JSONObject(it) }.getOrNull() }
        val stored = db.rows("SELECT json FROM bill WHERE pid=? AND id=?", pid, typed.id.toString()) { parseBill(JSONObject(it.getString(0))) }.firstOrNull()
        val b = if (opened != null && stored != null) rebase(typed, opened, stored, asked) else typed
        // Une saisie refusée repart même égale à la copie : après un refus, celle-ci garde la saisie tant que le serveur n'est pas relu.
        val waiting = if (opened == null || asked.isEmpty()) queued else queued + JSONObject().apply { asked.forEach { put(it, true) } }
        val sent = sentBody(b, stored, waiting, waiting.any { it.has("deleted") })
        if (sent.length() == 0) return@tx b.id // rien de changé, rien à envoyer
        val body = sent.toString()
        db.putBill(pid, b)
        val set = ContentValues().apply { put("body", body) }
        if (db.update("outbox", set, "pid=? AND bill_id=? AND kind<>'piece'", arrayOf(pid, b.id.toString())) == 0) {
            db.queue(pid, b.id, if (b.id < 0) Op.CREATE else Op.PATCH, body)
        }
        b.id
    }

    /** Met en file la photo d'un ticket, à joindre à la dépense après son envoi. */
    fun queuePiece(pid: String, billId: Long, path: String) = tx { db -> db.queue(pid, billId, Op.PIECE, path) }

    /**
     * Efface les photos de ticket qu'aucune opération n'attend plus (formulaire quitté, dépense jetée avant l'envoi,
     * projet oublié). Après un jour seulement : celle d'un formulaire encore ouvert n'est pas encore en file.
     */
    fun sweepPieces() {
        val waiting = readableDatabase.rows("SELECT body FROM outbox WHERE kind='piece'") { it.getString(0) }.toSet()
        java.io.File(app.filesDir, "tickets").listFiles()
            ?.filter { it.path !in waiting && System.currentTimeMillis() - it.lastModified() > 86_400_000 }?.forEach { it.delete() }
    }

    /** Sort une dépense de la corbeille : le serveur ne change que ce champ. */
    fun restoreBill(pid: String, bill: Bill) = tx { db ->
        db.putBill(pid, bill.copy(deleted = false))
        db.delete("outbox", "pid=? AND bill_id=? AND kind<>'piece'", arrayOf(pid, bill.id.toString()))
        db.queue(pid, bill.id, Op.PATCH, RESTORE)
    }

    /**
     * Met une dépense à la corbeille. Jamais envoyée au serveur, elle disparaît simplement.
     * Sa photo reste en file et part avant la suppression : la dépense peut encore être restaurée.
     */
    fun trashBill(pid: String, old: Long) = tx { db ->
        val id = renamed[pid to old] ?: old
        // Déjà partie sans réponse : l'oublier laisserait la dépense sur le serveur, d'où elle reviendrait.
        if (id < 0) db.execSQL("UPDATE outbox SET kind='drop' WHERE pid=? AND bill_id=? AND kind='create' AND sent IS NOT NULL", arrayOf<Any>(pid, id))
        db.delete("outbox", "pid=? AND bill_id=? AND kind NOT IN ('piece', 'drop')", arrayOf(pid, id.toString()))
        db.delete("bill", "pid=? AND id=?", arrayOf(pid, id.toString()))
        if (id > 0) db.queue(pid, id, Op.DELETE, "")
    }

    // --- Local : ce que la synchronisation lit et écrit ---

    override fun nextOp(pid: String): Op? =
        readableDatabase.rows("SELECT seq, bill_id, kind, key, body FROM outbox WHERE pid=? ORDER BY seq LIMIT 1", pid) {
            Op(it.getLong(0), it.getLong(1), it.getString(2), it.getString(3), it.getString(4))
        }.firstOrNull()

    override fun sending(op: Op): Boolean =
        writableDatabase.update("outbox", ContentValues().apply { put("sent", op.body) }, "seq=? AND sent IS NULL", arrayOf(op.seq.toString())) > 0

    override fun unsent(op: Op) { tx { db ->
        db.delete("outbox", "seq=? AND kind='drop'", arrayOf(op.seq.toString())) // jetée pendant l'essai : plus rien à en dire
        db.execSQL("UPDATE outbox SET sent=NULL WHERE seq=?", arrayOf<Any>(op.seq))
    } }

    override fun done(pid: String, op: Op, bill: Bill?) {
        tx { db ->
            // Ce que la file dit maintenant : une saisie faite pendant l'envoi a pu changer l'opération, ou la retirer.
            // Projet oublié entre-temps (déconnexion pendant l'envoi) : plus rien à noter, surtout pas dans la file.
            if (db.rows("SELECT 1 FROM project WHERE id=?", pid) { 1 }.isEmpty()) return@tx
            val (now, sent) = db.rows("SELECT body, sent FROM outbox WHERE seq=? AND kind=?", op.seq.toString(), op.kind) {
                it.getString(0) to (if (it.isNull(1)) op.body else it.getString(1))
            }.firstOrNull() ?: (null to op.body)
            if (op.kind != Op.CREATE || bill == null) {
                if (now == op.body) {
                    db.delete("outbox", "seq=?", arrayOf(op.seq.toString()))
                    bill?.let { db.putBill(pid, it) }
                }
                return@tx
            }
            // La dépense provisoire devient celle du serveur.
            db.delete("outbox", "seq=?", arrayOf(op.seq.toString()))
            db.delete("bill", "pid=? AND id=?", arrayOf(pid, op.billId.toString()))
            renamed[pid to op.billId] = bill.id
            db.execSQL("UPDATE outbox SET bill_id=? WHERE pid=? AND bill_id=? AND kind='piece'", arrayOf<Any>(bill.id, pid, op.billId))
            if (now == null) { // mise à la corbeille pendant l'envoi
                db.queue(pid, bill.id, Op.DELETE, "")
                return@tx
            }
            // Le serveur a pu créer une version plus ancienne que la file (saisie pendant l'envoi, ou rejeu d'une
            // clé dont la réponse s'était perdue) : ce que la personne a changé depuis repart alors en modification.
            val left = leftover(sent, now, bill)
            db.putBill(pid, parseBill(billJson(bill).apply { left.keys().forEach { put(it, left.get(it)) } }))
            if (left.length() > 0) db.queue(pid, bill.id, Op.PATCH, left.toString())
        }
    }

    override fun refused(pid: String, op: Op, status: Int) {
        tx { db ->
            // Une saisie plus récente a remplacé celle que le serveur refuse : elle garde sa chance.
            if (db.delete("outbox", "seq=? AND body=? AND kind=?", arrayOf(op.seq.toString(), op.body, op.kind)) == 0) {
                db.execSQL("UPDATE outbox SET sent=NULL WHERE seq=?", arrayOf<Any>(op.seq)) // refusée : le serveur n'a rien créé
                return@tx
            }
            // La dépense du téléphone est la saisie telle que la personne l'a faite : gardée pour la lui montrer, avant que la relecture ne l'écrase.
            db.rows("SELECT json FROM bill WHERE pid=? AND id=?", pid, op.billId.toString()) { it.getString(0) }.firstOrNull()?.let { json ->
                db.insertWithOnConflict("refusal", null, ContentValues().apply {
                    put("seq", op.seq); put("pid", pid); put("kind", op.kind); put("json", json); put("status", status); put("body", op.body)
                }, SQLiteDatabase.CONFLICT_REPLACE)
            }
            if (op.kind == Op.CREATE) db.delete("bill", "pid=? AND id=?", arrayOf(pid, op.billId.toString()))
            // La copie du téléphone n'est plus celle du serveur : tout relire, même si le réseau tombe avant la fin de ce passage.
            db.execSQL("UPDATE project SET refused=refused+1, since=CASE WHEN since IS NULL THEN NULL ELSE 0 END WHERE id=?", arrayOf(pid))
        }
    }

    override fun since(pid: String): Long? =
        readableDatabase.rows("SELECT since FROM project WHERE id=?", pid) { if (it.isNull(0)) null else it.getLong(0) }.firstOrNull()

    override fun billIds(pid: String): Set<Long> =
        readableDatabase.rows("SELECT id FROM bill WHERE pid=? AND id>0", pid) { it.getLong(0) }.toSet()

    override fun applyPull(pid: String, answer: SyncAnswer) {
        tx { db ->
            // Projet oublié entre-temps (déconnexion pendant la lecture) : ne rien réécrire.
            if (db.rows("SELECT 1 FROM project WHERE id=?", pid) { 1 }.isEmpty()) return@tx
            val tracking = db.rows("SELECT since FROM project WHERE id=?", pid) { !it.isNull(0) }.first()
            val known = if (tracking && answer.bills.isNotEmpty()) db.bills(pid).associateBy { it.id } else emptyMap()
            db.upsertProject(answer.project)
            db.update("project", ContentValues().apply { put("reimb", answer.reimbursementCategory); put("since", answer.nextSince) }, "id=?", arrayOf(pid))
            db.delete("member", "pid=?", arrayOf(pid))
            answer.members.forEach {
                db.insert("member", null, ContentValues().apply { put("pid", pid); put("id", it.id); put("name", it.name); put("weight", it.weight); put("activated", it.activated); put("user_id", it.userId) })
            }
            db.delete("category", "pid=?", arrayOf(pid))
            answer.categories.forEach { db.insert("category", null, ContentValues().apply { put("pid", pid); put("id", it.id); put("name", it.name); put("icon", it.icon) }) }
            db.delete("mode", "pid=?", arrayOf(pid))
            answer.paymentModes.forEach { db.insert("mode", null, ContentValues().apply { put("pid", pid); put("id", it.id); put("name", it.name); put("icon", it.icon) }) }
            // Une dépense dont une saisie attend encore (faite pendant cette lecture) garde sa version du téléphone.
            val waiting = db.rows("SELECT bill_id FROM outbox WHERE pid=?", pid) { it.getLong(0) }.toSet()
            val now = System.currentTimeMillis()
            marksOf(known, answer.bills, waiting, tracking).forEach { (id, kind) ->
                // Nouvelle puis changée avant d'être vue : elle reste nouvelle.
                val was = db.rows("SELECT kind FROM mark WHERE pid=? AND id=?", pid, id.toString()) { it.getInt(0) }.firstOrNull()
                db.insertWithOnConflict("mark", null, ContentValues().apply { put("pid", pid); put("id", id); put("kind", minOf(kind, was ?: kind)); put("ts", now) }, SQLiteDatabase.CONFLICT_REPLACE)
            }
            answer.bills.filter { it.id !in waiting }.forEach { db.putBill(pid, it) }
            db.rows("SELECT id FROM bill WHERE pid=? AND id>0", pid) { it.getLong(0) }
                .filter { it !in answer.billIds && it !in waiting }
                .forEach { db.delete("bill", "pid=? AND id=?", arrayOf(pid, it.toString())) }
        }
    }

    companion object {
        const val NAME = "ardoise.db"

        @SuppressLint("StaticFieldLeak") // le contexte gardé est celui de l'appli, qui vit autant que la base
        @Volatile private var one: Base? = null

        /** La seule base de l'appli : l'écran et l'envoi en arrière-plan partagent la même. */
        fun get(context: Context): Base = one ?: synchronized(this) { one ?: Base(context.applicationContext).also { one = it } }
    }
}
