package dev.sylvain.ardoise

import android.content.ContentValues
import android.content.Context
import android.database.sqlite.SQLiteDatabase
import android.database.sqlite.SQLiteOpenHelper
import org.json.JSONObject
import java.util.UUID

/** Ce que l'écran d'un projet montre, lu d'un coup dans la base du téléphone. */
data class ProjectData(
    val project: Project,
    val members: List<Member>,
    val categories: List<Label>,
    val reimbursementCategory: Long,
    val bills: List<Bill>, // hors corbeille, la plus récente d'abord
    val waiting: Set<Long>, // dépenses dont une modification n'est pas encore envoyée
    val refused: Int, // modifications que le serveur a refusées depuis la dernière lecture
    val synced: Boolean, // déjà lu une fois du serveur
)

/**
 * La copie des projets sur le téléphone, et la file des modifications à envoyer.
 * Une dépense est gardée telle que le serveur la décrit (JSON). Appels bloquants.
 */
class Base(context: Context) : SQLiteOpenHelper(context, NAME, null, 1), Local {
    override fun onCreate(db: SQLiteDatabase) {
        db.execSQL(
            "CREATE TABLE project(id TEXT PRIMARY KEY, name TEXT NOT NULL, currency TEXT NOT NULL, archived INTEGER NOT NULL, " +
                "deletion_disabled INTEGER NOT NULL, access_level INTEGER NOT NULL, reimb INTEGER NOT NULL DEFAULT 0, " +
                "since INTEGER, refused INTEGER NOT NULL DEFAULT 0)",
        )
        db.execSQL("CREATE TABLE member(pid TEXT NOT NULL, id INTEGER NOT NULL, name TEXT NOT NULL, weight REAL NOT NULL, activated INTEGER NOT NULL, PRIMARY KEY(pid, id))")
        db.execSQL("CREATE TABLE category(pid TEXT NOT NULL, id INTEGER NOT NULL, name TEXT NOT NULL, PRIMARY KEY(pid, id))")
        db.execSQL("CREATE TABLE bill(pid TEXT NOT NULL, id INTEGER NOT NULL, json TEXT NOT NULL, PRIMARY KEY(pid, id))")
        db.execSQL("CREATE TABLE outbox(seq INTEGER PRIMARY KEY AUTOINCREMENT, pid TEXT NOT NULL, bill_id INTEGER NOT NULL, kind TEXT NOT NULL, key TEXT NOT NULL, body TEXT NOT NULL)")
    }

    override fun onUpgrade(db: SQLiteDatabase, old: Int, new: Int) = Unit

    private fun <T> tx(block: (SQLiteDatabase) -> T): T {
        val db = writableDatabase
        db.beginTransaction()
        try {
            return block(db).also { db.setTransactionSuccessful() }
        } finally {
            db.endTransaction()
        }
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
        listOf("project" to "id", "member" to "pid", "category" to "pid", "bill" to "pid", "outbox" to "pid").forEach { (t, c) -> delete(t, "$c=?", arrayOf(pid)) }

    private fun readProject(c: android.database.Cursor) =
        Project(c.getString(0), c.getString(1), c.getInt(3) != 0, c.getString(2), c.getInt(4) != 0, c.getInt(5))

    private val projectColumns = "id, name, currency, archived, deletion_disabled, access_level"

    fun projects(): List<Project> = readableDatabase.rows("SELECT $projectColumns FROM project ORDER BY archived, name COLLATE NOCASE", f = ::readProject)

    /** La liste lue du serveur remplace celle du téléphone ; un projet qui n'y est plus est oublié avec ses dépenses. */
    fun saveProjects(list: List<Project>) = tx { db ->
        val keep = list.map { it.id }.toSet()
        db.rows("SELECT id FROM project") { it.getString(0) }.filter { it !in keep }.forEach { db.forget(it) }
        list.forEach { db.upsertProject(it) }
    }

    /** Nombre de modifications pas encore envoyées, tous projets confondus. */
    fun waitingCount(): Int = readableDatabase.rows("SELECT COUNT(*) FROM outbox") { it.getInt(0) }[0]

    fun load(pid: String): ProjectData? {
        val db = readableDatabase
        val head = db.rows("SELECT $projectColumns, reimb, since, refused FROM project WHERE id=?", pid) {
            Triple(readProject(it), it.getLong(6) to !it.isNull(7), it.getInt(8))
        }.firstOrNull() ?: return null
        return ProjectData(
            project = head.first,
            members = db.rows("SELECT id, name, weight, activated FROM member WHERE pid=? ORDER BY rowid", pid) {
                Member(it.getLong(0), it.getString(1), it.getDouble(2), it.getInt(3) != 0)
            },
            categories = db.rows("SELECT id, name FROM category WHERE pid=? ORDER BY rowid", pid) { Label(it.getLong(0), it.getString(1)) },
            reimbursementCategory = head.second.first,
            bills = db.rows("SELECT json FROM bill WHERE pid=?", pid) { parseBill(JSONObject(it.getString(0))) }
                .filter { !it.deleted }.sortedWith(compareByDescending<Bill> { it.timestamp }.thenByDescending { it.id }),
            waiting = db.rows("SELECT bill_id FROM outbox WHERE pid=?", pid) { it.getLong(0) }.toSet(),
            refused = head.third,
            synced = head.second.second,
        )
    }

    fun clearRefused(pid: String) {
        writableDatabase.execSQL("UPDATE project SET refused=0 WHERE id=?", arrayOf(pid))
    }

    private fun SQLiteDatabase.putBill(pid: String, b: Bill) =
        insertWithOnConflict("bill", null, ContentValues().apply { put("pid", pid); put("id", b.id); put("json", billJson(b).toString()) }, SQLiteDatabase.CONFLICT_REPLACE)

    private fun SQLiteDatabase.queue(pid: String, billId: Long, kind: String, body: String) =
        insert("outbox", null, ContentValues().apply {
            put("pid", pid); put("bill_id", billId); put("kind", kind); put("key", UUID.randomUUID().toString()); put("body", body)
        })

    /**
     * Enregistre une saisie et la met dans la file. id 0 : nouvelle dépense, qui reçoit un identifiant
     * provisoire négatif. Une dépense garde au plus une opération en attente : la dernière saisie la remplace.
     */
    fun saveBill(pid: String, bill: Bill) = tx { db ->
        val b = if (bill.id != 0L) bill else
            bill.copy(id = minOf(-1L, db.rows("SELECT MIN(id) FROM bill WHERE pid=?", pid) { it.getLong(0) }[0] - 1))
        val body = billJson(b).apply { remove("id"); remove("deleted") }.toString()
        db.putBill(pid, b)
        val set = ContentValues().apply { put("body", body) }
        if (db.update("outbox", set, "pid=? AND bill_id=?", arrayOf(pid, b.id.toString())) == 0) {
            db.queue(pid, b.id, if (b.id < 0) Op.CREATE else Op.PATCH, body)
        }
    }

    /** Met une dépense à la corbeille. Jamais envoyée au serveur, elle disparaît simplement. */
    fun trashBill(pid: String, id: Long) = tx { db ->
        db.delete("outbox", "pid=? AND bill_id=?", arrayOf(pid, id.toString()))
        db.delete("bill", "pid=? AND id=?", arrayOf(pid, id.toString()))
        if (id > 0) db.queue(pid, id, Op.DELETE, "")
    }

    // --- Local : ce que la synchronisation lit et écrit ---

    override fun nextOp(pid: String): Op? =
        readableDatabase.rows("SELECT seq, bill_id, kind, key, body FROM outbox WHERE pid=? ORDER BY seq LIMIT 1", pid) {
            Op(it.getLong(0), it.getLong(1), it.getString(2), it.getString(3), it.getString(4))
        }.firstOrNull()

    override fun done(pid: String, op: Op, bill: Bill?) {
        tx { db ->
            // Une saisie faite pendant l'envoi a changé l'opération : elle reste, pour repartir ensuite.
            val sent = db.delete("outbox", "seq=? AND body=?", arrayOf(op.seq.toString(), op.body)) == 1
            if (op.kind == Op.CREATE && bill != null) {
                // La dépense provisoire devient celle du serveur ; une saisie restée en file la suit, en modification.
                val local = db.rows("SELECT json FROM bill WHERE pid=? AND id=?", pid, op.billId.toString()) { parseBill(JSONObject(it.getString(0))) }.firstOrNull()
                db.delete("bill", "pid=? AND id=?", arrayOf(pid, op.billId.toString()))
                if (sent || local == null) {
                    db.delete("outbox", "seq=?", arrayOf(op.seq.toString()))
                    if (local != null || sent) db.putBill(pid, bill)
                    if (local == null && !sent) db.queue(pid, bill.id, Op.DELETE, "") // supprimée pendant l'envoi
                } else {
                    db.putBill(pid, local.copy(id = bill.id))
                    db.update("outbox", ContentValues().apply { put("bill_id", bill.id); put("kind", Op.PATCH) }, "seq=?", arrayOf(op.seq.toString()))
                }
            } else if (sent && bill != null) {
                db.putBill(pid, bill)
            }
        }
    }

    override fun refused(pid: String, op: Op) {
        tx { db ->
            db.delete("outbox", "seq=?", arrayOf(op.seq.toString()))
            if (op.kind == Op.CREATE) db.delete("bill", "pid=? AND id=?", arrayOf(pid, op.billId.toString()))
            db.execSQL("UPDATE project SET refused=refused+1 WHERE id=?", arrayOf(pid))
        }
    }

    override fun since(pid: String): Long? =
        readableDatabase.rows("SELECT since FROM project WHERE id=?", pid) { if (it.isNull(0)) null else it.getLong(0) }.firstOrNull()

    override fun billIds(pid: String): Set<Long> =
        readableDatabase.rows("SELECT id FROM bill WHERE pid=? AND id>0", pid) { it.getLong(0) }.toSet()

    override fun applyPull(pid: String, answer: SyncAnswer) {
        tx { db ->
            db.upsertProject(answer.project)
            db.update("project", ContentValues().apply { put("reimb", answer.reimbursementCategory); put("since", answer.nextSince) }, "id=?", arrayOf(pid))
            db.delete("member", "pid=?", arrayOf(pid))
            answer.members.forEach {
                db.insert("member", null, ContentValues().apply { put("pid", pid); put("id", it.id); put("name", it.name); put("weight", it.weight); put("activated", it.activated) })
            }
            db.delete("category", "pid=?", arrayOf(pid))
            answer.categories.forEach { db.insert("category", null, ContentValues().apply { put("pid", pid); put("id", it.id); put("name", it.name) }) }
            // Une dépense dont une saisie attend encore (faite pendant cette lecture) garde sa version du téléphone.
            val waiting = db.rows("SELECT bill_id FROM outbox WHERE pid=?", pid) { it.getLong(0) }.toSet()
            answer.bills.filter { it.id !in waiting }.forEach { db.putBill(pid, it) }
            db.rows("SELECT id FROM bill WHERE pid=? AND id>0", pid) { it.getLong(0) }
                .filter { it !in answer.billIds && it !in waiting }
                .forEach { db.delete("bill", "pid=? AND id=?", arrayOf(pid, it.toString())) }
        }
    }

    companion object {
        const val NAME = "ardoise.db"
    }
}
