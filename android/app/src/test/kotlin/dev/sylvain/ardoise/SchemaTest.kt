package dev.sylvain.ardoise

import java.sql.DriverManager
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** La base du téléphone : une version publiée puis mise à jour doit valoir une installation neuve. */
class SchemaTest {
    // Le schéma de chaque version publiée, figé : ne plus y toucher. Une release qui change SCHEMA ajoute sa ligne.
    private val tables3 = listOf(
        "CREATE TABLE project(id TEXT PRIMARY KEY, name TEXT NOT NULL, currency TEXT NOT NULL, archived INTEGER NOT NULL, " +
            "deletion_disabled INTEGER NOT NULL, access_level INTEGER NOT NULL, reimb INTEGER NOT NULL DEFAULT 0, " +
            "since INTEGER, refused INTEGER NOT NULL DEFAULT 0)",
        "CREATE TABLE member(pid TEXT NOT NULL, id INTEGER NOT NULL, name TEXT NOT NULL, weight REAL NOT NULL, activated INTEGER NOT NULL, user_id TEXT, PRIMARY KEY(pid, id))",
        "CREATE TABLE mode(pid TEXT NOT NULL, id INTEGER NOT NULL, name TEXT NOT NULL, PRIMARY KEY(pid, id))",
        "CREATE TABLE category(pid TEXT NOT NULL, id INTEGER NOT NULL, name TEXT NOT NULL, PRIMARY KEY(pid, id))",
        "CREATE TABLE bill(pid TEXT NOT NULL, id INTEGER NOT NULL, json TEXT NOT NULL, PRIMARY KEY(pid, id))",
        "CREATE TABLE outbox(seq INTEGER PRIMARY KEY AUTOINCREMENT, pid TEXT NOT NULL, bill_id INTEGER NOT NULL, kind TEXT NOT NULL, key TEXT NOT NULL, body TEXT NOT NULL)",
    )
    private val tables5 = tables3 + listOf(
        "CREATE TABLE mark(pid TEXT NOT NULL, id INTEGER NOT NULL, kind INTEGER NOT NULL, ts INTEGER NOT NULL, PRIMARY KEY(pid, id))",
        "CREATE TABLE visit(pid TEXT PRIMARY KEY, prev INTEGER NOT NULL, last INTEGER NOT NULL)",
    )
    private val icons = listOf("category", "mode").map { "ALTER TABLE $it ADD COLUMN icon TEXT NOT NULL DEFAULT ''" }
    private val refusal = "CREATE TABLE refusal(seq INTEGER PRIMARY KEY, pid TEXT NOT NULL, kind TEXT NOT NULL, json TEXT NOT NULL, status INTEGER NOT NULL)"
    private val sent = listOf("ALTER TABLE outbox ADD COLUMN sent TEXT", "ALTER TABLE refusal ADD COLUMN body TEXT NOT NULL DEFAULT ''")
    private val gone = sent + "UPDATE outbox SET sent='' WHERE kind='create'"
    private val balance = "ALTER TABLE project ADD COLUMN my_balance REAL"
    private val published = mapOf(
        3 to tables3, // 0.1.0
        4 to tables3, // mêmes tables, tout est relu pour le pas des répétitions
        5 to tables5, // repères de nouveautés : mark et visit
        6 to tables5, // mêmes tables, tout est relu pour les dates sautées
        7 to tables5 + icons, // icône des catégories et des moyens de paiement
        8 to tables5 + icons + refusal, // saisies refusées gardées pour être montrées
        9 to tables5 + icons + refusal, // mêmes tables, tout est relu pour les sorties des archives
        10 to tables5 + icons + refusal + balance, // mon solde par projet
        11 to tables5 + icons + refusal + balance + sent, // création déjà partie, corps d'une saisie refusée
    )

    /** Les colonnes de chaque table, dans l'ordre, une fois les ordres passés sur une base vide. */
    private fun columns(orders: List<String>): Map<String, List<String>> =
        DriverManager.getConnection("jdbc:sqlite::memory:").use { db ->
            db.createStatement().use { st ->
                orders.forEach { st.execute(it) }
                val tables = buildList {
                    st.executeQuery("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name").use { while (it.next()) add(it.getString(1)) }
                }
                tables.associateWith { table ->
                    buildList {
                        st.executeQuery("PRAGMA table_info($table)").use {
                            while (it.next()) add(listOf("name", "type", "notnull", "dflt_value", "pk").joinToString(" ") { c -> it.getString(c).orEmpty() })
                        }
                    }
                }
            }
        }

    @Test fun miseAJourDepuisChaqueVersionPubliee() {
        val fresh = columns(schema(0))
        assertEquals(9, fresh.size)
        assertTrue("SCHEMA $SCHEMA n'a pas sa ligne dans published", SCHEMA in published)
        published.forEach { (version, orders) -> assertEquals("depuis la version $version", fresh, columns(orders + schema(version))) }
    }

    @Test fun lePasDesRepetitionsFaitToutRelire() {
        assertEquals("UPDATE project SET since=NULL", schema(3).first())
        assertEquals(10, schema(4).size) // tout relire, les deux tables des nouveautés, les deux colonnes d'icône, la table des refus, le solde, les trois ordres de la 11
        assertEquals(listOf("UPDATE project SET since=NULL") + icons + refusal + balance + gone, schema(5))
        assertEquals(listOf("UPDATE project SET since=NULL") + icons + refusal + balance + gone, schema(6))
        assertEquals(listOf("UPDATE project SET since=NULL", refusal, balance) + gone, schema(7))
        assertEquals(listOf("UPDATE project SET since=NULL", balance) + gone, schema(8))
        assertEquals(listOf(balance) + gone, schema(9))
        assertEquals(gone, schema(10))
        assertEquals(emptyList<String>(), schema(11))
    }
}
