package dev.sylvain.ardoise

import android.Manifest
import android.content.ActivityNotFoundException
import android.content.ClipData
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.ImageDecoder
import android.content.Context
import android.os.ParcelFileDescriptor
import android.graphics.pdf.PdfRenderer
import android.graphics.Matrix
import android.net.Uri
import android.widget.Toast
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.clickable
import androidx.compose.foundation.background
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Checkbox
import androidx.compose.material3.DatePicker
import androidx.compose.material3.DatePickerDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ExtendedFloatingActionButton
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.ListItem
import androidx.compose.material3.ListItemDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.PrimaryScrollableTabRow
import androidx.compose.material3.Scaffold
import androidx.compose.material3.ScaffoldDefaults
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
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.listSaver
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.semantics.Role
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.toggleable
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalResources
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.unit.dp
import androidx.core.content.FileProvider
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import java.io.File
import java.time.Instant
import java.time.LocalDate
import java.time.LocalTime
import java.time.YearMonth
import java.time.ZoneId
import java.time.ZoneOffset
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle
import java.util.Locale
import kotlin.math.abs
import kotlin.math.round
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext

internal fun dateOf(timestamp: Long): LocalDate = Instant.ofEpochSecond(timestamp).atZone(ZoneId.systemDefault()).toLocalDate()
internal fun showDate(d: LocalDate): String = d.format(DateTimeFormatter.ofLocalizedDate(FormatStyle.MEDIUM))

/** Un montant à deux décimales dans la langue du téléphone, suivi de la devise du projet. */
fun money(v: Double, currency: String): String {
    val shown = toCents(v) / 100.0 // l’arrondi du site, et pas de « -0,00 »
    return String.format(Locale.getDefault(), "%.2f", shown) + if (currency.isBlank()) "" else "\u00A0$currency" // insécable : la devise ne passe pas seule à la ligne
}

/** Un solde avec son signe : « +12,50 € » à recevoir, « -3,00 € » à payer. */
fun signed(v: Double, currency: String) = roundBalance(v).let { (if (it > 0) "+" else "") + money(it, currency) }

/** Le montant saisi ou le résultat du calcul saisi, ou null s'il n'est pas un montant strictement positif. */
fun parseAmount(text: String): Double? =
    compute(text)?.let { Math.round(it * 100) / 100.0 }?.takeIf { it > 0 && it <= 1e9 } // moitié vers le haut comme le serveur : round() de Kotlin arrondit au pair

/** Un montant comme le formulaire le présente : « 12,50 ». */
fun amountText(v: Double): String = String.format(Locale.getDefault(), "%.2f", v)

/** Le montant à enregistrer : celui d'avant tant que le champ n'a pas bougé, même négatif ou plus fin que le centime (import, MoneyBuster), comme sur le site. */
fun editedAmount(text: String, before: Double?): Double? = before?.takeIf { text == amountText(it) } ?: parseAmount(text)

/** Les répétitions du serveur, dans l'ordre du site. */
private val NO_REPEAT = setOf("n", "")
private val STEPPED = setOf("d", "w", "m", "y") // les rythmes où le serveur compte « tous les N » ; b et s ignorent le pas (recur.go)
internal val REPEATS = linkedMapOf(
    "n" to R.string.repeat_n, "d" to R.string.repeat_d, "w" to R.string.repeat_w, "b" to R.string.repeat_b,
    "s" to R.string.repeat_s, "m" to R.string.repeat_m, "y" to R.string.repeat_y,
)

private val SPLITS = listOf(
    Split.PARTS to R.string.split_parts, Split.ITEMS to R.string.form_items, Split.AMOUNTS to R.string.split_amounts,
    Split.PERCENT to R.string.split_percent, Split.PERSONAL to R.string.split_personal,
)

private const val OPERATORS = "+-*/×÷−"

internal const val PIECES = "dev.sylvain.ardoise.pieces" // l'autorité du FileProvider du manifeste

/** L'écran d'un projet : ses dépenses et ses soldes, lus dans la base du téléphone, synchronisés quand le réseau répond. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ProjectScreen(vm: ProjectViewModel, me: String?, guestMember: Long, shared: Uri?, sharedDone: () -> Unit, add: Boolean, addDone: () -> Unit, onBack: () -> Unit, onGone: () -> Unit, onSessionLost: () -> Unit) {
    val context = LocalContext.current
    val ui by vm.uiState.collectAsStateWithLifecycle()
    val busy = ui.busy
    val status = ui.status
    var tab by rememberSaveable { mutableIntStateOf(0) }
    var editing by rememberSaveable { mutableStateOf<Long?>(null) } // 0 : nouvelle dépense
    var copying by rememberSaveable { mutableStateOf(0L) } // la dépense que la nouvelle copie, 0 : aucune
    fun closeForm() { editing = null; copying = 0 }
    var retry by remember { mutableStateOf<Refusal?>(null) } // la saisie refusée que la personne corrige
    var settling by remember { mutableStateOf<Transfer?>(null) }
    var opening by rememberSaveable { mutableStateOf<Opening?>(null) } // la catégorie touchée dans les stats : la liste s'ouvre déjà filtrée
    var section by rememberSaveable { mutableStateOf("") } // la page des réglages ouverte ; vide : les onglets
    var more by remember { mutableStateOf(false) } // le menu « Plus » de l'onglet Dépenses
    val kept = rememberSaveableStateHolder() // la période des stats, retrouvée au retour

    // À l'ouverture, à chaque retour dans l'appli, et au retour du réseau.
    LifecycleResumeEffect(vm) {
        vm.visible()
        vm.refresh()
        val stop = onNetworkReturn(context) { vm.refresh() }
        onPauseOrDispose {
            stop()
            vm.hidden()
        }
    }
    LaunchedEffect(ui.sessionLost, ui.gone) {
        if (ui.sessionLost) onSessionLost()
        else if (ui.gone) {
            vm.goneSeen()
            onGone()
        }
    }
    LaunchedEffect(ui.sharedUsed) {
        if (ui.sharedUsed) {
            sharedDone()
            vm.sharedCleared()
        }
    }
    ui.piece?.let { p ->
        LaunchedEffect(p) {
            val failed = try {
                context.startActivity(
                    Intent(Intent.ACTION_VIEW).setDataAndType(FileProvider.getUriForFile(context, PIECES, p.file), p.type)
                        .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK),
                )
                0
            } catch (e: ActivityNotFoundException) {
                R.string.piece_no_viewer
            } catch (e: RuntimeException) {
                R.string.sync_failed
            }
            vm.pieceShown(failed)
        }
    }

    fun viewPiece(id: Long) = vm.viewPiece(id, File(context.cacheDir, "pieces"))

    // uri nul : le fichier partagé par une autre appli.
    fun attachPiece(id: Long, uri: Uri?) {
        val from = uri ?: shared ?: return
        vm.attachPiece(
            id, uri == null,
            read = { context.contentResolver.openInputStream(from)!!.use { it.readNBytes(PIECE_MAX + 1) } },
            sent = { File(context.cacheDir, "pieces/photo.jpg").delete() },
        )
    }

    val d = ui.data
    val canWrite = d != null && d.project.accessLevel >= 2 && !d.project.archived && d.members.any { it.activated }
    // Le raccourci de l'icône « Ajouter une dépense » : le formulaire s'ouvre dès que le projet est lu.
    // Avant le formulaire : s'il y en a déjà un d'ouvert, la demande est oubliée, pas rejouée à sa fermeture.
    LaunchedEffect(add, d != null) {
        if (add && d != null) {
            if (canWrite && editing == null) editing = 0
            addDone()
        }
    }
    val fixing = retry
    if (d != null && fixing != null) {
        BackHandler { retry = null }
        val self = selfMember(d.members, me, guestMember)?.id ?: 0L
        // Une création refusée repart en nouvelle dépense (identifiant 0) ; une modification garde sa dépense.
        val bill = remember(fixing) { fixing.bill.let { if (fixing.kind == Op.CREATE) it.copy(id = 0) else it } }
        BillForm(d, bill, null, self, emptyList(), {},
            onSave = { bs, ticket -> retry = null; vm.correct(fixing, bs, ticket) },
            onTrash = {},
            onCancel = { retry = null })
        return
    }
    val edited = editing
    var targets by remember { mutableStateOf(emptyList<Project>()) } // où déplacer la dépense ouverte
    LaunchedEffect(edited) { targets = if (edited != null && edited > 0 && me != null) vm.moveTargets() else emptyList() }
    ui.moveFailed?.let { failed ->
        AlertDialog(
            onDismissRequest = { vm.moveSeen() },
            title = { Text(stringResource(R.string.move_failed)) },
            text = { Text(if (failed.missing.isEmpty()) stringResource(failed.message) else stringResource(failed.message, failed.project, failed.missing.joinToString(", "))) },
            confirmButton = { TextButton(onClick = { vm.moveSeen() }) { Text(stringResource(R.string.ok)) } },
        )
    }
    if (d != null && edited != null) {
        // Lue à l'ouverture seulement : la synchronisation peut changer l'identifiant d'une dépense provisoire
        // pendant la saisie, la base la retrouve à l'enregistrement.
        // Gardée aussi quand l'écran tourne : relue alors, elle ferait passer le changement d'une autre personne pour une saisie.
        val opened = rememberSaveable(edited) { d.bills.firstOrNull { it.id == edited }?.let { billJson(it).toString() }.orEmpty() }
        // Provisoire et partie depuis, l'appli tuée entre-temps : son nouvel identifiant est oublié, l'enregistrer la créerait deux fois.
        val bill = remember(opened) { if (opened.isEmpty() || edited < 0 && d.bills.none { it.id == edited }) null else parseBill(org.json.JSONObject(opened)) }
        if (edited == 0L || bill != null) {
            BackHandler { closeForm() }
            // Proposé comme payeur : la personne liée au compte, ou celle du lien d'invité.
            val self = selfMember(d.members, me, guestMember)?.id ?: 0L
            val from = remember(edited, copying) {
                if (edited != 0L) null else d.bills.firstOrNull { it.id == copying }
                    ?.duplicate(d.members.filter { it.activated }.map { it.id }.toSet(), self, System.currentTimeMillis() / 1000)
            }
            BillForm(
                d, bill, from, self, targets,
                onMove = { to ->
                    closeForm()
                    vm.moveBill(edited, to)
                },
                onSave = { bs, ticket ->
                    closeForm()
                    vm.saveBills(bs, ticket, listOfNotNull(bill))
                },
                onTrash = {
                    closeForm()
                    vm.trashBill(edited)
                },
                onCancel = { closeForm() },
            )
            return
        }
    }

    if (d != null && section != "") {
        val back = { section = "" }
        BackHandler(onBack = back)
        when (section) {
            "repeats" -> RepeatsScreen(d, canWrite, busy, onBack = back, onSave = { b, was -> vm.saveBills(listOf(b), opened = listOf(was)) }, onOpen = { editing = it })
            "sort" -> if (canWrite) SortScreen(d, onBack = back) { vm.saveBills(it, opened = d.bills) } else section = "" // archivé entre-temps
            "labels" -> LabelsScreen(vm, d, ui, onBack = back)
            "journal" -> JournalScreen(vm, onBack = back)
            "trash" -> TrashScreen(vm, d, ui, guest = me == null, onBack = back)
            else -> SettingsScreen(section, vm, d, ui, me, onBack = back)
        }
        return
    }
    BackHandler(onBack = onBack)
    BackHandler(opening != null) { opening = null; tab = 2 } // venu des stats : on y revient
    val t = settling
    if (d != null && t != null && !canWrite) settling = null // archivé entre-temps
    if (d != null && t != null && canWrite) {
        val names = d.members.associate { it.id to it.name }
        val from = names[t.from] ?: "?"
        val to = names[t.to] ?: "?"
        // Le montant proposé, à changer si une partie seulement est rendue.
        var typed by remember(t) { mutableStateOf(String.format(java.util.Locale.ROOT, "%.2f", t.amount).replace('.', ',')) }
        val amount = parseAmount(typed)
        AlertDialog(
            onDismissRequest = { settling = null },
            title = { Text(stringResource(R.string.settle_title)) },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState())) {
                    Text(stringResource(R.string.plan_line, from, money(t.amount, d.project.currency), to))
                    OutlinedTextField(
                        typed, { typed = it }, Modifier.fillMaxWidth().padding(top = 12.dp), singleLine = true, isError = amount == null,
                        label = { Text(stringResource(R.string.form_amount)) },
                        supportingText = { Text(stringResource(R.string.settle_part)) },
                        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Decimal),
                    )
                }
            },
            confirmButton = {
                TextButton(enabled = amount != null, onClick = {
                    settling = null
                    // Comme le site : une dépense « de → à » payée par qui rembourse, pour qui reçoit seul.
                    val b = Bill(0, "$from → $to", "", amount!!, System.currentTimeMillis() / 1000, t.from, listOf(t.to), d.reimbursementCategory.takeIf { it != 0L } ?: -11, 0)
                    vm.saveBill(b)
                }) { Text(stringResource(R.string.save)) }
            },
            dismissButton = { TextButton(onClick = { settling = null }) { Text(stringResource(R.string.cancel)) } },
        )
    }
    Scaffold(
        topBar = {
            Column {
                BoardBar(
                    d?.project?.name.orEmpty(),
                    navigation = { TextButton(onClick = onBack) { Text(stringResource(R.string.back)) } },
                    actions = {
                        // Deux boutons ne laissaient plus la place du nom du projet.
                        if (tab != 0 || d == null) TextButton(onClick = { vm.refresh() }, enabled = !busy) { Text(stringResource(R.string.refresh)) }
                        else Box {
                            TextButton(onClick = { more = true }) { Text(stringResource(R.string.more)) }
                            DropdownMenu(expanded = more, onDismissRequest = { more = false }) {
                                DropdownMenuItem(text = { Text(stringResource(R.string.refresh)) }, onClick = { more = false; vm.refresh() }, enabled = !busy)
                                val unsorted = d.bills.count { it.categoryId == 0L }
                                if (canWrite && unsorted > 0) DropdownMenuItem(text = { Text(stringResource(R.string.sort_menu, unsorted)) }, onClick = { more = false; section = "sort" })
                                listOf("repeats" to R.string.repeats_title, "trash" to R.string.trash_title, "journal" to R.string.journal_title).forEach { (to, label) ->
                                    DropdownMenuItem(text = { Text(stringResource(label)) }, onClick = { more = false; section = to })
                                }
                            }
                        }
                    },
                )
                // Les onglets prolongent le bandeau d'ardoise. Un quart de la largeur chacun, plus si un grand texte
                // le demande : la rangée défile alors, sans couper les mots.
                OnBoard {
                    BoxWithConstraints(Modifier.background(Board.background).windowInsetsPadding(ScaffoldDefaults.contentWindowInsets.only(WindowInsetsSides.Horizontal))) {
                        PrimaryScrollableTabRow(selectedTabIndex = tab, containerColor = Board.background, contentColor = Board.Ink, edgePadding = 0.dp, minTabWidth = maxWidth / 4) {
                            listOf(R.string.tab_bills, R.string.tab_balances, R.string.tab_stats, R.string.tab_project).forEachIndexed { i, label ->
                                Tab(selected = tab == i, onClick = { tab = i; opening = null }, text = { Text(stringResource(label), maxLines = 1, softWrap = false) })
                            }
                        }
                    }
                }
            }
        },
        floatingActionButton = {
            if (canWrite && tab < 2) ExtendedFloatingActionButton(onClick = { editing = 0 }) { Text(stringResource(R.string.bill_add)) }
        },
    ) { padding ->
        Column(Modifier.padding(padding).fillMaxSize()) {
            if (busy) Loading()
            if (status != 0) Column(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) { ErrorLine(status) }
            if (d == null) return@Column
            if (d.refusals.isNotEmpty()) {
                Column(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
                    Text(stringResource(R.string.refusal_head, d.project.name), color = MaterialTheme.colorScheme.error)
                    d.refusals.forEach { r ->
                        Text(stringResource(R.string.refusal_line, r.bill.what, money(r.bill.amount, d.project.currency), r.status), color = MaterialTheme.colorScheme.error)
                        Row {
                            if (canWrite && r.kind != Op.DELETE) TextButton(onClick = { retry = r }) { Text(stringResource(R.string.refusal_fix)) }
                            TextButton(onClick = { vm.dropRefusal(r.seq) }) { Text(stringResource(R.string.refusal_drop)) }
                        }
                    }
                }
            }
            // Les refus d'avant la mise à jour, dont la saisie n'a pas été gardée.
            if (d.refused > d.refusals.size) {
                Column(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
                    Text(pluralStringResource(R.plurals.refused, d.refused - d.refusals.size, d.refused - d.refusals.size), color = MaterialTheme.colorScheme.error)
                    TextButton(onClick = { vm.clearRefused() }) { Text(stringResource(R.string.ok)) }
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
            PullToRefreshBox(isRefreshing = false, onRefresh = { vm.refresh() }, modifier = Modifier.fillMaxSize()) {
                if (tab == 0) {
                    Bills(d, canWrite, guest = me == null, shared != null, busy, status, ::viewPiece, ::attachPiece, vm::removePiece, onBulk = { vm.saveBills(it, opened = d.bills) }, onCopy = { copying = it; editing = 0 }, opening = opening, onFilter = { opening = null }, onHistory = vm::history, onTrash = { section = "trash" }) { editing = it }
                } else if (tab == 1) {
                    Balances(d, canWrite) { settling = it }
                } else if (tab == 2) {
                    kept.SaveableStateProvider("stats") { StatsTab(d, ui.budgets) { opening = it; tab = 0 } }
                } else {
                    ManageTab(vm, d, ui, guest = me == null) { section = it }
                }
            }
        }
    }
}

@Composable
private fun Bills(
    d: ProjectData, canWrite: Boolean, guest: Boolean, shared: Boolean, busy: Boolean, status: Int,
    onView: (Long) -> Unit, onAttach: (Long, Uri?) -> Unit, onRemove: (Long) -> Unit, onBulk: (List<Bill>) -> Unit, onCopy: (Long) -> Unit, opening: Opening?, onFilter: () -> Unit, onHistory: suspend (Long) -> History?, onTrash: () -> Unit, onOpen: (Long) -> Unit,
) {
    val context = LocalContext.current
    // La dépense qui recevra la photo ou le fichier choisi : gardée pendant que l'autre appli est devant.
    var target by rememberSaveable { mutableStateOf(0L) }
    val photo = remember { FileProvider.getUriForFile(context, PIECES, File(context.cacheDir, "pieces/photo.jpg")) }
    val takePhoto = rememberCamera(photo) { onAttach(target, photo) }
    val picker = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri -> if (uri != null) onAttach(target, uri) }

    val names = remember(d.members) { d.members.associate { it.id to it.name } }
    val categories = remember(d.categories) { d.categories.associate { it.id to it.name } }
    val modes = remember(d.paymentModes) { d.paymentModes.associate { it.id to it.name } }
    val reimbursement = stringResource(R.string.bill_reimbursement)
    // Ce que la recherche lit d'une dépense : quoi, commentaire, montant, payeur, bénéficiaires, catégorie, moyen.
    fun searchTexts() = d.bills.associate { b ->
        b.id to fold(
            listOf(b.what, b.comment, String.format(Locale.ROOT, "%.2f", b.amount), names[b.payerId], categories[b.categoryId], modes[b.paymentModeId])
                .plus(b.owerIds.map { names[it] }).plus(if (d.isReimbursement(b)) reimbursement else null)
                .filterNotNull().joinToString(" "),
        )
    }
    var query by rememberSaveable { mutableStateOf("") }
    // Préparé hors du fil de l'écran, que des milliers de dépenses figeraient ; nul : pas encore prêt. Une recherche
    // restaurée (rotation) l'attend : une liste vide un instant perdrait la modification en masse et le défilement.
    val restored = remember { if (query.isBlank()) null else searchTexts() }
    val texts by produceState(restored, d.bills, names, categories, modes, reimbursement) {
        value = withContext(Dispatchers.Default) { searchTexts() }
    }
    var detail by rememberSaveable { mutableStateOf<Long?>(null) }
    // Les filtres s'ajoutent à la recherche. 0 ou nul : tout.
    var fCategory by rememberSaveable { mutableStateOf(opening?.category) }
    var fMode by rememberSaveable { mutableStateOf<Long?>(null) }
    var fPerson by rememberSaveable { mutableStateOf(0L) }
    var fPeriod by rememberSaveable { mutableIntStateOf(opening?.period ?: 0) } // 1 ce mois-ci, 2 le mois dernier, 3 cette année, 4 fMonth, 5 fFrom et fTo
    var fMonth by rememberSaveable { mutableStateOf(opening?.month.orEmpty()) } // « 2026-08 », venu des stats
    var fFrom by rememberSaveable { mutableStateOf(opening?.from.orEmpty()) } // dates libres (période 5), « 2026-08-01 » ; vide : sans borne
    var fTo by rememberSaveable { mutableStateOf(opening?.to.orEmpty()) }
    var filtering by rememberSaveable { mutableStateOf(false) }
    // Filtre changé à la main : celui des stats ne doit pas revenir après l'ouverture d'une dépense.
    LaunchedEffect(fCategory, fPeriod, fFrom, fTo) {
        if (opening != null && (fCategory != opening.category || fPeriod != opening.period || fFrom != opening.from || fTo != opening.to)) onFilter()
    }
    val filter = remember(fCategory, fMode, fPerson, fPeriod, fMonth, fFrom, fTo) {
        val today = LocalDate.now()
        val month = today.withDayOfMonth(1)
        val (from, to) = when (fPeriod) {
            1 -> soFar(today, false) // jusqu'à aujourd'hui, comme les stats et le site
            2 -> month.minusMonths(1) to month
            3 -> soFar(today, true)
            4 -> YearMonth.parse(fMonth).atDay(1) to YearMonth.parse(fMonth).plusMonths(1).atDay(1)
            else -> null to null
        }
        fun start(day: LocalDate?) = day?.atStartOfDay(ZoneId.systemDefault())?.toEpochSecond()
        if (fPeriod == 5) freeRange(fFrom, fTo, ZoneId.systemDefault()).let { Filter(fCategory, fMode, fPerson, it.first, it.second) }
        else Filter(fCategory, fMode, fPerson, start(from) ?: 0, start(to) ?: Long.MAX_VALUE)
    }
    val bills = remember(d.bills, texts, query, filter) { d.bills.filter { filter.keeps(it) && (query.isBlank() || found(query.trim(), texts?.get(it.id).orEmpty())) } }
    if (filtering) {
        @Composable fun <T> group(title: Int, options: List<Pair<T, String>>, chosen: T?, pick: (T?) -> Unit) {
            if (options.isEmpty()) return
            Text(stringResource(title), Modifier.padding(top = 12.dp), style = MaterialTheme.typography.titleSmall)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                // Un second appui retire le filtre.
                options.forEach { (id, name) -> FilterChip(selected = chosen == id, onClick = { pick(if (chosen == id) null else id) }, label = { Text(name) }) }
            }
        }
        AlertDialog(
            onDismissRequest = { filtering = false },
            title = { Text(stringResource(R.string.filter_title)) },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState())) {
                    group(R.string.filter_period, listOf(1 to stringResource(R.string.stats_month), 2 to stringResource(R.string.filter_last_month), 3 to stringResource(R.string.stats_year)) +
                        (if (fPeriod == 4) listOf(4 to monthName(YearMonth.parse(fMonth)).replaceFirstChar { it.uppercase() }) else emptyList()), fPeriod.takeIf { it != 0 }) { fPeriod = it ?: 0; fFrom = ""; fTo = "" }
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        // Une seule borne suffit ; les deux vides, c'est plus de filtre.
                        fun bounds(from: String, to: String) { fFrom = from; fTo = to; fPeriod = if (from.isEmpty() && to.isEmpty()) 0 else 5 }
                        DateBound(R.string.dates_from, fFrom) { bounds(it, fTo) }
                        DateBound(R.string.dates_to, fTo) { bounds(fFrom, it) }
                    }
                    group(R.string.form_category, d.categories.filter { it.name.isNotBlank() }.map { it.id to it.name } + (0L to stringResource(R.string.bulk_no_category)), fCategory) { fCategory = it }
                    group(R.string.filter_person, d.members.map { it.id to it.name }, fPerson.takeIf { it != 0L }) { fPerson = it ?: 0 }
                    group(R.string.form_mode, d.paymentModes.filter { it.name.isNotBlank() }.map { it.id to it.name }, fMode) { fMode = it }
                }
            },
            confirmButton = { TextButton(onClick = { filtering = false }) { Text(stringResource(R.string.close)) } },
            dismissButton = {
                if (filter.active) TextButton(onClick = { fCategory = null; fMode = null; fPerson = 0; fPeriod = 0; fFrom = ""; fTo = "" }) { Text(stringResource(R.string.filter_clear)) }
            },
        )
    }
    // Ce que la liste montre, en CSV, par le partage d'Android : un fichier du cache prêté à l'appli choisie.
    val csvHead = stringResource(R.string.csv_head)
    fun export() {
        runCatching {
            val file = File(context.cacheDir, "pieces/ardoise.csv")
            file.parentFile?.mkdirs()
            // Avec la marque UTF-8 : sans elle, Excel lit mal les accents.
            file.writeText("\uFEFF" + csv(csvHead, d, bills, reimbursement, ZoneId.systemDefault()))
            val uri = FileProvider.getUriForFile(context, PIECES, file)
            context.startActivity(
                Intent.createChooser(
                    Intent(Intent.ACTION_SEND).setType("text/csv").putExtra(Intent.EXTRA_STREAM, uri)
                        .apply { clipData = ClipData.newRawUri(null, uri) }.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION),
                    null,
                ),
            )
        }
    }

    // Sélection multiple : un appui long (ou le bouton sous la recherche) l'ouvre, un appui coche ensuite.
    var picking by rememberSaveable { mutableStateOf(false) }
    var picked by rememberSaveable { mutableStateOf(setOf<Long>()) }
    var bulk by rememberSaveable { mutableIntStateOf(0) } // le champ à changer : 1 catégorie, 2 moyen de paiement, 3 payeur
    var menu by remember { mutableStateOf(false) }
    fun leave() { picking = false; picked = emptySet(); bulk = 0 }
    if (picking && !canWrite) leave() // projet archivé entre-temps
    BackHandler(enabled = picking) { leave() }
    // Ce qui est coché et visible : une dépense disparue, renumérotée par la synchronisation ou cachée par la
    // recherche ne compte pas, et ne sera pas modifiée.
    val chosen = remember(bills, picked) { bills.filter { it.id in picked } }
    if (bulk != 0 && chosen.isEmpty()) bulk = 0
    if (bulk != 0) {
        val options = when (bulk) {
            1 -> listOf(0L to stringResource(R.string.bulk_no_category)) + d.categories.filter { it.name.isNotBlank() }.map { it.id to it.name }
            2 -> listOf(0L to stringResource(R.string.bulk_no_mode)) + d.paymentModes.filter { it.name.isNotBlank() }.map { it.id to it.name }
            else -> d.members.filter { it.activated }.map { it.id to it.name }
        }
        val kept = if (bulk == 2) 0 else chosen.count { d.isReimbursement(it) }
        AlertDialog(
            onDismissRequest = { bulk = 0 },
            title = { Text(stringResource(when (bulk) { 1 -> R.string.form_category; 2 -> R.string.form_mode; else -> R.string.form_payer })) },
            text = {
                LazyColumn {
                    item { Text(pluralStringResource(R.plurals.bulk_picked, chosen.size, chosen.size)) }
                    if (kept > 0) item { Text(pluralStringResource(R.plurals.bulk_kept, kept, kept), style = MaterialTheme.typography.bodySmall) }
                    items(options, key = { it.first }) { (id, name) ->
                        ListItem(
                            headlineContent = { Text(name) },
                            colors = ListItemDefaults.colors(containerColor = Color.Transparent),
                            modifier = Modifier.clickable {
                                onBulk(bulkChange(chosen, d.reimbursementCategory, id.takeIf { bulk == 1 }, id.takeIf { bulk == 2 }, id.takeIf { bulk == 3 }))
                                leave()
                            },
                        )
                    }
                }
            },
            confirmButton = {},
            dismissButton = { TextButton(onClick = { bulk = 0 }) { Text(stringResource(R.string.cancel)) } },
        )
    }

    d.bills.firstOrNull { it.id == detail }?.let { b ->
        val part = remember(d.members, b) { shares(d.members, b) }
        AlertDialog(
            onDismissRequest = { detail = null },
            title = { Text(b.what) },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState())) {
                    // Le détail reste devant pendant qu'une pièce se télécharge : l'attente et l'échec se lisent ici.
                    if (busy) Loading()
                    if (status != 0) ErrorLine(status)
                    Text(money(b.amount, d.project.currency), style = MaterialTheme.typography.titleLarge)
                    Text(stringResource(R.string.bill_line, showDate(dateOf(b.timestamp)), names[b.payerId] ?: "?"))
                    Text(stringResource(R.string.form_owers), Modifier.padding(top = 12.dp), style = MaterialTheme.typography.titleMedium)
                    b.owerIds.forEach { Text(stringResource(R.string.detail_field, names[it] ?: "?", money(part[it] ?: 0.0, d.project.currency))) }
                    Spacer(Modifier.height(12.dp))
                    if (d.isReimbursement(b)) Text(reimbursement)
                    categories[b.categoryId]?.let { Text(stringResource(R.string.detail_field, stringResource(R.string.form_category), it)) }
                    modes[b.paymentModeId]?.let { Text(stringResource(R.string.detail_field, stringResource(R.string.form_mode), it)) }
                    if (b.repeat != "n" && b.repeat in REPEATS) {
                        Text(stringResource(R.string.detail_field, stringResource(R.string.form_repeat), repeatLabel(b)))
                        dayOrNull(b.repeatUntil)?.let { Text(stringResource(R.string.form_until, showDate(it))) }
                    }
                    if (b.comment.isNotEmpty()) Text(b.comment, Modifier.padding(top = 12.dp))
                    if (b.id in d.waiting) Text(stringResource(R.string.bill_waiting), Modifier.padding(top = 12.dp))
                    Text(stringResource(R.string.piece_title), Modifier.padding(top = 12.dp), style = MaterialTheme.typography.titleMedium)
                    if (b.id <= 0) {
                        Text(stringResource(R.string.piece_later)) // pas encore connue du serveur
                    } else {
                        fun act(action: () -> Unit) { detail = null; target = b.id; action() }
                        // Le détail reste ouvert : on y revient en quittant la visionneuse.
                        if (b.hasAttachment) TextButton(onClick = { onView(b.id) }) { Text(stringResource(R.string.piece_view)) }
                        // Retirer ou remplacer une pièce est sans retour : le serveur le refuse à un invité.
                        if (canWrite && !(guest && b.hasAttachment)) {
                            if (b.hasAttachment) Text(stringResource(R.string.piece_replaces), style = MaterialTheme.typography.bodySmall)
                            if (shared) TextButton(onClick = { act { onAttach(b.id, null) } }) { Text(stringResource(R.string.piece_attach_shared)) }
                            TextButton(onClick = { act { File(context.cacheDir, "pieces").apply { mkdirs(); resolve("photo.jpg").delete() }; takePhoto() } }) { Text(stringResource(R.string.piece_photo)) }
                            TextButton(onClick = { act { picker.launch(PIECE_TYPES) } }) { Text(stringResource(R.string.piece_pick)) }
                            if (b.hasAttachment) TextButton(onClick = { act { onRemove(b.id) } }) { Text(stringResource(R.string.piece_remove)) }
                        } else if (!b.hasAttachment) {
                            Text(stringResource(R.string.piece_none))
                        }
                        HistoryOf(b.id, onHistory)
                    }
                }
            },
            confirmButton = {
                if (canWrite) {
                    // Affichés de droite à gauche : « Modifier » reste au bord, à sa place d'avant.
                    TextButton(onClick = { detail = null; onOpen(b.id) }) { Text(stringResource(R.string.detail_edit)) }
                    TextButton(onClick = { detail = null; onCopy(b.id) }) { Text(stringResource(R.string.detail_copy)) }
                }
            },
            dismissButton = { TextButton(onClick = { detail = null }) { Text(stringResource(R.string.close)) } },
        )
    }

    // De la place sous la liste : le bouton « Ajouter » ne cache pas la dernière dépense.
    Column(Modifier.fillMaxSize()) {
    if (picking) {
        Text(
            pluralStringResource(R.plurals.bulk_picked, chosen.size, chosen.size),
            Modifier.padding(start = 16.dp, top = 8.dp).semantics { liveRegion = LiveRegionMode.Polite },
            style = MaterialTheme.typography.titleSmall,
        )
        FlowRow(Modifier.padding(horizontal = 4.dp)) {
            TextButton(onClick = { picked = bills.map { it.id }.toSet() }) { Text(stringResource(R.string.bulk_all)) }
            Box {
                TextButton(onClick = { menu = true }, enabled = chosen.isNotEmpty()) { Text(stringResource(R.string.bulk_edit)) }
                DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                    listOf(R.string.form_category, R.string.form_mode, R.string.form_payer).forEachIndexed { i, label ->
                        DropdownMenuItem(text = { Text(stringResource(label)) }, onClick = { menu = false; bulk = i + 1 })
                    }
                }
            }
            TextButton(onClick = { leave() }) { Text(stringResource(R.string.cancel)) }
        }
        HorizontalDivider()
    }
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
            item(key = "filter") {
                FlowRow(Modifier.padding(horizontal = 4.dp)) {
                    TextButton(onClick = { filtering = true }) { Text(stringResource(if (filter.active) R.string.filter_on else R.string.filter_title)) }
                    if (bills.isNotEmpty()) TextButton(onClick = { export() }) { Text(stringResource(R.string.csv_export)) }
                }
            }
            // Après la recherche et non en premier : arrivée pendant la synchronisation, la ligne resterait cachée au-dessus de la liste.
            if (d.fresh.isNotEmpty() && !filter.active && query.isBlank()) item(key = "fresh") {
                Text(
                    pluralStringResource(R.plurals.fresh, d.fresh.size, d.fresh.size),
                    Modifier.padding(horizontal = 16.dp, vertical = 8.dp),
                    style = MaterialTheme.typography.bodySmall,
                )
            }
            // Le total de ce qui est montré : « combien en courses ce mois-ci ». Hors remboursements, comme les stats.
            val spent = bills.filterNot { d.isReimbursement(it) }
            if ((filter.active || query.isNotBlank()) && spent.isNotEmpty()) item(key = "total") {
                Text(
                    pluralStringResource(R.plurals.filter_total, spent.size, spent.size, money(spent.sumOf { it.amount }, d.project.currency)),
                    Modifier.padding(horizontal = 16.dp).semantics { liveRegion = LiveRegionMode.Polite },
                    style = MaterialTheme.typography.bodySmall,
                )
            }
            if (bills.isEmpty()) item { if (query.isBlank() || texts != null) Text(stringResource(R.string.search_none), Modifier.padding(16.dp)) }
            else if (canWrite && !picking) item(key = "pick") { TextButton(onClick = { picking = true }, modifier = Modifier.padding(horizontal = 4.dp)) { Text(stringResource(R.string.bulk_start)) } }
        }
        items(bills, key = { it.id }) { b ->
            val payer = names[b.payerId] ?: "?"
            val line = stringResource(R.string.bill_line, showDate(dateOf(b.timestamp)), payer) +
                (if (d.isReimbursement(b)) "\n" + reimbursement else "") +
                (if (b.hasAttachment) "\n" + stringResource(R.string.piece_title) else "") +
                (if (b.id in d.waiting) "\n" + stringResource(R.string.bill_waiting) else "")
            val on = b.id in picked
            val start = stringResource(R.string.bulk_start)
            ListItem(
                // Dit en mots, lu avec la ligne par le lecteur d'écran : la couleur n'y est pour rien.
                overlineContent = d.fresh[b.id]?.let { kind -> { Text(stringResource(if (kind == MARK_NEW) R.string.bill_new else R.string.bill_changed)) } },
                headlineContent = { Text(b.what) },
                supportingContent = { Text(line) },
                // Sans action propre : la case suit la ligne, qui porte l'appui et son état pour le lecteur d'écran.
                leadingContent = if (picking) { { Checkbox(checked = on, onCheckedChange = null) } } else null,
                trailingContent = { Text(money(b.amount, d.project.currency), style = MaterialTheme.typography.bodyLarge) },
                modifier = Modifier.combinedClickable(
                    onClickLabel = stringResource(if (picking) R.string.bulk_toggle else R.string.detail_open),
                    onLongClickLabel = start.takeIf { canWrite && !picking },
                    onLongClick = if (canWrite && !picking) { { picking = true; picked = picked + b.id } } else null,
                ) { if (picking) picked = if (on) picked - b.id else picked + b.id else detail = b.id },
            )
            HorizontalDivider()
        }
        if (d.trashed.isNotEmpty() && query.isBlank()) {
            item(key = "trash") { TextButton(onClick = onTrash, modifier = Modifier.padding(horizontal = 4.dp)) { Text(stringResource(R.string.trash_open, d.trashed.size)) } }
        }
    }
}
}

@Composable
private fun Balances(d: ProjectData, canWrite: Boolean, onSettle: (Transfer) -> Unit) {
    val exact = remember(d.members, d.bills) { balances(d.members, d.bills) }
    val plan = remember(exact) { settlePlan(exact, d.members.map { it.id }) }
    val bal = remember(exact) { exact.mapValues { roundBalance(it.value) } } // ce qui s'affiche et se compare
    val names = remember(d.members) { d.members.associate { it.id to it.name } }
    val shown = d.members.filter { it.activated || abs(bal[it.id] ?: 0.0) >= 0.005 }
    var who by rememberSaveable { mutableStateOf<Long?>(null) } // la personne dont on lit le détail
    d.members.firstOrNull { it.id == who }?.let { BalanceDetailDialog(d, it) { who = null } }
    val context = LocalContext.current
    val resources = LocalResources.current
    // Le bilan en texte, pour n'importe quelle messagerie : les soldes, puis qui doit combien à qui.
    fun share() {
        val text = buildString {
            appendLine(d.project.name)
            shown.forEach { m -> appendLine(resources.getString(R.string.detail_field, m.name, signed(bal[m.id] ?: 0.0, d.project.currency))) }
            if (plan.isNotEmpty()) appendLine().appendLine(resources.getString(R.string.plan_title))
            plan.forEach { t -> appendLine(resources.getString(R.string.plan_line, names[t.from] ?: "?", money(t.amount, d.project.currency), names[t.to] ?: "?")) }
        }.trim()
        runCatching { context.startActivity(Intent.createChooser(Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, text), null)) }
    }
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
                        modifier = Modifier.clickable(onClickLabel = stringResource(R.string.balance_open)) { who = m.id },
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
                        val line = stringResource(R.string.plan_line, names[t.from] ?: "?", money(t.amount, d.project.currency), names[t.to] ?: "?")
                        // Plusieurs boutons portent le même mot : celui qui n'entend que le bouton doit savoir de qui il s'agit.
                        val spoken = stringResource(R.string.detail_field, stringResource(R.string.plan_settle), line)
                        Text(
                            line,
                            Modifier.weight(1f).padding(vertical = 6.dp),
                            style = MaterialTheme.typography.bodyLarge,
                        )
                        if (canWrite) TextButton(onClick = { onSettle(t) }, modifier = Modifier.semantics { contentDescription = spoken }) { Text(stringResource(R.string.plan_settle)) }
                    }
                }
                item { TextButton(onClick = { share() }, modifier = Modifier.padding(horizontal = 4.dp, vertical = 8.dp)) { Text(stringResource(R.string.balance_share)) } }
            }
        }
    }
}

/** D'où vient le solde d'une personne : ce qu'elle a payé, sa part, ses remboursements, puis les dépenses qui comptent et leur effet. */
@Composable
private fun BalanceDetailDialog(d: ProjectData, m: Member, onClose: () -> Unit) {
    val detail = remember(d.members, d.bills, m.id) { balanceDetail(d.members, d.bills, m.id, d.reimbursementCategory) }
    val cur = d.project.currency
    AlertDialog(
        onDismissRequest = onClose,
        title = { Text(m.name) },
        text = {
            LazyColumn {
                item {
                    listOf(
                        R.string.stats_paid to money(detail.paid, cur), R.string.stats_share to money(detail.share, cur),
                        R.string.balance_given to money(detail.given, cur), R.string.balance_received to money(detail.received, cur),
                        R.string.balance_total to signed(detail.balance, cur),
                    ).forEach { (label, v) -> Row { Text(stringResource(label), Modifier.weight(1f)); Text(v) } }
                    Text(stringResource(R.string.balance_formula), Modifier.padding(top = 8.dp), style = MaterialTheme.typography.bodySmall)
                    Text(stringResource(R.string.balance_lines), Modifier.padding(top = 12.dp).semantics { heading() }, style = MaterialTheme.typography.titleSmall)
                }
                items(detail.lines, key = { it.first.id }) { (b, effect) ->
                    Row(Modifier.padding(vertical = 6.dp)) {
                        Column(Modifier.weight(1f)) {
                            Text(b.what)
                            Text(showDate(dateOf(b.timestamp)) + ", " + money(b.amount, cur), style = MaterialTheme.typography.bodySmall)
                        }
                        Text(signed(effect, cur))
                    }
                }
            }
        },
        confirmButton = { TextButton(onClick = onClose) { Text(stringResource(R.string.close)) } },
    )
}

/**
 * Prend une photo dans into. L'appli déclare la permission de l'appareil photo (lecture des QR codes) : Android
 * l'exige alors aussi pour demander une photo à l'appli d'appareil photo, d'où la demande avant.
 */
@Composable
private fun rememberCamera(into: Uri, onTaken: () -> Unit): () -> Unit {
    val context = LocalContext.current
    val camera = rememberLauncherForActivityResult(ActivityResultContracts.TakePicture()) { taken -> if (taken) onTaken() }
    val ask = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        if (granted) runCatching { camera.launch(into) }
        else Toast.makeText(context, R.string.camera_denied, Toast.LENGTH_LONG).show()
    }
    return { ask.launch(Manifest.permission.CAMERA) }
}

/**
 * Les premières pages d'un ticket reçu en PDF, dessinées sur fond blanc : lues ensuite comme des photos (#30).
 * shortcut: le texte du PDF n'est pas extrait mais relu sur l'image (Android ne sait pas l'extraire), passer à une extraction si la lecture se trompe sur des PDF nets.
 */
private fun pdfPages(context: Context, uri: Uri): List<Bitmap> {
    // Copié d'abord : le dessin demande un fichier où l'on se déplace, ce qu'un fournisseur de contenu ne garantit pas.
    val copy = File.createTempFile("ticket", ".pdf", File(context.cacheDir, "pieces").apply { mkdirs() }) // un nom par lecture : deux lectures peuvent se croiser
    try {
        val bytes = context.contentResolver.openInputStream(uri)!!.use { it.readNBytes(PIECE_MAX + 1) }
        require(bytes.size <= PIECE_MAX) { "PDF trop gros" }
        copy.writeBytes(bytes)
        val fd = ParcelFileDescriptor.open(copy, ParcelFileDescriptor.MODE_READ_ONLY)
        // Protégé par mot de passe ou abîmé : le dessin refuse le fichier, qui ne reste pas ouvert.
        val renderer = try { PdfRenderer(fd) } catch (e: Throwable) { fd.close(); throw e }
        return renderer.use { pdf ->
            (0 until minOf(pdf.pageCount, 3)).map { i ->
                pdf.openPage(i).use { page ->
                    // 1600 points au plus long, ce que la lecture garde d'une photo : le dessin remplit l'image, sans la déformer.
                    val scale = 1600f / maxOf(page.width, page.height)
                    Bitmap.createBitmap((page.width * scale).toInt().coerceAtLeast(1), (page.height * scale).toInt().coerceAtLeast(1), Bitmap.Config.ARGB_8888).also {
                        it.eraseColor(android.graphics.Color.WHITE)
                        page.render(it, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY)
                    }
                }
            }
        }
    } finally {
        copy.delete()
    }
}

// La lecture d'un ticket tourne hors du formulaire, qui reprend son résultat par sa clé : elle survit à une rotation
// de l'écran, et un autre formulaire ouvert entre-temps ne reçoit pas les articles.
private val ticketWork = CoroutineScope(SupervisorJob() + Dispatchers.Default)
private var ticketJob by mutableStateOf<Pair<Long, Deferred<Ticket?>>?>(null)

/** Un article en cours de saisie : son montant est encore du texte. */
private data class Article(val label: String = "", val amount: String = "", val takers: List<Long> = emptyList())

private val ArticlesSaver = listSaver<List<Article>, Any>(
    save = { list -> list.flatMap { listOf(it.label, it.amount, it.takers.toLongArray()) } },
    restore = { flat -> flat.chunked(3).map { Article(it[0] as String, it[1] as String, (it[2] as LongArray).toList()) } },
)

/** La saisie d'une dépense, nouvelle (bill nul) ou existante. Rien ne part au serveur d'ici : onSave la met en file. */
@OptIn(ExperimentalMaterial3Api::class, ExperimentalLayoutApi::class)
@Composable
private fun BillForm(d: ProjectData, bill: Bill?, from: Bill?, self: Long, targets: List<Project>, onMove: (Project) -> Unit, onSave: (List<Bill>, File?) -> Unit, onTrash: () -> Unit, onCancel: () -> Unit) {
    // Les personnes actives, et celles déjà sur la dépense même désactivées depuis.
    val people = d.members.filter { it.activated || bill?.payerId == it.id || bill?.owerIds?.contains(it.id) == true }
    val init = bill ?: from // from : le modèle d'une copie, pour une nouvelle dépense
    var what by rememberSaveable { mutableStateOf(init?.what.orEmpty()) }
    // Avec le curseur : une touche de calcul écrit là où il est, et le laisse après elle.
    var amountField by rememberSaveable(stateSaver = TextFieldValue.Saver) { mutableStateOf(TextFieldValue(init?.let { amountText(it.amount) }.orEmpty())) }
    val amount = amountField.text
    var day by rememberSaveable { mutableStateOf((bill?.let { dateOf(it.timestamp) } ?: LocalDate.now()).toEpochDay()) }
    var dayChosen by rememberSaveable { mutableStateOf(false) } // validée dans le calendrier, même pour aujourd'hui
    // Une copie laisse de côté qui est sorti du partage depuis : le serveur le refuserait, sans qu'il soit à l'écran.
    var payer by rememberSaveable { mutableStateOf((init?.payerId ?: self).takeIf { id -> bill != null || people.any { it.id == id } } ?: 0L) }
    var owers by rememberSaveable { mutableStateOf(init?.owerIds?.filter { id -> bill != null || people.any { it.id == id } } ?: people.map { it.id }) }
    var category by rememberSaveable { mutableStateOf(init?.categoryId ?: 0L) }
    var mode by rememberSaveable { mutableStateOf(init?.paymentModeId ?: 0L) }
    var comment by rememberSaveable { mutableStateOf(bill?.comment.orEmpty()) }
    // La personne liée au compte n'est connue qu'après la première lecture du serveur : proposée dès qu'elle arrive.
    LaunchedEffect(self) { if (init == null && payer == 0L) payer = self }
    // Vide : répétition inconnue (copie d'une ancienne version), aucun choix coché, rien n'est envoyé.
    var repeat by rememberSaveable { mutableStateOf(if (bill == null) "n" else bill.repeat.orEmpty()) }
    // Le jour de fin de la répétition, 0 : sans fin.
    var until by rememberSaveable { mutableStateOf(dayOrNull(bill?.repeatUntil)?.toEpochDay() ?: 0L) }
    // L'intervalle (« tous les 3 mois »), pour les rythmes où le serveur en tient compte ; il garde celui d'une dépense existante.
    var every by rememberSaveable { mutableStateOf((bill?.repeatFreq ?: 1).toString()) }
    var picking by remember { mutableStateOf(0) } // 1 : la date de la dépense, 2 : la fin de la répétition
    var error by remember { mutableIntStateOf(0) }
    val amountFocus = remember { FocusRequester() }
    val focus = LocalFocusManager.current
    // La répartition, à la création seulement. perPerson : ce qui est écrit pour chaque personne (montant ou pourcentage).
    var split by rememberSaveable { mutableStateOf(Split.PARTS) }
    var perPerson by rememberSaveable { mutableStateOf<Map<Long, String>>(emptyMap()) }
    val byItems = split == Split.ITEMS // article par article : chaque article a son prix et ses preneurs
    // La catégorie reprise de la dernière dépense du même libellé ; jamais après un choix fait à la main.
    var categoryChosen by rememberSaveable { mutableStateOf(false) }
    val hint = if (bill == null && !categoryChosen && what != init?.what.orEmpty()) {
        lastCategory(d.bills, d.members, what).takeIf { id -> d.categories.any { it.id == id && it.name.isNotBlank() } } ?: 0L
    } else 0L
    val shownCategory = if (hint != 0L) hint else category
    var moving by rememberSaveable { mutableStateOf(false) }
    var articles by rememberSaveable(stateSaver = ArticlesSaver) { mutableStateOf(listOf(Article(takers = people.map { it.id }))) }
    // Une photo du ticket préremplit les articles : lue sur le téléphone, rien ne part sur le réseau (#7).
    val ticketContext = LocalContext.current
    val ticketResources = LocalResources.current
    val ticketKey = rememberSaveable { System.nanoTime() }
    val ticketMine = ticketJob?.takeIf { it.first == ticketKey }?.second
    val reading = ticketMine != null
    // Le total annoncé par le ticket lu, en centimes : rappelé tant que les articles ne font pas ce montant.
    var ticketTotal by rememberSaveable { mutableStateOf(0L) }
    // Des articles sont déjà saisis : la lecture les remplace, donc elle demande avant. 1 : photographier, 2 : choisir.
    var ticketAsk by rememberSaveable { mutableIntStateOf(0) }
    // La photo du dernier ticket lu, gardée pour être jointe à la dépense (#27), et le choix de la joindre.
    var ticketKept by rememberSaveable { mutableStateOf("") }
    var ticketKeep by rememberSaveable { mutableStateOf(true) }
    val ticketFile = remember { File(ticketContext.cacheDir, "pieces/ticket.jpg") }
    val ticketPhoto = remember { FileProvider.getUriForFile(ticketContext, PIECES, ticketFile) }
    fun readTicket(uri: Uri, pdf: Boolean = false) {
        val app = ticketContext.applicationContext
        ticketJob?.second?.cancel() // la lecture d'un formulaire quitté ne tourne pas à côté de celle-ci
        ticketJob = ticketKey to ticketWork.async {
            runCatching {
                val photos = try {
                    // Certains fournisseurs annoncent un PDF sans type, ou comme un fichier quelconque : le bouton, lui, le sait.
                    if (pdf || app.contentResolver.getType(uri) == "application/pdf") pdfPages(app, uri)
                    else listOf(ImageDecoder.decodeBitmap(ImageDecoder.createSource(app.contentResolver, uri)) { decoder, info, _ ->
                        decoder.allocator = ImageDecoder.ALLOCATOR_SOFTWARE
                        // La lecture réduit à 1600 points : inutile de décoder en entier une photo de 50 Mpx (200 Mo).
                        decoder.setTargetSampleSize(maxOf(1, maxOf(info.size.width, info.size.height) / 1600))
                    })
                } finally {
                    ticketFile.delete() // la photo prise pour la lecture ne reste pas sur le téléphone
                }
                TicketReader(app).use { reader ->
                    // shortcut: un ticket couché n'est retenté que si rien n'est lu à l'endroit ; détecter le sens des lignes si un ticket couché sort des articles faux.
                    sequenceOf(0f, 90f, 270f).map { turn ->
                        ensureActive()
                        // Les pages d'un PDF font un seul ticket, lues une à une : un « total » en bas de page n'arrête pas les suivantes.
                        val pages = photos.map { photo ->
                            ensureActive()
                            val turned = if (turn == 0f) photo else Bitmap.createBitmap(photo, 0, 0, photo.width, photo.height, Matrix().apply { postRotate(turn) }, true)
                            ticketLines(reader.read(turned))
                        }
                        val (shop, date) = ticketHeader(pages.flatten(), LocalDate.now())
                        val read = pages.map { ticketItems(it) }
                        Ticket(read.flatMap { it.items }, read.lastOrNull { it.total != null }?.total, shop, date)
                    }.firstOrNull { it.items.isNotEmpty() }
                }?.let { t ->
                    // Gardée hors du cache, qu'Android peut vider avant l'envoi ; réduite comme pour la lecture.
                    val keep = File(app.filesDir, "tickets/lu-${System.nanoTime()}.jpg").apply { parentFile?.mkdirs() }
                    // D'un PDF, la première page : la pièce jointe reste une image, comme pour une photo.
                    keep.outputStream().use { photos.first().compress(Bitmap.CompressFormat.JPEG, 80, it) }
                    Ticket(t.items, t.total, t.shop, t.date, keep.path)
                }
            }.onFailure { android.util.Log.w("Ticket", it) }.getOrNull()
        }
    }
    LaunchedEffect(ticketMine) {
        val found = (ticketMine ?: return@LaunchedEffect).await()
        ticketJob = null
        if (found == null) {
            Toast.makeText(ticketContext, R.string.ticket_none, Toast.LENGTH_LONG).show()
        } else {
            articles = found.items.map { (label, price) -> Article(label.take(60), price, people.map { it.id }) }
            ticketTotal = found.total?.let { round(it.toDouble() * 100).toLong() } ?: 0
            // L'enseigne et la date lues ne remplacent rien de saisi : libellé vide, date pas choisie sur une nouvelle dépense (#29).
            if (what.isBlank()) found.shop?.let { what = it }
            if (bill == null && !dayChosen) found.date?.let { day = it.toEpochDay() }
            if (ticketKept.isNotEmpty()) File(ticketKept).delete() // la photo du ticket lu avant celui-ci
            ticketKept = found.photo.orEmpty()
            Toast.makeText(ticketContext, ticketResources.getString(R.string.ticket_done, found.items.size), Toast.LENGTH_LONG).show()
        }
    }
    val ticketPick = rememberLauncherForActivityResult(ActivityResultContracts.GetContent()) { uri -> if (uri != null) readTicket(uri) }
    val ticketPdf = rememberLauncherForActivityResult(ActivityResultContracts.GetContent()) { uri -> if (uri != null) readTicket(uri, pdf = true) }
    val ticketCamera = rememberCamera(ticketPhoto) { readTicket(ticketPhoto) }
    fun ticketStart(how: Int) {
        when (how) {
            1 -> { ticketFile.parentFile?.mkdirs(); ticketCamera() }
            2 -> ticketPick.launch("image/*")
            else -> ticketPdf.launch("application/pdf")
        }
    }
    if (ticketAsk != 0) {
        AlertDialog(
            onDismissRequest = { ticketAsk = 0 },
            text = { Text(stringResource(R.string.ticket_replace)) },
            confirmButton = { TextButton(onClick = { val how = ticketAsk; ticketAsk = 0; ticketStart(how) }) { Text(stringResource(R.string.ticket_replace_ok)) } },
            dismissButton = { TextButton(onClick = { ticketAsk = 0 }) { Text(stringResource(R.string.cancel)) } },
        )
    }
    val items = if (byItems) articles.map { a -> Item(a.label, parseAmount(a.amount)?.let { round(it * 100).toLong() } ?: 0, a.takers) } else null

    // Les parts écrites ; une part illisible ou négative est nulle, un champ vide ne compte pas.
    val written = perPerson.filter { (id, t) -> t.isNotBlank() && people.any { it.id == id } }
        .mapValues { (_, t) -> compute(t)?.takeIf { it >= 0 && it <= 1e9 } }
    val parts = written.mapNotNull { (id, v) -> v?.let { id to if (split == Split.PERCENT) it else Math.round(it * 100) / 100.0 } }.toMap()
    val byPerson = split == Split.AMOUNTS || split == Split.PERSONAL || split == Split.PERCENT

    fun save() {
        val value = if (items == null) editedAmount(amount, bill?.amount) else (items.sumOf { it.cents } / 100.0).takeIf { it > 0 }
        error = when {
            what.isBlank() -> R.string.form_error_what
            items != null && items.any { it.cents <= 0 || it.takers.isEmpty() } -> R.string.form_error_items
            value == null -> R.string.form_error_amount
            payer == 0L -> R.string.form_error_payer
            byPerson && written.values.any { it == null } -> R.string.form_error_part
            byPerson && !splitValid(split, value, parts) -> R.string.form_error_split
            split == Split.PARTS && owers.isEmpty() -> R.string.form_error_owers
            split == Split.PERSONAL && owers.isEmpty() && splitRest(split, value, parts) > 0 -> R.string.form_error_owers
            repeat in STEPPED && every.toLongOrNull() !in 1L..1000L -> R.string.form_error_every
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
        val saved = Bill(
            bill?.id ?: 0, what.trim().take(300), comment.trim().take(1000), value, timestamp, payer, owers, shownCategory, mode,
            hasAttachment = bill?.hasAttachment ?: false,
            repeatFreq = if (repeat in STEPPED) every.toLong() else bill?.repeatFreq ?: 1, // un autre rythme ignore le pas : celui du serveur reste
            repeatSkip = bill?.repeatSkip.orEmpty(),
            repeatResume = bill?.repeatResume.orEmpty(),
            repeatDay = bill?.takeIf { it.timestamp == timestamp && it.repeat == repeat.ifEmpty { null } }?.repeatDay ?: 0, // le serveur l'efface si la date ou le rythme change
            ticketTotal = bill?.ticketTotal ?: 0.0,
            repeat = repeat.ifEmpty { null },
            repeatUntil = if (repeat !in NO_REPEAT && until != 0L) LocalDate.ofEpochDay(until).toString() else null,
        )
        // Une pièce déjà jointe à la main n'est pas remplacée ; hors saisie par articles, le ticket lu ne concerne plus la dépense.
        val ticket = File(ticketKept).takeIf { ticketKept.isNotEmpty() && ticketKeep && items != null && bill?.hasAttachment != true }
        if (ticket == null && ticketKept.isNotEmpty()) File(ticketKept).delete() // non jointe, elle ne reste pas sur le téléphone
        val bills = when {
            items != null -> itemBills(saved, items, d.members)
            byPerson -> splitBills(saved, split, parts, people)
            else -> listOf(saved)
        }
        onSave(bills, ticket)
    }

    if (moving) {
        var to by rememberSaveable { mutableStateOf("") }
        val chosen = targets.firstOrNull { it.id == to }
        AlertDialog(
            onDismissRequest = { moving = false },
            title = { Text(stringResource(R.string.move_bill)) },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState())) {
                    Text(stringResource(R.string.move_help))
                    targets.forEach { p -> RadioRow(p.name, to == p.id) { to = p.id } }
                }
            },
            confirmButton = {
                TextButton(enabled = chosen != null, onClick = {
                    moving = false
                    if (ticketKept.isNotEmpty()) File(ticketKept).delete()
                    chosen?.let(onMove)
                }) { Text(stringResource(R.string.move_ok)) }
            },
            dismissButton = { TextButton(onClick = { moving = false }) { Text(stringResource(R.string.cancel)) } },
        )
    }

    if (picking != 0) {
        DayPicker(
            LocalDate.ofEpochDay(if (picking == 2 && until != 0L) until else day),
            onClose = { picking = 0 },
            onPick = { if (picking == 2) until = it else { day = it; dayChosen = true } },
        )
    }

    Scaffold(
        topBar = {
            BoardBar(
                stringResource(if (bill == null) R.string.form_new else R.string.form_edit),
                navigation = { TextButton(onClick = { if (ticketKept.isNotEmpty()) File(ticketKept).delete(); onCancel() }) { Text(stringResource(R.string.cancel)) } },
                actions = { TextButton(onClick = { save() }) { Text(stringResource(R.string.save)) } },
            )
        },
    ) { padding ->
        Column(
            Modifier.padding(padding).imePadding().fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            ErrorLine(error)
            if (init == null) {
                PhraseField({ readPhrase(it, people, self, LocalDate.now()) }) { p ->
                    // Comme sur le site : ce que la phrase ne dit pas reprend sa valeur de départ, une première phrase corrigée ne laisse rien derrière elle.
                    what = p.what
                    amountField = TextFieldValue(p.amount?.let(::amountText).orEmpty())
                    day = (p.date ?: LocalDate.now()).toEpochDay()
                    dayChosen = p.date != null
                    payer = p.payer ?: self
                    owers = p.owers ?: people.map { it.id }
                    split = Split.PARTS
                    error = 0
                    focus.clearFocus()
                    if (p.amount == null) runCatching { amountFocus.requestFocus() } // le champ n'est pas à l'écran si on quittait « Par articles »
                }
            }
            OutlinedTextField(
                value = what, onValueChange = { what = it }, singleLine = true, modifier = Modifier.fillMaxWidth(),
                label = { Text(stringResource(R.string.form_what)) },
                keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences),
            )
            if (hint != 0L && hint != category) {
                Text(
                    stringResource(R.string.form_category_hint, d.categories.first { it.id == hint }.name),
                    style = MaterialTheme.typography.bodySmall, modifier = Modifier.semantics { liveRegion = LiveRegionMode.Polite },
                )
            }
            if (bill == null) {
                Text(stringResource(R.string.form_split), style = MaterialTheme.typography.titleSmall)
                // Une seule ligne, qui défile : sur trois, le montant passait sous le milieu de l'écran.
                Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    SPLITS.forEach { (s, label) -> FilterChip(selected = split == s, onClick = { split = s }, label = { Text(stringResource(label)) }) }
                }
            }
            if (items != null) {
                Text(stringResource(R.string.form_items_help), style = MaterialTheme.typography.bodySmall)
                articles.forEachIndexed { i, a ->
                    fun set(n: Article) { if (i < articles.size) articles = articles.toMutableList().also { it[i] = n } }
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        OutlinedTextField(
                            value = a.label, onValueChange = { set(a.copy(label = it)) }, singleLine = true, modifier = Modifier.weight(1f), enabled = !reading,
                            label = { Text(stringResource(R.string.item_label, i + 1)) },
                            keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences),
                        )
                        OutlinedTextField(
                            value = a.amount, onValueChange = { set(a.copy(amount = it)) }, singleLine = true, modifier = Modifier.weight(0.6f), enabled = !reading,
                            label = { Text(stringResource(R.string.item_price, i + 1)) },
                            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Decimal),
                        )
                    }
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        people.forEach { m ->
                            FilterChip(
                                selected = m.id in a.takers, enabled = !reading,
                                onClick = { set(a.copy(takers = if (m.id in a.takers) a.takers - m.id else a.takers + m.id)) },
                                label = { Text(m.name) },
                            )
                        }
                        if (articles.size > 1) {
                            val remove = stringResource(R.string.item_remove, i + 1)
                            TextButton(onClick = { articles = articles.filterIndexed { j, _ -> j != i } }, enabled = !reading, modifier = Modifier.semantics { contentDescription = remove }) {
                                Text(stringResource(R.string.manage_link_remove), color = MaterialTheme.colorScheme.error)
                            }
                        }
                    }
                    HorizontalDivider()
                }
                FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    // Pendant la lecture, les articles ne se modifient pas : son résultat les remplace.
                    OutlinedButton(onClick = { articles = articles + Article(takers = people.map { it.id }) }, enabled = !reading) { Text(stringResource(R.string.item_add)) }
                    val typed = articles.any { it.label.isNotBlank() || it.amount.isNotBlank() }
                    OutlinedButton(onClick = { if (typed) ticketAsk = 1 else ticketStart(1) }, enabled = !reading) {
                        Text(stringResource(if (reading) R.string.ticket_reading else R.string.ticket_photo))
                    }
                    OutlinedButton(onClick = { if (typed) ticketAsk = 2 else ticketStart(2) }, enabled = !reading) { Text(stringResource(R.string.ticket_pick)) }
                    OutlinedButton(onClick = { if (typed) ticketAsk = 3 else ticketStart(3) }, enabled = !reading) { Text(stringResource(R.string.ticket_pdf)) }
                }
                if (ticketKept.isNotEmpty() && bill?.hasAttachment != true) {
                    Row(
                        Modifier.fillMaxWidth().toggleable(ticketKeep, role = Role.Checkbox) { ticketKeep = it },
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Checkbox(checked = ticketKeep, onCheckedChange = null)
                        Text(stringResource(R.string.ticket_keep), Modifier.padding(start = 12.dp))
                    }
                }
                val read = items.sumOf { it.cents }
                if (ticketTotal > 0 && read != ticketTotal) {
                    Text(
                        stringResource(R.string.ticket_mismatch, money(ticketTotal / 100.0, d.project.currency), money(read / 100.0, d.project.currency)),
                        color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall,
                        modifier = Modifier.semantics { liveRegion = LiveRegionMode.Polite },
                    )
                }
                // Ce que chacun devra : une dépense par personne sera enregistrée.
                val due = itemBills(Bill(0, "", "", 0.0, 0, 0, emptyList(), 0, 0), items.filter { it.cents > 0 }, people)
                Column {
                    Text(stringResource(R.string.stats_total, money(due.sumOf { it.amount }, d.project.currency)), style = MaterialTheme.typography.titleSmall)
                    due.forEach { b -> Text(stringResource(R.string.detail_field, people.first { it.id == b.owerIds[0] }.name, money(b.amount, d.project.currency))) }
                }
            } else {
                OutlinedTextField(
                    value = amountField, onValueChange = { amountField = it }, singleLine = true, modifier = Modifier.fillMaxWidth().focusRequester(amountFocus),
                    label = { Text(stringResource(R.string.form_amount)) },
                    suffix = { Text(d.project.currency) },
                    // Un calcul en cours : son résultat se lit avant d'enregistrer.
                    supportingText = parseAmount(amount)?.takeIf { amount.any { c -> c in OPERATORS } }?.let { v -> { Text("= " + money(v, d.project.currency)) } },
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Decimal),
                )
                // Le clavier des montants n'a pas ces touches.
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    listOf('+' to R.string.calc_plus, '−' to R.string.calc_minus, '×' to R.string.calc_times, '÷' to R.string.calc_divide).forEach { (op, label) ->
                        val name = stringResource(label)
                        OutlinedButton(onClick = {
                            val at = amountField.selection
                            amountField = TextFieldValue(amount.replaceRange(at.min, at.max, op.toString()), TextRange(at.min + 1))
                        }, modifier = Modifier.weight(1f).semantics { contentDescription = name }) { Text(op.toString()) }
                    }
                }
            }
            OutlinedButton(onClick = { picking = 1 }, modifier = Modifier.fillMaxWidth()) {
                Text(stringResource(R.string.form_date, showDate(LocalDate.ofEpochDay(day))))
            }
            // Un simple avis, jamais bloquant : une dépense saisie pour le même ticket par une autre personne (#64).
            if (bill == null) {
                val total = if (items == null) parseAmount(amount) else (items.sumOf { it.cents } / 100.0).takeIf { it > 0 }
                val twin = total?.let { t -> similar(d.bills, t, LocalDate.ofEpochDay(day), ZoneId.systemDefault(), d.reimbursementCategory).firstOrNull() }
                if (twin != null) {
                    val payerName = d.members.firstOrNull { it.id == twin.payerId }?.name.orEmpty()
                    Text(
                        // Trouvée par le total du ticket et non par sa part : on cite le ticket.
                        if (abs(twin.amount - total) < 0.005) stringResource(R.string.form_similar, twin.what, showDate(dateOf(twin.timestamp)), payerName, money(twin.amount, d.project.currency))
                        else stringResource(R.string.form_similar_ticket, money(twin.ticketTotal, d.project.currency), twin.what, showDate(dateOf(twin.timestamp)), payerName),
                        style = MaterialTheme.typography.bodyMedium,
                        modifier = Modifier.semantics { liveRegion = LiveRegionMode.Polite },
                    )
                }
            }
            Text(stringResource(R.string.form_payer), style = MaterialTheme.typography.titleSmall)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                people.forEach { m -> FilterChip(selected = payer == m.id, onClick = { payer = m.id }, label = { Text(m.name) }) }
            }
            if (byPerson) {
                val percent = split == Split.PERCENT
                val unit = if (percent) "%" else d.project.currency
                people.forEach { m ->
                    OutlinedTextField(
                        value = perPerson[m.id].orEmpty(), onValueChange = { perPerson = perPerson + (m.id to it) },
                        singleLine = true, modifier = Modifier.fillMaxWidth(), isError = m.id in written && written[m.id] == null,
                        label = { Text(stringResource(if (percent) R.string.form_part_percent else R.string.form_part_amount, m.name)) },
                        suffix = { Text(unit) },
                        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Decimal),
                    )
                }
                val total = parseAmount(amount)
                if (percent || total != null) {
                    Text(
                        stringResource(if (split == Split.PERSONAL) R.string.form_rest_shared else R.string.form_rest, money(splitRest(split, total ?: 0.0, parts), unit)),
                        color = if (splitValid(split, total ?: 0.0, parts)) MaterialTheme.colorScheme.onSurfaceVariant else MaterialTheme.colorScheme.error,
                        style = MaterialTheme.typography.bodyMedium, modifier = Modifier.semantics { liveRegion = LiveRegionMode.Polite },
                    )
                }
            }
            if (split == Split.PARTS || split == Split.PERSONAL) {
                Text(stringResource(if (split == Split.PARTS) R.string.form_owers else R.string.form_owers_rest), style = MaterialTheme.typography.titleSmall)
                FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    people.forEach { m ->
                        FilterChip(
                            selected = m.id in owers,
                            onClick = { owers = if (m.id in owers) owers - m.id else owers + m.id },
                            label = { Text(m.name) },
                        )
                    }
                }
            }
            val categories = d.categories.filter { it.name.isNotBlank() }
            if (categories.isNotEmpty()) {
                Text(stringResource(R.string.form_category), style = MaterialTheme.typography.titleSmall)
                FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    categories.forEach { c ->
                        FilterChip(
                            selected = shownCategory == c.id,
                            onClick = { category = if (shownCategory == c.id) 0 else c.id; categoryChosen = true },
                            label = { Text(c.name) },
                        )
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
            if (repeat in STEPPED) {
                val n = every.toLongOrNull()?.takeIf { it in 1L..1000L }
                OutlinedTextField(
                    value = every, onValueChange = { every = it.filter(Char::isDigit).take(4) }, modifier = Modifier.fillMaxWidth(), singleLine = true,
                    label = { Text(stringResource(R.string.form_every)) },
                    supportingText = { if (n != null) Text(pluralStringResource(EVERY.getValue(repeat), n.toInt(), n.toInt())) },
                    isError = n == null, keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                )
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
            if (bill != null && bill.id != 0L && !d.project.deletionDisabled) {
                TextButton(onClick = onTrash) { Text(stringResource(R.string.form_trash), color = MaterialTheme.colorScheme.error) }
                Text(stringResource(R.string.form_trash_help), style = MaterialTheme.typography.bodySmall)
            }
            // Une dépense déjà connue du serveur, vers un autre projet du compte : par le réseau, comme sur le site.
            if (bill != null && bill.id > 0 && targets.isNotEmpty() && !d.project.deletionDisabled && d.project.accessLevel >= 2) {
                TextButton(onClick = { moving = true }) { Text(stringResource(R.string.move_bill)) }
            }
        }
    }
}

/** Une ligne à choix unique, dans un dialogue. */
@Composable
internal fun RadioRow(text: String, selected: Boolean, onClick: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().selectable(selected, role = Role.RadioButton, onClick = onClick).padding(vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        RadioButton(selected = selected, onClick = null)
        Text(text, Modifier.padding(start = 12.dp))
    }
}

/** Le calendrier. onPick : le jour validé, en jours depuis 1970 ; onClear : propose « Effacer ». */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun DayPicker(shown: LocalDate, onClose: () -> Unit, onPick: (Long) -> Unit, onClear: (() -> Unit)? = null) {
    val state = rememberDatePickerState(initialSelectedDateMillis = shown.atStartOfDay(ZoneOffset.UTC).toInstant().toEpochMilli())
    DatePickerDialog(
        onDismissRequest = onClose,
        confirmButton = {
            TextButton(onClick = {
                state.selectedDateMillis?.let { onPick(it / 86_400_000) }
                onClose()
            }) { Text(stringResource(R.string.ok)) }
        },
        dismissButton = {
            Row {
                if (onClear != null) TextButton(onClick = { onClear(); onClose() }) { Text(stringResource(R.string.dates_clear)) }
                TextButton(onClick = onClose) { Text(stringResource(R.string.cancel)) }
            }
        },
    ) { DatePicker(state) }
}

/** Un bouton « Du » ou « Au » : il ouvre le sélecteur de date, où « Effacer » retire la borne. Date « 2026-08-01 », vide : sans borne. */
@Composable
internal fun DateBound(label: Int, value: String, onPick: (String) -> Unit) {
    var open by rememberSaveable { mutableStateOf(false) }
    val day = dayOrNull(value)
    OutlinedButton(onClick = { open = true }) { Text(stringResource(label, day?.let(::showDate) ?: stringResource(R.string.dates_none))) }
    if (open) {
        DayPicker(
            day ?: LocalDate.now(),
            onClose = { open = false },
            onPick = { onPick(LocalDate.ofEpochDay(it).toString()) },
            onClear = if (day != null) ({ onPick("") }) else null,
        )
    }
}

/** Une dépense tapée ou dictée d'un trait : lue sur le téléphone, le formulaire se remplit, rien n'est enregistré. */
@Composable
private fun PhraseField(read: (String) -> PhraseRead, onRead: (PhraseRead) -> Unit) {
    var text by rememberSaveable { mutableStateOf("") }
    var said by rememberSaveable { mutableIntStateOf(0) } // ce qu'a donné la dernière lecture
    fun fill() {
        if (text.isBlank()) return
        val p = read(text)
        said = if (p.amount == null) R.string.phrase_no_amount else R.string.phrase_done
        onRead(p)
    }
    Column {
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
            OutlinedTextField(
                value = text, onValueChange = { text = it.take(300) }, singleLine = true, modifier = Modifier.weight(1f),
                label = { Text(stringResource(R.string.phrase_label)) },
                placeholder = { Text(stringResource(R.string.phrase_example)) },
                keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences, imeAction = ImeAction.Done),
                keyboardActions = KeyboardActions(onDone = { fill() }),
            )
            OutlinedButton(onClick = { fill() }, enabled = text.isNotBlank()) { Text(stringResource(R.string.phrase_fill)) }
        }
        if (said != 0) {
            Text(
                stringResource(said), Modifier.padding(top = 4.dp).semantics { liveRegion = LiveRegionMode.Polite },
                color = MaterialTheme.colorScheme.onSurfaceVariant, style = MaterialTheme.typography.bodySmall,
            )
        }
    }
}

/** L'historique d'une dépense, lu au serveur quand on le demande : il n'est pas dans la copie du téléphone. */
@Composable
private fun HistoryOf(id: Long, load: suspend (Long) -> History?) {
    var open by rememberSaveable(id) { mutableStateOf(false) }
    if (!open) {
        TextButton(onClick = { open = true }) { Text(stringResource(R.string.history_show)) }
        return
    }
    var loading by remember(id) { mutableStateOf(true) }
    var history by remember(id) { mutableStateOf<History?>(null) }
    LaunchedEffect(id) { history = load(id); loading = false }
    Text(stringResource(R.string.history_title), Modifier.padding(top = 12.dp), style = MaterialTheme.typography.titleMedium)
    val h = history
    when {
        loading -> Loading()
        h == null -> Text(stringResource(R.string.history_failed))
        else -> {
            h.rows.forEach { e ->
                Column(Modifier.padding(vertical = 4.dp)) {
                    Text("${e.actor} ${e.did}")
                    if (e.what.isNotEmpty()) Text(e.what, style = MaterialTheme.typography.bodySmall)
                    Text(showMoment(e.timestamp), style = MaterialTheme.typography.bodySmall)
                }
            }
            if (!h.complete) Text(stringResource(R.string.history_partial), style = MaterialTheme.typography.bodySmall)
        }
    }
}

internal fun showMoment(ts: Long): String =
    java.time.Instant.ofEpochSecond(ts).atZone(java.time.ZoneId.systemDefault()).format(DateTimeFormatter.ofLocalizedDateTime(FormatStyle.MEDIUM, FormatStyle.SHORT))
