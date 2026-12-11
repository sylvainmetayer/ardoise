package dev.sylvain.ardoise

import android.content.ActivityNotFoundException
import android.content.Intent
import android.net.Uri
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.DatePicker
import androidx.compose.material3.DatePickerDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ExtendedFloatingActionButton
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.ListItem
import androidx.compose.material3.ListItemDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.PrimaryTabRow
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Tab
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.material3.rememberDatePickerState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import androidx.core.content.FileProvider
import androidx.lifecycle.compose.LifecycleResumeEffect
import java.io.File
import java.io.IOException
import java.time.Instant
import java.time.LocalDate
import java.time.LocalTime
import java.time.ZoneId
import java.time.ZoneOffset
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle
import java.util.Locale
import kotlin.math.abs
import kotlin.math.round
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext

private fun dateOf(timestamp: Long): LocalDate = Instant.ofEpochSecond(timestamp).atZone(ZoneId.systemDefault()).toLocalDate()
private fun showDate(d: LocalDate): String = d.format(DateTimeFormatter.ofLocalizedDate(FormatStyle.MEDIUM))

/** Un montant à deux décimales dans la langue du téléphone, suivi de la devise du projet. */
fun money(v: Double, currency: String): String {
    val shown = if (abs(v) < 0.005) 0.0 else v // pas de « -0,00 »
    return String.format(Locale.getDefault(), "%.2f", shown) + if (currency.isBlank()) "" else " $currency"
}

/** Le montant saisi, virgule ou point, ou null s'il n'est pas un montant strictement positif. */
fun parseAmount(text: String): Double? =
    text.trim().replace(',', '.').toDoubleOrNull()?.let { round(it * 100) / 100 }?.takeIf { it > 0 && it <= 1e9 }

// Une synchronisation à la fois dans toute l'appli : deux envois de la même file se marcheraient dessus.
internal val syncTurn = Mutex()

private class Unreadable : Exception()

/** Les répétitions du serveur, dans l'ordre du site. */
private val NO_REPEAT = setOf("n", "")
private val REPEATS = linkedMapOf(
    "n" to R.string.repeat_n, "d" to R.string.repeat_d, "w" to R.string.repeat_w, "b" to R.string.repeat_b,
    "s" to R.string.repeat_s, "m" to R.string.repeat_m, "y" to R.string.repeat_y,
)

private const val PIECES = "dev.sylvain.ardoise.pieces" // l'autorité du FileProvider du manifeste
private const val PIECE_MAX = 10 shl 20 // la limite du serveur
private val PIECE_TYPES = arrayOf("image/jpeg", "image/png", "image/webp", "image/heic", "image/heif", "application/pdf")

/** L'écran d'un projet : ses dépenses et ses soldes, lus dans la base du téléphone, synchronisés quand le réseau répond. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ProjectScreen(api: Api, base: Base, pid: String, me: String?, guestMember: Long, shared: Uri?, sharedDone: () -> Unit, onBack: () -> Unit, onGone: () -> Unit, onSessionLost: () -> Unit) {
    val context = LocalContext.current
    var data by remember { mutableStateOf<ProjectData?>(null) }
    var busy by remember { mutableStateOf(true) }
    var status by remember { mutableIntStateOf(0) }
    var tab by rememberSaveable { mutableIntStateOf(0) }
    var editing by rememberSaveable { mutableStateOf<Long?>(null) } // 0 : nouvelle dépense
    val scope = rememberCoroutineScope()

    val running = remember { arrayOfNulls<Job>(1) }

    fun sync() {
        running[0] = scope.launch {
            busy = true
            val failure = withContext(Dispatchers.IO) { syncTurn.withLock {
                    runCatching {
                        // Ouvert par une notification avant toute lecture de la liste : la copie ne connaît pas encore le projet.
                        if (base.load(pid) == null) base.saveProjects(api.projects())
                        synchronize(pid, base, api)
                    }.exceptionOrNull()
                }
            }
            data = withContext(Dispatchers.IO) { base.load(pid) }
            busy = false
            status = when {
                failure == null -> 0
                failure is ApiException && failure.status == 401 -> return@launch onSessionLost()
                // Le projet n'existe plus, ou n'est plus partagé avec ce compte : retour à la liste.
                // Sauf si des saisies viennent d'y être refusées : la personne doit d'abord le lire.
                failure is ApiException && failure.status == 404 && failure.fromApi && (data?.refused ?: 0) == 0 -> return@launch onGone()
                failure is ApiException -> R.string.sync_failed
                else -> R.string.offline_copy
            }
        }
    }

    LaunchedEffect(pid) { data = withContext(Dispatchers.IO) { base.load(pid) } }
    // À l'ouverture, et à chaque retour dans l'appli.
    LifecycleResumeEffect(pid) {
        if (running[0]?.isActive != true) sync()
        onPauseOrDispose {}
    }
    var settling by remember { mutableStateOf<Transfer?>(null) }
    // Les plafonds ne sont pas dans la copie du téléphone : lus quand un onglet qui les montre s'ouvre, et
    // après chaque synchronisation. Hors ligne, les totaux s'affichent sans eux.
    var budgets by remember { mutableStateOf<Map<Long, Double>?>(null) }
    LaunchedEffect(pid, tab >= 2, busy) {
        if (tab >= 2 && !busy) withContext(Dispatchers.IO) { runCatching { api.budgets(pid) }.getOrNull() }?.let { budgets = it }
    }

    // Les pièces jointes passent par le réseau, sans file d'attente : hors ligne, l'erreur s'affiche.
    val piecing = remember { arrayOfNulls<Job>(1) }

    fun piece(work: () -> Unit, then: () -> Unit = {}) {
        if (piecing[0]?.isActive == true) return // une pièce à la fois : elles partagent le dossier du cache
        piecing[0] = scope.launch {
            busy = true
            val failure = withContext(Dispatchers.IO) { runCatching(work).exceptionOrNull() }
            busy = false
            status = when {
                failure == null -> 0
                failure is ApiException && failure.status == 401 -> return@launch onSessionLost()
                failure is ApiException && failure.status == 413 -> R.string.piece_too_big
                failure is ApiException && failure.status == 415 -> R.string.piece_type
                failure is ApiException && failure.status == 403 -> R.string.piece_forbidden
                failure is ActivityNotFoundException -> R.string.piece_no_viewer
                failure is Unreadable -> R.string.piece_unreadable
                failure is ApiException -> R.string.sync_failed
                else -> R.string.error_network
            }
            if (failure == null) then()
        }
    }

    fun viewPiece(id: Long) = piece({
        val dir = File(context.cacheDir, "pieces").apply { deleteRecursively(); mkdirs() }
        val raw = File(dir, "piece")
        val type = api.attachment(pid, id, raw)
        // Autre chose qu'une pièce (la page d'un portail Wi-Fi…) ne s'ouvre pas.
        if (type !in PIECE_TYPES) throw Unreadable().also { raw.delete() }
        val ext = mapOf("application/pdf" to "pdf", "image/jpeg" to "jpg", "image/png" to "png", "image/webp" to "webp", "image/heic" to "heic", "image/heif" to "heif")[type] ?: "bin"
        val file = File(dir, "piece.$ext").also { raw.renameTo(it) }
        context.startActivity(
            Intent(Intent.ACTION_VIEW).setDataAndType(FileProvider.getUriForFile(context, PIECES, file), type)
                .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK),
        )
    })

    // uri nul : le fichier partagé par une autre appli.
    fun attachPiece(id: Long, uri: Uri?) = piece({
        // Un fichier que le téléphone ne laisse pas lire n'est pas une panne de réseau.
        val bytes = runCatching { context.contentResolver.openInputStream(uri ?: shared!!)!!.use { it.readNBytes(PIECE_MAX + 1) } }
            .getOrElse { throw Unreadable() }
        if (bytes.size > PIECE_MAX) throw ApiException(413, "trop gros", false)
        api.putAttachment(pid, id, bytes)
        File(context.cacheDir, "pieces/photo.jpg").delete()
    }) {
        if (uri == null) sharedDone()
        sync()
    }

    fun removePiece(id: Long) = piece({ api.deleteAttachment(pid, id) }) { sync() }

    val d = data
    val edited = editing
    if (d != null && edited != null) {
        // Lue à l'ouverture seulement : la synchronisation peut changer l'identifiant d'une dépense provisoire
        // pendant la saisie, la base la retrouve à l'enregistrement.
        val bill = remember(edited) { d.bills.firstOrNull { it.id == edited } }
        if (edited == 0L || bill != null) {
            BackHandler { editing = null }
            // Proposé comme payeur : la personne liée au compte, ou celle du lien d'invité.
            val self = d.members.firstOrNull { it.activated && ((me != null && it.userId == me) || it.id == guestMember) }?.id ?: 0L
            BillForm(
                d, bill, self,
                onSave = { b ->
                    editing = null
                    scope.launch {
                        data = withContext(Dispatchers.IO) { base.saveBill(pid, b); base.load(pid) } // visible tout de suite
                        Envoi.schedule(context) // partira même si l'appli est fermée avant la fin de l'envoi
                        sync()
                    }
                },
                onTrash = {
                    editing = null
                    scope.launch {
                        data = withContext(Dispatchers.IO) { base.trashBill(pid, edited); base.load(pid) }
                        Envoi.schedule(context)
                        sync()
                    }
                },
                onCancel = { editing = null },
            )
            return
        }
    }

    BackHandler(onBack = onBack)
    val canWrite = d != null && d.project.accessLevel >= 2 && !d.project.archived && d.members.any { it.activated }
    val t = settling
    if (d != null && t != null && !canWrite) settling = null // archivé entre-temps
    if (d != null && t != null && canWrite) {
        val names = d.members.associate { it.id to it.name }
        val from = names[t.from] ?: "?"
        val to = names[t.to] ?: "?"
        AlertDialog(
            onDismissRequest = { settling = null },
            title = { Text(stringResource(R.string.settle_title)) },
            text = { Text(stringResource(R.string.plan_line, from, money(t.amount, d.project.currency), to)) },
            confirmButton = {
                TextButton(onClick = {
                    settling = null
                    // Comme le site : une dépense « de → à » payée par qui rembourse, pour qui reçoit seul.
                    val b = Bill(0, "$from → $to", "", round(t.amount * 100) / 100, System.currentTimeMillis() / 1000, t.from, listOf(t.to), d.reimbursementCategory.takeIf { it != 0L } ?: -11, 0)
                    scope.launch {
                        data = withContext(Dispatchers.IO) { base.saveBill(pid, b); base.load(pid) }
                        Envoi.schedule(context)
                        sync()
                    }
                }) { Text(stringResource(R.string.save)) }
            },
            dismissButton = { TextButton(onClick = { settling = null }) { Text(stringResource(R.string.cancel)) } },
        )
    }
    Scaffold(
        topBar = {
            BoardBar(
                d?.project?.name.orEmpty(),
                navigation = { TextButton(onClick = onBack) { Text(stringResource(R.string.back)) } },
                actions = { TextButton(onClick = { sync() }, enabled = !busy) { Text(stringResource(R.string.refresh)) } },
            )
        },
        floatingActionButton = {
            if (canWrite && tab < 2) ExtendedFloatingActionButton(onClick = { editing = 0 }) { Text(stringResource(R.string.bill_add)) }
        },
    ) { padding ->
        Column(Modifier.padding(padding).fillMaxSize()) {
            // Les onglets prolongent le bandeau d'ardoise.
            OnBoard {
                PrimaryTabRow(selectedTabIndex = tab, containerColor = Board.background, contentColor = Board.Ink) {
                    Tab(selected = tab == 0, onClick = { tab = 0 }, text = { Text(stringResource(R.string.tab_bills)) })
                    Tab(selected = tab == 1, onClick = { tab = 1 }, text = { Text(stringResource(R.string.tab_balances)) })
                    Tab(selected = tab == 2, onClick = { tab = 2 }, text = { Text(stringResource(R.string.tab_stats)) })
                    Tab(selected = tab == 3, onClick = { tab = 3 }, text = { Text(stringResource(R.string.tab_project)) })
                }
            }
            if (busy) Loading()
            if (status != 0) Column(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) { ErrorLine(status) }
            if (d == null) return@Column
            if (d.refused > 0) {
                Column(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
                    Text(pluralStringResource(R.plurals.refused, d.refused, d.refused), color = MaterialTheme.colorScheme.error)
                    TextButton(onClick = {
                        scope.launch {
                            data = withContext(Dispatchers.IO) { base.clearRefused(pid); base.load(pid) }
                        }
                    }) { Text(stringResource(R.string.ok)) }
                }
            }
            if (shared != null) {
                Row(Modifier.padding(start = 16.dp, end = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text(stringResource(R.string.piece_shared_here), Modifier.weight(1f))
                    TextButton(onClick = sharedDone) { Text(stringResource(R.string.cancel)) }
                }
            }
            if (d.waiting.isNotEmpty()) {
                Text(
                    pluralStringResource(R.plurals.waiting, d.waiting.size, d.waiting.size),
                    style = MaterialTheme.typography.bodySmall,
                    modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp),
                )
            }
            // Tirer vers le bas synchronise ; le bouton « Actualiser » reste pour qui ne peut pas tirer.
            PullToRefreshBox(isRefreshing = false, onRefresh = { if (running[0]?.isActive != true) sync() }, modifier = Modifier.fillMaxSize()) {
                if (tab == 0) {
                    Bills(d, canWrite, shared != null, ::viewPiece, ::attachPiece, ::removePiece, onRestore = { b ->
                        scope.launch {
                            data = withContext(Dispatchers.IO) { base.restoreBill(pid, b); base.load(pid) }
                            Envoi.schedule(context)
                            sync()
                        }
                    }) { editing = it }
                } else if (tab == 1) {
                    Balances(d, canWrite) { settling = it }
                } else if (tab == 2) {
                    StatsTab(d, budgets)
                } else {
                    ManageTab(api, d, budgets, guest = me == null, onChanged = { sync() }, onSessionLost = onSessionLost)
                }
            }
        }
    }
}

@Composable
private fun Bills(
    d: ProjectData, canWrite: Boolean, shared: Boolean,
    onView: (Long) -> Unit, onAttach: (Long, Uri?) -> Unit, onRemove: (Long) -> Unit, onRestore: (Bill) -> Unit, onOpen: (Long) -> Unit,
) {
    val context = LocalContext.current
    // La dépense qui recevra la photo ou le fichier choisi : gardée pendant que l'autre appli est devant.
    var target by rememberSaveable { mutableStateOf(0L) }
    val photo = remember { FileProvider.getUriForFile(context, PIECES, File(context.cacheDir, "pieces/photo.jpg")) }
    val camera = rememberLauncherForActivityResult(ActivityResultContracts.TakePicture()) { taken -> if (taken) onAttach(target, photo) }
    val picker = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri -> if (uri != null) onAttach(target, uri) }

    val names = remember(d.members) { d.members.associate { it.id to it.name } }
    val categories = remember(d.categories) { d.categories.associate { it.id to it.name } }
    val modes = remember(d.paymentModes) { d.paymentModes.associate { it.id to it.name } }
    val reimbursement = stringResource(R.string.bill_reimbursement)
    // Ce que la recherche lit d'une dépense : quoi, commentaire, montant, payeur, bénéficiaires, catégorie, moyen.
    val texts = remember(d.bills, names, categories, modes, reimbursement) {
        d.bills.associate { b ->
            b.id to fold(
                listOf(b.what, b.comment, String.format(Locale.ROOT, "%.2f", b.amount), names[b.payerId], categories[b.categoryId], modes[b.paymentModeId])
                    .plus(b.owerIds.map { names[it] }).plus(if (d.isReimbursement(b)) reimbursement else null)
                    .filterNotNull().joinToString(" "),
            )
        }
    }
    var query by rememberSaveable { mutableStateOf("") }
    var detail by rememberSaveable { mutableStateOf<Long?>(null) }
    var trash by rememberSaveable { mutableStateOf(false) }
    val bills = remember(d.bills, texts, query) { d.bills.filter { found(query.trim(), texts[it.id].orEmpty()) } }

    d.bills.firstOrNull { it.id == detail }?.let { b ->
        val part = remember(d.members, b) { shares(d.members, b) }
        AlertDialog(
            onDismissRequest = { detail = null },
            title = { Text(b.what) },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState())) {
                    Text(money(b.amount, d.project.currency), style = MaterialTheme.typography.titleLarge)
                    Text(stringResource(R.string.bill_line, showDate(dateOf(b.timestamp)), names[b.payerId] ?: "?"))
                    Text(stringResource(R.string.form_owers), Modifier.padding(top = 12.dp), style = MaterialTheme.typography.titleMedium)
                    b.owerIds.forEach { Text(stringResource(R.string.detail_field, names[it] ?: "?", money(part[it] ?: 0.0, d.project.currency))) }
                    Spacer(Modifier.height(12.dp))
                    if (d.isReimbursement(b)) Text(reimbursement)
                    categories[b.categoryId]?.let { Text(stringResource(R.string.detail_field, stringResource(R.string.form_category), it)) }
                    modes[b.paymentModeId]?.let { Text(stringResource(R.string.detail_field, stringResource(R.string.form_mode), it)) }
                    REPEATS[b.repeat ?: "n"]?.takeIf { b.repeat != "n" && b.repeat != null }?.let { r ->
                        Text(stringResource(R.string.detail_field, stringResource(R.string.form_repeat), stringResource(r)))
                        b.repeatUntil?.let { u -> runCatching { LocalDate.parse(u) }.getOrNull()?.let { Text(stringResource(R.string.form_until, showDate(it))) } }
                    }
                    if (b.comment.isNotEmpty()) Text(b.comment, Modifier.padding(top = 12.dp))
                    if (b.id in d.waiting) Text(stringResource(R.string.bill_waiting), Modifier.padding(top = 12.dp))
                    Text(stringResource(R.string.piece_title), Modifier.padding(top = 12.dp), style = MaterialTheme.typography.titleMedium)
                    if (b.id <= 0) {
                        Text(stringResource(R.string.piece_later)) // pas encore connue du serveur
                    } else {
                        fun act(action: () -> Unit) { detail = null; target = b.id; action() }
                        if (b.hasAttachment) TextButton(onClick = { act { onView(b.id) } }) { Text(stringResource(R.string.piece_view)) }
                        if (canWrite) {
                            if (b.hasAttachment) Text(stringResource(R.string.piece_replaces), style = MaterialTheme.typography.bodySmall)
                            if (shared) TextButton(onClick = { act { onAttach(b.id, null) } }) { Text(stringResource(R.string.piece_attach_shared)) }
                            TextButton(onClick = { act { File(context.cacheDir, "pieces").apply { mkdirs(); resolve("photo.jpg").delete() }; camera.launch(photo) } }) { Text(stringResource(R.string.piece_photo)) }
                            TextButton(onClick = { act { picker.launch(PIECE_TYPES) } }) { Text(stringResource(R.string.piece_pick)) }
                            if (b.hasAttachment) TextButton(onClick = { act { onRemove(b.id) } }) { Text(stringResource(R.string.piece_remove)) }
                        } else if (!b.hasAttachment) {
                            Text(stringResource(R.string.piece_none))
                        }
                    }
                }
            },
            confirmButton = {
                if (canWrite) TextButton(onClick = { detail = null; onOpen(b.id) }) { Text(stringResource(R.string.detail_edit)) }
            },
            dismissButton = { TextButton(onClick = { detail = null }) { Text(stringResource(R.string.close)) } },
        )
    }

    if (d.trashed.isEmpty()) trash = false // sinon elle se rouvrirait seule à la prochaine dépense jetée
    if (trash) {
        AlertDialog(
            onDismissRequest = { trash = false },
            title = { Text(stringResource(R.string.trash_title)) },
            text = {
                LazyColumn {
                    item { Text(stringResource(R.string.trash_help), style = MaterialTheme.typography.bodySmall) }
                    items(d.trashed, key = { it.id }) { b ->
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Column(Modifier.weight(1f).padding(vertical = 6.dp)) {
                                Text(b.what)
                                Text(showDate(dateOf(b.timestamp)) + ", " + money(b.amount, d.project.currency), style = MaterialTheme.typography.bodySmall)
                            }
                            if (canWrite) TextButton(onClick = { onRestore(b) }) { Text(stringResource(R.string.trash_restore)) }
                        }
                    }
                }
            },
            confirmButton = { TextButton(onClick = { trash = false }) { Text(stringResource(R.string.close)) } },
        )
    }

    // De la place sous la liste : le bouton « Ajouter » ne cache pas la dernière dépense.
    LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 96.dp)) {
        if (d.bills.isEmpty()) {
            item { Text(stringResource(if (d.synced) R.string.bills_empty else R.string.never_synced), Modifier.padding(16.dp)) }
        } else {
            item(key = "search") {
                OutlinedTextField(
                    query, { query = it },
                    label = { Text(stringResource(R.string.search)) },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp),
                )
            }
            if (bills.isEmpty()) item { Text(stringResource(R.string.search_none), Modifier.padding(16.dp)) }
        }
        items(bills, key = { it.id }) { b ->
            val payer = names[b.payerId] ?: "?"
            val line = stringResource(R.string.bill_line, showDate(dateOf(b.timestamp)), payer) +
                (if (d.isReimbursement(b)) "\n" + reimbursement else "") +
                (if (b.hasAttachment) "\n" + stringResource(R.string.piece_title) else "") +
                (if (b.id in d.waiting) "\n" + stringResource(R.string.bill_waiting) else "")
            ListItem(
                headlineContent = { Text(b.what) },
                supportingContent = { Text(line) },
                trailingContent = { Text(money(b.amount, d.project.currency), style = MaterialTheme.typography.bodyLarge) },
                modifier = Modifier.clickable { detail = b.id },
            )
            HorizontalDivider()
        }
        if (d.trashed.isNotEmpty() && query.isBlank()) {
            item(key = "trash") { TextButton(onClick = { trash = true }, modifier = Modifier.padding(horizontal = 4.dp)) { Text(stringResource(R.string.trash_open, d.trashed.size)) } }
        }
    }
}

@Composable
private fun Balances(d: ProjectData, canWrite: Boolean, onSettle: (Transfer) -> Unit) {
    val bal = remember(d.members, d.bills) { balances(d.members, d.bills) }
    val plan = remember(bal) { settlePlan(bal, d.members.map { it.id }) }
    val names = remember(d.members) { d.members.associate { it.id to it.name } }
    val shown = d.members.filter { it.activated || abs(bal[it.id] ?: 0.0) >= 0.005 }
    // Le tableau des soldes est l'ardoise elle-même : fond sombre, écriture à la craie, dans les deux modes.
    OnBoard {
        Surface(Modifier.fillMaxSize(), color = Board.background, contentColor = Board.Ink) {
            LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(top = 8.dp, bottom = 96.dp)) {
                items(shown, key = { it.id }) { m ->
                    val v = bal[m.id] ?: 0.0
                    val gets = v >= 0.005
                    val owes = v <= -0.005
                    val word = stringResource(if (gets) R.string.balance_gets else if (owes) R.string.balance_owes else R.string.balance_even)
                    ListItem(
                        headlineContent = { Text(m.name, fontFamily = Chalk, style = MaterialTheme.typography.titleLarge) },
                        supportingContent = { Text(word) },
                        trailingContent = {
                            Text(
                                money(abs(v), d.project.currency),
                                fontFamily = Chalk,
                                style = MaterialTheme.typography.titleLarge,
                                color = if (gets) Board.Gets else if (owes) Board.Owes else Board.Muted,
                            )
                        },
                        colors = ListItemDefaults.colors(containerColor = Color.Transparent),
                    )
                    HorizontalDivider()
                }
                item {
                    Text(
                        stringResource(R.string.plan_title),
                        fontFamily = Chalk,
                        color = Board.Chalk,
                        style = MaterialTheme.typography.titleLarge,
                        modifier = Modifier.padding(16.dp).semantics { heading() },
                    )
                }
                if (plan.isEmpty()) item { Text(stringResource(R.string.plan_empty), Modifier.padding(horizontal = 16.dp)) }
                items(plan) { t ->
                    Row(Modifier.padding(start = 16.dp, end = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                        Text(
                            stringResource(R.string.plan_line, names[t.from] ?: "?", money(t.amount, d.project.currency), names[t.to] ?: "?"),
                            Modifier.weight(1f).padding(vertical = 6.dp),
                            style = MaterialTheme.typography.bodyLarge,
                        )
                        if (canWrite) TextButton(onClick = { onSettle(t) }) { Text(stringResource(R.string.plan_settle)) }
                    }
                }
            }
        }
    }
}

/** La saisie d'une dépense, nouvelle (bill nul) ou existante. Rien ne part au serveur d'ici : onSave la met en file. */
@OptIn(ExperimentalMaterial3Api::class, ExperimentalLayoutApi::class)
@Composable
private fun BillForm(d: ProjectData, bill: Bill?, self: Long, onSave: (Bill) -> Unit, onTrash: () -> Unit, onCancel: () -> Unit) {
    // Les personnes actives, et celles déjà sur la dépense même désactivées depuis.
    val people = d.members.filter { it.activated || bill?.payerId == it.id || bill?.owerIds?.contains(it.id) == true }
    var what by rememberSaveable { mutableStateOf(bill?.what.orEmpty()) }
    var amount by rememberSaveable { mutableStateOf(bill?.let { String.format(Locale.getDefault(), "%.2f", it.amount) }.orEmpty()) }
    var day by rememberSaveable { mutableStateOf((bill?.let { dateOf(it.timestamp) } ?: LocalDate.now()).toEpochDay()) }
    var payer by rememberSaveable { mutableStateOf(bill?.payerId ?: self) }
    var owers by rememberSaveable { mutableStateOf(bill?.owerIds ?: people.map { it.id }) }
    var category by rememberSaveable { mutableStateOf(bill?.categoryId ?: 0L) }
    var mode by rememberSaveable { mutableStateOf(bill?.paymentModeId ?: 0L) }
    var comment by rememberSaveable { mutableStateOf(bill?.comment.orEmpty()) }
    // La personne liée au compte n'est connue qu'après la première lecture du serveur : proposée dès qu'elle arrive.
    LaunchedEffect(self) { if (bill == null && payer == 0L) payer = self }
    // Vide : répétition inconnue (copie d'une ancienne version), aucun choix coché, rien n'est envoyé.
    var repeat by rememberSaveable { mutableStateOf(if (bill == null) "n" else bill.repeat.orEmpty()) }
    // Le jour de fin de la répétition, 0 : sans fin.
    var until by rememberSaveable { mutableStateOf(bill?.repeatUntil?.let { runCatching { LocalDate.parse(it).toEpochDay() }.getOrNull() } ?: 0L) }
    var picking by remember { mutableStateOf(0) } // 1 : la date de la dépense, 2 : la fin de la répétition
    var error by remember { mutableIntStateOf(0) }

    fun save() {
        val value = parseAmount(amount)
        error = when {
            what.isBlank() -> R.string.form_error_what
            value == null -> R.string.form_error_amount
            payer == 0L -> R.string.form_error_payer
            owers.isEmpty() -> R.string.form_error_owers
            else -> 0
        }
        if (error != 0 || value == null) return
        val date = LocalDate.ofEpochDay(day)
        // Le jour d'origine garde son heure ; un autre jour est daté de midi, aujourd'hui de maintenant.
        val timestamp = when {
            bill != null && dateOf(bill.timestamp) == date -> bill.timestamp
            date == LocalDate.now() -> Instant.now().epochSecond
            else -> date.atTime(LocalTime.NOON).atZone(ZoneId.systemDefault()).toEpochSecond()
        }
        onSave(
            Bill(
                bill?.id ?: 0, what.trim().take(300), comment.trim().take(1000), value, timestamp, payer, owers, category, mode,
                hasAttachment = bill?.hasAttachment ?: false,
                repeat = repeat.ifEmpty { null },
                repeatUntil = if (repeat !in NO_REPEAT && until != 0L) LocalDate.ofEpochDay(until).toString() else null,
            ),
        )
    }

    if (picking != 0) {
        val shown = if (picking == 2 && until != 0L) until else day
        val state = rememberDatePickerState(initialSelectedDateMillis = LocalDate.ofEpochDay(shown).atStartOfDay(ZoneOffset.UTC).toInstant().toEpochMilli())
        DatePickerDialog(
            onDismissRequest = { picking = 0 },
            confirmButton = {
                TextButton(onClick = {
                    state.selectedDateMillis?.let { if (picking == 2) until = it / 86_400_000 else day = it / 86_400_000 }
                    picking = 0
                }) { Text(stringResource(R.string.ok)) }
            },
            dismissButton = { TextButton(onClick = { picking = 0 }) { Text(stringResource(R.string.cancel)) } },
        ) { DatePicker(state) }
    }

    Scaffold(
        topBar = {
            BoardBar(
                stringResource(if (bill == null) R.string.form_new else R.string.form_edit),
                navigation = { TextButton(onClick = onCancel) { Text(stringResource(R.string.cancel)) } },
                actions = { TextButton(onClick = { save() }) { Text(stringResource(R.string.save)) } },
            )
        },
    ) { padding ->
        Column(
            Modifier.padding(padding).imePadding().fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            ErrorLine(error)
            OutlinedTextField(
                value = what, onValueChange = { what = it }, singleLine = true, modifier = Modifier.fillMaxWidth(),
                label = { Text(stringResource(R.string.form_what)) },
                keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences),
            )
            OutlinedTextField(
                value = amount, onValueChange = { amount = it }, singleLine = true, modifier = Modifier.fillMaxWidth(),
                label = { Text(stringResource(R.string.form_amount)) },
                suffix = { Text(d.project.currency) },
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Decimal),
            )
            OutlinedButton(onClick = { picking = 1 }, modifier = Modifier.fillMaxWidth()) {
                Text(stringResource(R.string.form_date, showDate(LocalDate.ofEpochDay(day))))
            }
            Text(stringResource(R.string.form_payer), style = MaterialTheme.typography.titleSmall)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                people.forEach { m -> FilterChip(selected = payer == m.id, onClick = { payer = m.id }, label = { Text(m.name) }) }
            }
            Text(stringResource(R.string.form_owers), style = MaterialTheme.typography.titleSmall)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                people.forEach { m ->
                    FilterChip(
                        selected = m.id in owers,
                        onClick = { owers = if (m.id in owers) owers - m.id else owers + m.id },
                        label = { Text(m.name) },
                    )
                }
            }
            val categories = d.categories.filter { it.name.isNotBlank() }
            if (categories.isNotEmpty()) {
                Text(stringResource(R.string.form_category), style = MaterialTheme.typography.titleSmall)
                FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    categories.forEach { c ->
                        FilterChip(selected = category == c.id, onClick = { category = if (category == c.id) 0 else c.id }, label = { Text(c.name) })
                    }
                }
            }
            val modes = d.paymentModes.filter { it.name.isNotBlank() }
            if (modes.isNotEmpty()) {
                Text(stringResource(R.string.form_mode), style = MaterialTheme.typography.titleSmall)
                FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    modes.forEach { c -> FilterChip(selected = mode == c.id, onClick = { mode = if (mode == c.id) 0 else c.id }, label = { Text(c.name) }) }
                }
            }
            // Le serveur recrée la dépense à chaque échéance, jusqu'à la date de fin s'il y en a une.
            Text(stringResource(R.string.form_repeat), style = MaterialTheme.typography.titleSmall)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                REPEATS.forEach { (code, label) -> FilterChip(selected = repeat == code, onClick = { repeat = code }, label = { Text(stringResource(label)) }) }
            }
            if (repeat !in NO_REPEAT) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    OutlinedButton(onClick = { picking = 2 }, modifier = Modifier.weight(1f)) {
                        Text(if (until == 0L) stringResource(R.string.form_until_none) else stringResource(R.string.form_until, showDate(LocalDate.ofEpochDay(until))))
                    }
                    if (until != 0L) TextButton(onClick = { until = 0 }) { Text(stringResource(R.string.form_until_clear)) }
                }
            }
            OutlinedTextField(
                value = comment, onValueChange = { comment = it }, modifier = Modifier.fillMaxWidth(), minLines = 2,
                label = { Text(stringResource(R.string.form_comment)) },
                keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences),
            )
            Button(onClick = { save() }, modifier = Modifier.fillMaxWidth()) { Text(stringResource(R.string.save)) }
            if (bill != null && !d.project.deletionDisabled) {
                TextButton(onClick = onTrash) { Text(stringResource(R.string.form_trash), color = MaterialTheme.colorScheme.error) }
                Text(stringResource(R.string.form_trash_help), style = MaterialTheme.typography.bodySmall)
            }
        }
    }
}
