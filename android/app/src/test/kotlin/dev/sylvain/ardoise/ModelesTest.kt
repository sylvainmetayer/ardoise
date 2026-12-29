package dev.sylvain.ardoise

import java.io.File
import java.io.IOException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.resetMain
import kotlinx.coroutines.test.setMain
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

/** Un faux dépôt : une copie du téléphone en mémoire, un serveur qui tombe en panne à la demande. */
private class FakeDepot : Depot {
    var failure: Exception? = null // ce que le serveur répond à tout appel
    var me = Me(false, "alice")
    val server = mutableListOf(Project("p", "P", false, accessLevel = 4))
    var local = listOf<Project>()
    val bills = mutableListOf<Bill>()
    var waiting = 0
    var synced = 0
    var slow: CompletableDeferred<Unit>? = null // une synchronisation qui dure
    val calls = mutableListOf<String>()
    val guests = mutableListOf<GuestLink>()
    val refusals = mutableListOf<Refusal>()

    private fun net() = failure?.let { throw it }
    private fun data(pid: String) = local.firstOrNull { it.id == pid }?.let {
        ProjectData(it, listOf(Member(1, "alice", 1.0, true)), emptyList(), emptyList(), 0, bills.toList(), emptyList(), emptySet(), 0, synced > 0, refusals = refusals.toList())
    }

    override fun webProject(pid: String) = "https://ardoise.example/p/$pid"
    override suspend fun localProjects() = local
    override suspend fun refreshProjects(): Me { net(); local = server.toList(); return me }
    override suspend fun createProject(name: String): Project { net(); return Project(name.lowercase(), name, false).also { server += it; local = server.toList() } }
    override suspend fun waitingCount() = waiting
    override suspend fun logout() { local = emptyList(); net() }
    override suspend fun load(pid: String) = data(pid)
    override suspend fun synchronize(pid: String) { net(); slow?.await(); local = server.toList(); synced++; waiting = 0 }
    override suspend fun saveBill(pid: String, bill: Bill, ticket: File?, opened: Bill?, asked: Set<String>) { bills += bill; waiting++ }
    override suspend fun trashBill(pid: String, id: Long) { bills.removeAll { it.id == id } }
    override suspend fun restoreBill(pid: String, bill: Bill) { bills += bill }
    override suspend fun clearRefused(pid: String) {}
    override suspend fun moveBill(pid: String, id: Long, to: String) { net(); calls += "move $id $to" }
    override suspend fun dropRefusal(pid: String, seq: Long) { refusals.removeAll { it.seq == seq } }
    override suspend fun attachment(pid: String, id: Long, dir: File): Piece { net(); return Piece(File(dir, "piece.pdf"), "application/pdf") }
    override suspend fun putAttachment(pid: String, id: Long, read: () -> ByteArray) { net(); calls += "put ${read().size}" }
    override suspend fun deleteAttachment(pid: String, id: Long) { net() }
    override suspend fun history(pid: String, id: Long): History { net(); return History(true, emptyList()) }
    override suspend fun phrase(pid: String, text: String): PhraseRead { net(); return parsePhrase("""{"what":"Resto","amount":18.5,"date":"2026-12-28","ower_ids":[2,3]}""") }
    override suspend fun journal(pid: String): List<HistoryRow> { net(); return listOf(HistoryRow(1, "alice", "a ajouté", "Pain")) }
    override suspend fun budgets(pid: String): Map<Long, Double> { net(); return mapOf(5L to 100.0) }
    override suspend fun setBudgets(pid: String, budgets: Map<Long, Double>): Map<Long, Double> { net(); return budgets }
    override suspend fun addMember(pid: String, name: String, weight: Double) { net(); calls += "add $name" }
    override suspend fun saveLabel(pid: String, kind: LabelKind, id: Long, name: String, icon: String?) { net(); calls += "label ${kind.path} $id $name" }
    override suspend fun deleteLabel(pid: String, kind: LabelKind, id: Long) { net(); calls += "unlabel ${kind.path} $id" }
    override suspend fun patchMember(pid: String, id: Long, name: String?, weight: Double?, activated: Boolean?) { net() }
    override suspend fun links(pid: String): List<GuestLink> { net(); return guests.toList() }
    override suspend fun newLink(pid: String, memberId: Long, level: Int): GuestLink { net(); return GuestLink(7, "Zoé", level, "https://ardoise.example/i/jeton").also { guests += it } }
    override suspend fun deleteLink(pid: String, id: Long) { net(); guests.removeAll { it.id == id } }
    override suspend fun claim(pid: String, member: Long) { net(); calls += "claim $member" }
    override suspend fun updateProject(pid: String, name: String?, archived: Boolean?) { net(); calls += "project $name $archived" }
    override suspend fun access(pid: String): Access { net(); return Access("alice", emptyList(), listOf("bob")) }
    override suspend fun setShare(pid: String, user: String, level: Int): Access { net(); calls += "share $user $level"; return Access("alice", listOf(AccountShare(user, level)), emptyList()) }
    override suspend fun notifications(pid: String): Notifications { net(); return Notifications(true, false, "") }
    override suspend fun setNotifications(pid: String, ntfy: Boolean?, remind: String?): Notifications { net(); calls += "notify $ntfy $remind"; return Notifications(true, ntfy == true, remind.orEmpty()) }
    override suspend fun purge(pid: String, id: Long) { net(); calls += "purge $id" }
    override suspend fun emptyTrash(pid: String) { net(); calls += "empty" }
}

/** Une fausse porte : un serveur qui propose son fournisseur d'identité, un coffre qui refuse à la demande. */
private class FakeGate : Gate {
    var failure: Exception? = null
    var storage = true
    val entered = mutableListOf<String>()

    private fun net() = failure?.let { throw it }
    override var pending: Pending? = null
    override suspend fun auth(server: String): Pair<Oidc?, String?> { net(); return Oidc("https://id.example", "client") to "/connecter" }
    override suspend fun me(server: String, token: String): Me { net(); return Me(token == "invite-0123456789abcdef", "alice") }
    override suspend fun authorizationEndpoint(server: String, issuer: String): String { net(); return "$issuer/authorize" }
    override suspend fun exchange(pending: Pending, code: String, device: String): String { net(); return "jeton-$code-$device" }
    override suspend fun enter(server: String, token: String, me: Me) { if (!storage) throw IllegalStateException("coffre"); entered += "$server $token ${me.guest}" }
}

// Le faux dépôt ne suspend jamais : avec ce répartiteur, chaque appel est fini quand il rend la main.
@OptIn(ExperimentalCoroutinesApi::class)
class ModelesTest {
    @Before fun main() = Dispatchers.setMain(UnconfinedTestDispatcher())
    @After fun reset() = Dispatchers.resetMain()

    private fun bill(id: Long) = Bill(id, "x", "", 10.0, 1_800_000_000, 1, listOf(1), 0, 0)

    @Test fun saisieRefuseeMontreeCorrigeeOuAbandonnee() {
        val depot = FakeDepot()
        val vm = ProjectViewModel(depot, "p")
        vm.refresh()
        val gone = Refusal(1, Op.CREATE, bill(-3).copy(what = "Loyer", amount = 900.0), 422)
        val other = Refusal(2, Op.PATCH, bill(8), 403)
        depot.refusals += listOf(gone, other)
        vm.refresh()
        // L'écran sait laquelle : libellé et montant, pas seulement un nombre.
        assertEquals(listOf("Loyer", "x"), vm.uiState.value.data?.refusals?.map { it.bill.what })
        assertEquals(900.0, vm.uiState.value.data?.refusals?.first()?.bill?.amount ?: 0.0, 0.0)
        // Abandonnée : elle disparaît, l'autre reste.
        vm.dropRefusal(2)
        assertEquals(listOf(1L), vm.uiState.value.data?.refusals?.map { it.seq })
        // Corrigée : la dépense repart, et le refus ne se montre plus.
        vm.correct(gone, listOf(gone.bill.copy(id = 0, amount = 90.0)), null)
        assertEquals(emptyList<Refusal>(), vm.uiState.value.data?.refusals)
        assertEquals(90.0, depot.bills.last().amount, 0.0)
    }

    @Test fun listeDesProjets() {
        val depot = FakeDepot()
        val vm = ProjectsViewModel(depot)
        assertTrue(vm.uiState.value.busy)
        vm.reload()
        vm.uiState.value.let {
            assertEquals(listOf("p"), it.projects?.map { p -> p.id })
            assertEquals("alice", it.me?.name)
            assertFalse(it.busy)
            assertEquals(0, it.error)
        }
        // Hors ligne : la copie reste affichée, avec un mot pour le dire.
        depot.failure = IOException()
        vm.reload()
        assertEquals(R.string.offline_copy, vm.uiState.value.error)
        assertEquals(1, vm.uiState.value.projects?.size)
        // Jeton retiré sur le serveur.
        depot.failure = ApiException(401, "non")
        vm.reload()
        assertTrue(vm.uiState.value.sessionLost)
    }

    @Test fun creationEtDeconnexion() {
        val depot = FakeDepot()
        val vm = ProjectsViewModel(depot)
        vm.reload()
        vm.create("Labo")
        assertEquals("labo", vm.uiState.value.created)
        vm.createdOpened()
        assertNull(vm.uiState.value.created)
        assertEquals(2, vm.uiState.value.projects?.size)
        // Des saisies attendent : la déconnexion demande d'abord.
        depot.waiting = 2
        vm.askLogout()
        assertEquals(2, vm.uiState.value.losing)
        assertFalse(vm.uiState.value.loggedOut)
        // Le serveur ne répond pas : déconnecté ici, mais il faut le dire.
        depot.failure = IOException()
        vm.logout()
        assertTrue(vm.uiState.value.notRevoked)
        assertTrue(depot.local.isEmpty())
    }

    @Test fun deplacement() {
        val depot = FakeDepot()
        val vm = ProjectViewModel(depot, "p")
        val to = Project("q", "Voyage", false, accessLevel = 2)
        vm.moveBill(3, to)
        assertEquals(listOf("move 3 q"), depot.calls)
        assertNull(vm.uiState.value.moveFailed)
        depot.failure = ApiException(422, "people are missing", missing = listOf("Zoé"))
        vm.moveBill(3, to)
        assertEquals(MoveFailed(R.string.move_missing, "Voyage", listOf("Zoé")), vm.uiState.value.moveFailed)
        depot.failure = ApiException(404, "unknown route") // serveur plus ancien
        vm.moveBill(3, to)
        assertEquals(R.string.manage_missing, vm.uiState.value.moveFailed?.message)
        // Seul un 422 met la destination en cause.
        for ((failure, message) in listOf(ApiException(422, "archived") to R.string.move_refused, ApiException(500, "boum") to R.string.sync_failed,
            ApiException(429, "trop") to R.string.sync_failed, RefusedFirst() to R.string.move_refused_first)) {
            depot.failure = failure
            vm.moveBill(3, to)
            assertEquals(message, vm.uiState.value.moveFailed?.message)
        }
        vm.moveSeen()
        assertNull(vm.uiState.value.moveFailed)
    }

    @Test fun rienNeSeVideAvecUnEnvoiEnAttente() {
        val clean = ProjectData(Project("p", "P", false), emptyList(), emptyList(), emptyList(), 0, emptyList(), emptyList(), emptySet(), 0, true)
        assertFalse(unsent(clean))
        assertTrue(unsent(clean.copy(waiting = setOf(3L)))) // une restauration faite hors ligne
        assertTrue(unsent(clean.copy(refused = 1)))
    }

    @Test fun reglagesDuProjet() {
        val depot = FakeDepot()
        val vm = ProjectViewModel(depot, "p")
        vm.claim(3)
        vm.rename("Maison")
        vm.archive(true)
        vm.setShare("bob", 2)
        vm.setNotifications(ntfy = true)
        vm.setNotifications(remind = "w")
        vm.purge(9)
        vm.emptyTrash()
        assertEquals(listOf("claim 3", "project Maison null", "project null true", "share bob 2", "notify true null", "notify null w", "purge 9", "empty"), depot.calls.filter { c -> listOf("claim", "project", "share", "notify", "purge", "empty").any { c.startsWith(it) } })
        assertEquals(0, vm.uiState.value.manageError)
        depot.failure = Unsent()
        vm.emptyTrash()
        assertEquals(R.string.trash_unsent, vm.uiState.value.manageError)
        depot.failure = ApiException(404, "unknown route") // serveur plus ancien
        vm.purge(9)
        assertEquals(R.string.manage_missing, vm.uiState.value.manageError)
    }

    @Test fun depenseEnUnePhrase() = kotlinx.coroutines.test.runTest {
        val depot = FakeDepot()
        val vm = ProjectViewModel(depot, "p")
        assertEquals(PhraseRead("Resto", 18.5, java.time.LocalDate.of(2026, 12, 28), null, listOf(2, 3)), vm.phrase("18,50 resto hier"))
        depot.failure = ApiException(404, "unknown route") // un serveur d'avant la phrase
        assertEquals(PhraseRead(error = R.string.manage_missing), vm.phrase("5 pain"))
        depot.failure = IOException()
        assertEquals(PhraseRead(error = R.string.error_network), vm.phrase("5 pain"))
    }

    @Test fun journalDuProjet() = kotlinx.coroutines.test.runTest {
        val depot = FakeDepot()
        val vm = ProjectViewModel(depot, "p")
        assertEquals("Pain", vm.journal().rows?.single()?.what)
        depot.failure = ApiException(404, "unknown route") // serveur plus ancien
        assertEquals(Journal(error = R.string.manage_missing), vm.journal())
        depot.failure = IOException()
        assertEquals(Journal(error = R.string.error_network), vm.journal())
    }

    @Test fun projet() {
        val depot = FakeDepot()
        val vm = ProjectViewModel(depot, "p")
        assertNull(vm.uiState.value.data) // inconnu du téléphone avant la première synchronisation
        vm.refresh()
        vm.uiState.value.let {
            assertEquals("P", it.data?.project?.name)
            assertEquals(mapOf(5L to 100.0), it.budgets)
            assertEquals(emptyList<GuestLink>(), it.links)
            assertFalse(it.busy)
        }
        // Une saisie se voit tout de suite et part au serveur.
        vm.saveBill(bill(-1))
        assertEquals(1, vm.uiState.value.data?.bills?.size)
        assertEquals(2, depot.synced)
        // Hors ligne : la saisie reste visible, la copie est annoncée comme telle.
        depot.failure = IOException()
        vm.saveBill(bill(-2))
        assertEquals(2, vm.uiState.value.data?.bills?.size)
        assertEquals(R.string.offline_copy, vm.uiState.value.status)
        // Le projet n'est plus partagé avec ce compte.
        depot.failure = ApiException(404, "plus là")
        vm.refresh()
        assertTrue(vm.uiState.value.gone)
        vm.goneSeen()
        assertFalse(vm.uiState.value.gone)
    }

    @Test fun gestionEtPieces() {
        val depot = FakeDepot()
        val vm = ProjectViewModel(depot, "p")
        vm.refresh()
        vm.addMember("Zoé", 1.0)
        assertEquals(listOf("add Zoé"), depot.calls)
        assertEquals(2, depot.synced) // une action réussie relit le projet
        vm.saveLabel(LabelKind.MODE, 0, "Chèque")
        vm.deleteLabel(LabelKind.CATEGORY, 5)
        assertEquals(listOf("label payment-modes 0 Chèque", "unlabel categories 5"), depot.calls.drop(1))
        depot.failure = ApiException(404, "unknown route") // un serveur d'avant ces adresses
        vm.deleteLabel(LabelKind.CATEGORY, 5)
        assertEquals(R.string.manage_missing, vm.uiState.value.manageError)
        depot.failure = null
        vm.newLink(1, 2)
        assertEquals("https://ardoise.example/i/jeton", vm.uiState.value.share)
        assertEquals(1, vm.uiState.value.links?.size)
        vm.shareDone()
        assertNull(vm.uiState.value.share)
        depot.failure = ApiException(409, "pris")
        vm.addMember("Zoé", 1.0)
        assertEquals(R.string.manage_name_taken, vm.uiState.value.manageError)
        assertFalse(vm.uiState.value.managing)
        depot.failure = ApiException(401, "non")
        vm.deleteLink(7)
        assertTrue(vm.uiState.value.sessionLost)

        depot.failure = null
        vm.viewPiece(3, File("cache"))
        assertEquals("application/pdf", vm.uiState.value.piece?.type)
        vm.pieceShown(R.string.piece_no_viewer)
        assertNull(vm.uiState.value.piece)
        assertEquals(R.string.piece_no_viewer, vm.uiState.value.status)
        var sent = 0
        vm.attachPiece(3, fromShare = true, read = { ByteArray(4) }) { sent++ }
        assertTrue(vm.uiState.value.sharedUsed)
        assertEquals(1, sent)
        assertEquals("put 4", depot.calls.last())
        depot.failure = ApiException(413, "trop gros")
        vm.attachPiece(3, fromShare = false, read = { ByteArray(4) }) { sent++ }
        assertEquals(R.string.piece_too_big, vm.uiState.value.status)
        assertEquals(1, sent) // la photo n'est effacée qu'une fois envoyée
        // Le refus reçu pendant la synchronisation du retour dans l'appli reste affiché, jusqu'à la suivante.
        depot.failure = null
        vm.refresh()
        assertEquals(0, vm.uiState.value.status)
        val slow = CompletableDeferred<Unit>().also { depot.slow = it }
        vm.refresh()
        depot.failure = ApiException(403, "non")
        vm.attachPiece(3, fromShare = false, read = { ByteArray(4) })
        depot.failure = null
        slow.complete(Unit)
        assertEquals(R.string.piece_forbidden, vm.uiState.value.status)
        vm.refresh()
        assertEquals(0, vm.uiState.value.status)
        vm.refuse()
        vm.manageLeft()
        assertEquals(0, vm.uiState.value.manageError)
    }

    @Test fun connexionParMotDePasseEtLienDInvite() {
        val gate = FakeGate()
        val vm = LoginViewModel(gate, "tel")
        vm.next("pas une adresse")
        assertEquals(R.string.error_server, vm.uiState.value.error)
        vm.next("http://ardoise.example") // le clair est refusé hors essai
        assertEquals(R.string.error_server, vm.uiState.value.error)
        vm.next("ardoise.example")
        vm.uiState.value.let {
            assertEquals("https://ardoise.example", it.server)
            assertEquals("client", it.oidc?.clientId)
            assertEquals(0, it.error)
            assertFalse(it.busy)
        }
        gate.failure = ApiException(401, "non")
        vm.password("faux")
        assertEquals(R.string.error_token, vm.uiState.value.error)
        assertNull(vm.uiState.value.entered)
        gate.failure = null
        gate.storage = false
        vm.password("bon")
        assertEquals(R.string.error_storage, vm.uiState.value.error)
        assertNull(vm.uiState.value.entered)
        gate.storage = true
        vm.password("bon")
        assertEquals("https://ardoise.example" to "bon", vm.uiState.value.entered)

        val guest = LoginViewModel(gate, "tel")
        guest.next("https://ardoise.example/i/invite-0123456789abcdef")
        assertEquals("https://ardoise.example" to "invite-0123456789abcdef", guest.uiState.value.entered)
        assertEquals(listOf("https://ardoise.example bon false", "https://ardoise.example invite-0123456789abcdef true"), gate.entered)
    }

    @Test fun copieGardeeOuEffacee() {
        assertTrue(keepsCopy("https://a", "alice", "https://a", "alice"))
        assertFalse(keepsCopy("https://a", "bob", "https://a", "alice"))
        assertFalse(keepsCopy("https://b", "alice", "https://a", "alice"))
        assertFalse(keepsCopy("https://a", null, "https://a", null)) // un invité
        assertFalse(keepsCopy("https://a", "alice", null, null))
    }

    @Test fun connexionParLeNavigateur() {
        val gate = FakeGate()
        val vm = LoginViewModel(gate, "tel")
        vm.next("ardoise.example")
        vm.oidc()
        val url = vm.uiState.value.browse!!
        val asked = gate.pending!!
        assertTrue(url.startsWith("https://id.example/authorize?") && url.contains("state=${asked.state}"))
        vm.browsed(true)
        assertNull(vm.uiState.value.browse)
        // Un retour qui ne porte pas notre état, ou pas le bon chemin, ne touche à rien.
        vm.returned("/oidc", "autre", "c")
        vm.returned("/site", asked.state, "c")
        assertEquals(asked, gate.pending)
        assertNull(vm.uiState.value.entered)
        vm.returned("/oidc", asked.state, "c")
        assertNull(gate.pending)
        assertEquals("https://ardoise.example" to "jeton-c-tel", vm.uiState.value.entered)

        // Refus chez le fournisseur, serveur qui limite, aucun navigateur.
        val other = LoginViewModel(gate, "tel")
        other.next("ardoise.example")
        other.web()
        assertTrue(other.uiState.value.browse!!.startsWith("https://ardoise.example/connecter?"))
        other.browsed(false)
        assertNull(gate.pending)
        assertEquals(R.string.error_no_browser, other.uiState.value.error)
        other.web()
        other.browsed(true)
        other.returned("/site", gate.pending!!.state, null)
        assertEquals(R.string.error_oidc, other.uiState.value.error)
        other.web()
        other.browsed(true)
        gate.failure = ApiException(429, "trop")
        other.returned("/site", gate.pending!!.state, "c")
        assertEquals(R.string.error_too_many, other.uiState.value.error)
        assertNull(other.uiState.value.entered)

        // Changer de serveur oublie la connexion partie dans le navigateur.
        gate.failure = null
        other.web()
        other.browsed(true)
        other.changeServer()
        assertNull(gate.pending)

        // Appli arrêtée pendant le passage au navigateur : l'échec se lit sur l'écran du serveur demandé.
        gate.pending = Pending("https://ardoise.example", "etat", "v")
        gate.failure = null
        val reborn = LoginViewModel(gate, "tel")
        gate.storage = false
        reborn.returned("/oidc", "etat", "c")
        reborn.uiState.value.let {
            assertEquals("https://ardoise.example", it.server)
            assertEquals(R.string.error_storage, it.error)
            assertFalse(it.busy)
        }
    }
}
