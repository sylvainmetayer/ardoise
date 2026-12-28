package dev.sylvain.ardoise

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.IOException

class SyncTest {
    @Test fun repetitionInconnueJamaisEnvoyee() {
        val old = parseBill(org.json.JSONObject("""{"id":1,"what":"x","amount":1,"timestamp":1,"payer_id":1,"ower_ids":[1]}"""))
        assertFalse(billJson(old).has("repeat"))
        val known = parseBill(billJson(old.copy(repeat = "m", repeatUntil = "2027-01-31")))
        assertEquals("m" to "2027-01-31", known.repeat to known.repeatUntil)
        assertEquals("", billJson(known.copy(repeatUntil = null)).getString("repeat_until"))
    }

    @Test fun pasDeRepetitionEnvoyeSiRienNaChange() {
        val stored = Bill(7, "x", "", 10.0, 1, 1, listOf(1), 0, 0, repeat = "m", repeatUntil = "2027-01-31", repeatFreq = 3)
        fun sent(b: Bill, queued: List<String> = emptyList()) = sentBody(b, stored, queued.map { org.json.JSONObject(it) }, false)
        // Autre champ modifié : ni le rythme ni le pas ne partent, le serveur garde les siens (jamais remis à 1).
        val same = sent(stored.copy(what = "y"))
        assertEquals(listOf(false, false, false), listOf("repeat", "repeat_until", "repeat_freq").map { same.has(it) })
        assertEquals("y", same.getString("what"))
        // Pas changé : il part, seul.
        val changed = sent(stored.copy(repeatFreq = 6))
        assertEquals(6, changed.getInt("repeat_freq"))
        assertFalse(changed.has("repeat"))
        // Déjà en file, et remis comme la copie : il part encore, sinon la file perdrait le changement.
        assertEquals(3, sent(stored, listOf("""{"repeat_freq":6}""")).getInt("repeat_freq"))
        // Date sautée : elle part seule quand elle change, vide pour la remettre, et jamais sinon (un ancien serveur la refuserait).
        assertFalse(same.has("repeat_skip"))
        val skipped = sent(stored.copy(repeatSkip = "2026-12-31"))
        assertEquals("2026-12-31", skipped.getString("repeat_skip"))
        assertFalse(skipped.has("repeat"))
        assertEquals("", sent(stored, listOf("""{"repeat_skip":"2026-12-31"}""")).getString("repeat_skip"))
        assertEquals("2026-12-31", parseBill(billJson(stored.copy(repeatSkip = "2026-12-31"))).repeatSkip)
        // Nouvelle dépense : tout part.
        val created = sentBody(stored.copy(id = -1), null, emptyList(), false)
        assertEquals(listOf(3, "m"), listOf(created.getInt("repeat_freq"), created.getString("repeat")))
        assertFalse(created.has("id"))
    }

    private fun bill(id: Long, what: String = "x") = Bill(id, what, "", 10.0, 1_800_000_000, 1, listOf(1), 0, 0)
    private val project = Project("p", "P", false)

    /** Un faux serveur : ses dépenses, ce qu'on lui a demandé, et des pannes à la demande. */
    private class Server(val project: Project) : Remote {
        val bills = LinkedHashMap<Long, Bill>()
        val keys = HashMap<String, Long>()
        val calls = mutableListOf<String>()
        var down = false
        var refuse = 0
        private var next = 100L
        private fun check() {
            if (down) throw IOException("hors ligne")
            if (refuse != 0) throw ApiException(refuse, "refus")
        }
        override fun sync(pid: String, since: Long?): SyncAnswer {
            calls += "sync $since"
            if (down) throw IOException("hors ligne")
            val sent = if (since == null) bills.values.toList() else bills.values.filter { it.timestamp > since }
            return SyncAnswer(50, project, listOf(Member(1, "A", 1.0, true)), emptyList(), emptyList(), -11, sent, bills.keys.toSet())
        }
        override fun createBill(pid: String, key: String, body: String): Bill {
            calls += "create"
            check()
            keys[key]?.let { return bills.getValue(it) } // rejeu : la même dépense
            val b = parseBill(org.json.JSONObject(body)).copy(id = next++)
            bills[b.id] = b
            keys[key] = b.id
            return b
        }
        override fun patchBill(pid: String, id: Long, body: String): Bill {
            calls += "patch $id"
            check()
            val b = parseBill(org.json.JSONObject(body)).copy(id = id)
            bills[id] = b
            return b
        }
        override fun putAttachment(pid: String, id: Long, file: ByteArray) {
            calls += "piece $id ${file.size}"
            check()
        }
        override fun deleteBill(pid: String, id: Long) {
            calls += "delete $id"
            check()
            bills[id] = bills.getValue(id).copy(deleted = true)
        }
    }

    /** La base du téléphone, en mémoire. */
    private class Phone : Local {
        val bills = HashMap<Long, Bill>()
        val ops = mutableListOf<Op>()
        var since: Long? = null
        var refused = 0
        val refusedStatus = mutableListOf<Int>()
        override fun nextOp(pid: String) = ops.firstOrNull()
        val sent = mutableSetOf<Long>()
        override fun sending(op: Op) = sent.add(op.seq)
        override fun unsent(op: Op) { sent.remove(op.seq) }
        override fun done(pid: String, op: Op, bill: Bill?) {
            ops.remove(op)
            if (op.kind == Op.CREATE) bills.remove(op.billId)
            // Comme la base : la photo en attente suit la dépense sous son identifiant du serveur.
            if (op.kind == Op.CREATE && bill != null) ops.replaceAll { if (it.kind == Op.PIECE && it.billId == op.billId) it.copy(billId = bill.id) else it }
            bill?.let { bills[it.id] = it }
        }
        override fun refused(pid: String, op: Op, status: Int) {
            refusedStatus += status
            ops.remove(op)
            if (op.kind == Op.CREATE) bills.remove(op.billId)
            refused++
        }
        override fun since(pid: String) = since
        override fun billIds(pid: String) = bills.keys.filter { it > 0 }.toSet()
        override fun applyPull(pid: String, answer: SyncAnswer) {
            answer.bills.forEach { bills[it.id] = it }
            bills.keys.filter { it > 0 && it !in answer.billIds }.forEach { bills.remove(it) }
            since = answer.nextSince
        }
        fun create(b: Bill, key: String) {
            bills[b.id] = b
            ops += Op(ops.size + 1L, b.id, Op.CREATE, key, billJson(b).toString())
        }
    }

    @Test fun photoDuTicketApresLaDepense() {
        val photo = java.io.File.createTempFile("ticket", ".jpg").apply { writeBytes(ByteArray(7)) }
        val server = Server(project)
        val phone = Phone()
        phone.create(bill(-1, "courses"), "cle-de-seize-car-9")
        phone.ops += Op(2, -1, Op.PIECE, "", photo.path)
        synchronize("p", phone, server)
        assertEquals("la photo part après la création, sous l'identifiant du serveur", listOf("create", "piece 100 7"), server.calls.take(2))
        assertTrue(phone.ops.isEmpty())
        assertFalse("envoyée, la photo ne reste pas sur le téléphone", photo.exists())

        // Création refusée : la photo n'a plus de dépense, elle est retirée sans appel ; pièce refusée : retirée sans être comptée, la dépense est enregistrée.
        val orphan = java.io.File.createTempFile("ticket", ".jpg")
        phone.ops += Op(3, -2, Op.PIECE, "", orphan.path)
        val refused = java.io.File.createTempFile("ticket", ".jpg")
        phone.ops += Op(4, 100, Op.PIECE, "", refused.path)
        server.calls.clear()
        server.refuse = 413
        runCatching { synchronize("p", phone, server) }
        assertEquals(listOf("piece 100 0"), server.calls.filter { it.startsWith("piece") })
        assertTrue(phone.ops.isEmpty())
        assertEquals(0, phone.refused)
        assertFalse(orphan.exists() || refused.exists())
    }

    @Test fun envoiHorsLignePuisRetour() {
        val server = Server(project)
        val phone = Phone()
        phone.create(bill(-1, "pain"), "cle-de-seize-car-1")
        server.down = true
        assertTrue(runCatching { synchronize("p", phone, server) }.exceptionOrNull() is IOException)
        assertEquals("la saisie reste, rien n'est lu", listOf(-1L), phone.bills.keys.toList())
        assertEquals(1, phone.ops.size)
        assertNull(phone.since)

        server.down = false
        synchronize("p", phone, server)
        assertTrue(phone.ops.isEmpty())
        assertEquals("la dépense provisoire a pris l'identifiant du serveur", listOf(100L), phone.bills.keys.toList())
        assertEquals("pain", server.bills.getValue(100).what)
        assertEquals(50L, phone.since)
    }

    @Test fun seulsLesChampsChangesPartent() {
        val stored = bill(7, "pain")
        assertEquals(setOf("amount"), sentBody(stored.copy(amount = 12.0), stored, emptyList(), false).keys().asSequence().toSet())
        assertEquals("rien de changé, rien à envoyer", 0, sentBody(stored, stored, emptyList(), false).length())
        // Déjà en file, et remis comme la copie : il part encore.
        assertEquals("pain", sentBody(stored, stored, listOf(org.json.JSONObject("""{"what":"brioche"}""")), false).getString("what"))
        // Une création, elle, part entière.
        assertEquals("pain", sentBody(stored.copy(id = -1), stored.copy(id = -1), emptyList(), false).getString("what"))
        // Le montant changé par quelqu'un d'autre pendant que le formulaire était ouvert reste.
        val now = stored.copy(amount = 20.0, hasAttachment = true)
        val saved = rebase(stored.copy(what = "brioche"), stored, now)
        assertEquals(now.copy(what = "brioche"), saved)
        assertEquals("""{"what":"brioche"}""", sentBody(saved, now, emptyList(), false).toString())
    }

    @Test fun jeteeApresUneReponsePerdue() {
        val server = Server(project)
        val phone = Phone()
        phone.create(bill(-1), "cle-de-seize-car-5")
        val body = phone.ops[0].body
        server.createBill("p", "cle-de-seize-car-5", body) // reçue, mais la réponse s'est perdue
        phone.bills.clear()
        phone.ops[0] = Op(1, -1, Op.DROP, "cle-de-seize-car-5", body)
        synchronize("p", phone, server)
        assertTrue("supprimée du serveur, sans doublon", server.bills.size == 1 && server.bills.getValue(100).deleted)
        assertTrue(phone.ops.isEmpty())
        // Refusée : rien à montrer, la personne l'avait jetée.
        phone.ops += Op(2, -2, Op.DROP, "cle-de-seize-car-6", body)
        server.refuse = 422
        synchronize("p", phone, server)
        assertTrue(phone.ops.isEmpty() && phone.refused == 0)
    }

    @Test fun sansReseauRienNEstParti() {
        val phone = Phone()
        phone.create(bill(-1), "cle-de-seize-car-7")
        var failure: IOException = java.net.UnknownHostException()
        val dead = object : Remote by Server(project) {
            override fun createBill(pid: String, key: String, body: String): Bill = throw failure
        }
        runCatching { synchronize("p", phone, dead) }
        assertTrue("serveur jamais joint : jetée, elle s'oublie", phone.sent.isEmpty())
        failure = java.net.SocketTimeoutException()
        runCatching { synchronize("p", phone, dead) }
        failure = java.net.ConnectException()
        runCatching { synchronize("p", phone, dead) }
        assertEquals("peut-être reçue une fois : on ne l'oublie plus", setOf(1L), phone.sent)
    }

    @Test fun apresUnRejeuSeulLeChangementRepart() {
        val typed = billJson(bill(-1, "pain").copy(repeat = "m", ticketTotal = 30.0)).toString()
        // Entre la création et le rejeu, une autre personne a changé le montant, et le serveur a passé la répétition à la suite.
        val server = bill(100, "pain").copy(amount = 20.0, repeat = "n")
        fun left(sent: String, now: String) = leftover(sent, now, server).apply { remove("id") }.toString()
        assertEquals("{}", left(typed, typed))
        assertEquals("""{"what":"brioche"}""", left(typed, org.json.JSONObject(typed).put("what", "brioche").toString()))
        val until = org.json.JSONObject(left(typed, org.json.JSONObject(typed).put("repeat_until", "2027-06-30").toString()))
        assertEquals(setOf("repeat", "repeat_until"), until.keys().asSequence().toSet())
        // Partie avant la mise à jour de l'appli : comparée au serveur, comme avant.
        assertEquals("brioche", org.json.JSONObject(left("", org.json.JSONObject(typed).put("what", "brioche").toString())).getString("what"))
    }

    @Test fun corrigerUnRefusNEcrasePasLesAutres() {
        // A change le commentaire, le serveur refuse, B change le montant ; A corrige le commentaire, ou le renvoie tel quel.
        val refused = bill(7, "pain").copy(comment = "refusé")
        val now = bill(7, "pain").copy(amount = 20.0)
        val asked = askedIn("""{"comment":"refusé"}""")
        assertEquals(now.copy(comment = "corrigé"), rebase(refused.copy(comment = "corrigé"), refused, now, asked))
        assertEquals(now.copy(comment = "refusé"), rebase(refused, refused, now, asked))
        // Le serveur pas encore relu : la copie porte la saisie refusée, elle repart quand même.
        assertEquals("""{"comment":"refusé"}""", sentBody(refused, refused, listOf(org.json.JSONObject("""{"comment":true}""")), false).toString())
        assertEquals("corps perdu : toute la saisie repart", refused, rebase(refused, refused, now, askedIn("")))
    }

    @Test fun reponsePerdueSansDoublon() {
        val server = Server(project)
        val phone = Phone()
        phone.create(bill(-1), "cle-de-seize-car-2")
        // Le serveur crée la dépense mais la réponse se perd : le téléphone renvoie la même clé.
        server.createBill("p", "cle-de-seize-car-2", phone.ops[0].body)
        synchronize("p", phone, server)
        assertEquals(1, server.bills.size)
        assertEquals(setOf(100L), phone.bills.keys)
    }

    @Test fun refusDefinitif() {
        val server = Server(project)
        server.bills[7] = bill(7, "serveur")
        val phone = Phone()
        phone.bills[7] = bill(7, "téléphone")
        phone.since = 2_000_000_000 // rien de plus récent côté serveur
        phone.ops += Op(1, 7, Op.PATCH, "", billJson(bill(7, "téléphone")).toString())
        server.refuse = 403
        runCatching { synchronize("p", phone, server) }
        server.refuse = 0
        assertEquals(1, phone.refused)
        assertEquals("le refus garde la réponse du serveur", listOf(403), phone.refusedStatus)
        assertTrue(phone.ops.isEmpty())
        assertEquals("relu en entier après un refus", "sync null", server.calls.last())
        assertEquals("serveur", phone.bills.getValue(7).what)
        phone.since = 0 // le réseau est tombé après un refus : la base l'a noté ainsi
        synchronize("p", phone, server)
        assertEquals("sync null", server.calls.last())
    }

    @Test fun refusDUnProxyGardeLaFile() {
        // Un 404 qui ne vient pas d'Ardoise (proxy pendant un déploiement) n'annule pas la saisie.
        val phone = Phone()
        phone.create(bill(-1), "cle-de-seize-car-4")
        val proxy = object : Remote by Server(project) {
            override fun createBill(pid: String, key: String, body: String): Bill = throw ApiException(404, "HTTP 404", fromApi = false)
        }
        assertTrue(runCatching { synchronize("p", phone, proxy) }.exceptionOrNull() is ApiException)
        assertEquals(1, phone.ops.size)
        assertEquals(0, phone.refused)
    }

    @Test fun erreurPassagereGardeLaFile() {
        val server = Server(project)
        val phone = Phone()
        phone.create(bill(-1), "cle-de-seize-car-3")
        server.refuse = 503
        assertTrue(runCatching { synchronize("p", phone, server) }.exceptionOrNull() is ApiException)
        assertEquals(1, phone.ops.size)
        assertEquals(0, phone.refused)
    }

    @Test fun suppressionDefinitiveEtDepenseManquee() {
        val server = Server(project)
        server.bills[1] = bill(1).copy(timestamp = 10) // plus ancienne que « since » : pas renvoyée
        val phone = Phone()
        phone.bills[2] = bill(2) // supprimée pour de bon sur le serveur
        phone.since = 40
        synchronize("p", phone, server)
        assertEquals(listOf("sync 40", "sync null"), server.calls)
        assertEquals(setOf(1L), phone.bills.keys)
    }

    @Test fun lectureDeLaSynchro() {
        val a = parseSync(
            """{"next_since":5,"project":{"id":"p","name":"P","currency":null,"archived_at":null,"deletion_disabled":true,"access_level":2,"last_changed":1},
            "members":[{"id":1,"name":"A","weight":1,"activated":true,"color":null,"user_id":"alice","last_changed":1},{"id":2,"name":"B","weight":1,"activated":true,"color":null,"user_id":null,"last_changed":1}],
            "categories":[{"id":3,"name":null,"order":0}],"payment_modes":[{"id":4,"name":"Carte","icon":"💳","color":null,"order":0}],"reimbursement_category_id":-11,
            "bills":[{"id":9,"what":"w","amount":1.5,"timestamp":7,"payer_id":1,"ower_ids":[1],"category_id":0,"payment_mode_id":0,"deleted":false,"has_attachment":false,"last_changed":1}],
            "bill_ids":[9]}""",
        )
        assertEquals(Project("p", "P", false, "", true, 2), a.project)
        assertEquals(listOf(Label(3, "")), a.categories) // ni nom ni icône : vides, jamais « null »
        assertEquals(listOf(Label(4, "Carte", "💳")), a.paymentModes)
        assertEquals(listOf("alice", null), a.members.map { it.userId })
        assertEquals(bill(9, "w").copy(amount = 1.5, timestamp = 7), a.bills[0])
        assertEquals(a.bills[0], parseBill(billJson(a.bills[0])))
    }
}
