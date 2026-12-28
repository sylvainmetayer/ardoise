package dev.sylvain.ardoise

import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.ListItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.onClick
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import java.time.LocalDate
import kotlin.math.abs
import java.time.YearMonth
import java.time.ZoneId
import java.util.Locale

// Les onglets « Stats » et « Projet ». Les totaux se calculent sur la copie du téléphone ; gérer le projet
// (personnes, liens d'invité, plafonds) passe par le réseau, sans file d'attente.

/** Un nombre sans zéros inutiles, dans la langue du téléphone : 2, 1,5. */
internal fun plain(v: Double): String = String.format(Locale.getDefault(), "%.2f", v).trimEnd('0').trimEnd(',', '.')

/** Le mois en toutes lettres, dans la langue du téléphone : décembre 2026. */
fun monthName(m: YearMonth): String = m.format(java.time.format.DateTimeFormatter.ofPattern("LLLL yyyy", Locale.getDefault()))

@Composable
internal fun Heading(text: Int) =
    Text(stringResource(text), Modifier.padding(start = 16.dp, end = 16.dp, top = 20.dp, bottom = 4.dp).semantics { heading() }, style = MaterialTheme.typography.titleMedium)

/** Une barre fine sur toute la largeur, de 0 à 1. Décorative : le montant est déjà lu dans le texte. */
@Composable
private fun Bar(part: Double, color: Color, modifier: Modifier = Modifier) =
    Box(modifier.padding(top = 4.dp).fillMaxWidth().height(6.dp).clip(CircleShape).background(MaterialTheme.colorScheme.surfaceVariant)) {
        Box(Modifier.fillMaxWidth(part.toFloat().coerceIn(0f, 1f)).fillMaxHeight().background(color))
    }

/** Le total de la période et les 12 derniers mois, sur l'ardoise. Toucher un mois ouvre ses chiffres. */
@Composable
private fun StatsBoard(title: String, total: String, evol: List<Pair<YearMonth, Double>>, on: (YearMonth) -> Boolean, cur: String, pick: (YearMonth) -> Unit) = OnBoard {
    val top = evol.maxOf { it.second }
    val partial = evol.any { !on(it.first) }
    Surface(Modifier.padding(horizontal = 16.dp, vertical = 8.dp).fillMaxWidth(), color = Board.background, contentColor = Board.Ink, shape = MaterialTheme.shapes.medium) {
        Column(Modifier.padding(16.dp)) {
            Text(title, Modifier.semantics { heading() }, style = MaterialTheme.typography.titleMedium)
            Text(stringResource(R.string.stats_help), color = Board.Muted, style = MaterialTheme.typography.bodySmall)
            Text(total, Modifier.padding(vertical = 4.dp), fontFamily = Chalk, style = MaterialTheme.typography.headlineMedium)
            // Rien à dessiner tant qu'aucun des douze mois n'a de dépense.
            if (top > 0) Row(Modifier.fillMaxWidth().padding(top = 8.dp)) {
                evol.forEach { (month, spent) ->
                    val chosen = partial && on(month)
                    val label = stringResource(R.string.detail_field, monthName(month), money(spent, cur))
                    Column(
                        Modifier.weight(1f).clip(MaterialTheme.shapes.extraSmall)
                            .clickable(role = Role.Button) { pick(month) }
                            .clearAndSetSemantics { contentDescription = label; selected = chosen; role = Role.Button; onClick { pick(month); true } },
                        horizontalAlignment = Alignment.CenterHorizontally,
                    ) {
                        Box(Modifier.height(112.dp).fillMaxWidth().padding(horizontal = 3.dp), contentAlignment = Alignment.BottomCenter) {
                            Box(
                                Modifier.fillMaxWidth().fillMaxHeight(if (spent > 0) (spent / top).toFloat().coerceIn(0.02f, 1f) else 0f)
                                    .background(if (chosen) Board.Chalk else if (partial) Board.Muted else Board.Ink),
                            )
                        }
                        HorizontalDivider(color = Board.Muted)
                        Text(
                            monthName(month).take(1).uppercase(), color = if (chosen) Board.Ink else Board.Muted,
                            fontWeight = if (chosen) FontWeight.Bold else null, style = MaterialTheme.typography.labelMedium, modifier = Modifier.padding(vertical = 4.dp),
                        )
                    }
                }
            }
        }
    }
}

/** Le total et les mois, puis une seule vue à la fois : les catégories (avec les plafonds du mois quand le serveur les a donnés) ou les personnes. */
@OptIn(ExperimentalLayoutApi::class, ExperimentalMaterial3Api::class)
@Composable
fun StatsTab(d: ProjectData, budgets: Map<Long, Double>?, onOpen: (Opening) -> Unit) {
    var period by rememberSaveable { mutableIntStateOf(0) } // 0 ce mois-ci, 1 cette année, 2 tout, 3 le mois touché, 4 dates libres sFrom et sTo
    var touched by rememberSaveable { mutableStateOf("") } // « 2026-08 »
    var sFrom by rememberSaveable { mutableStateOf("") } // « 2026-08-01 » ; le site veut les deux dates, dans l'ordre
    var sTo by rememberSaveable { mutableStateOf("") }
    var dating by rememberSaveable { mutableStateOf(false) }
    var dFrom by rememberSaveable { mutableStateOf("") } // le brouillon du dialogue
    var dTo by rememberSaveable { mutableStateOf("") }
    var view by rememberSaveable { mutableIntStateOf(0) } // 0 catégories, 1 personnes, 2 dépenses et moyens de paiement
    var only by rememberSaveable { mutableStateOf<Long?>(null) } // une seule catégorie, 0 : sans ; nul : toutes
    var choosing by rememberSaveable { mutableStateOf(false) }
    val categories = d.categories.associate { it.id to it.name }
    val choices = remember(d.bills, d.categories, d.reimbursementCategory) { usedCategories(d.bills, d.categories, d.reimbursementCategory) }
    val one = only?.takeIf { it in choices } // sa dernière dépense a pu partir : toutes
    val bills = remember(d.bills, one) { if (one == null) d.bills else d.bills.filter { it.categoryId == one } }
    val zone = ZoneId.systemDefault()
    val today = LocalDate.now()
    val thisMonth = YearMonth.from(today)
    val month = if (period == 3) YearMonth.parse(touched) else thisMonth
    val free = freeRange(sFrom, sTo, zone)
    val from = when (period) {
        4 -> free.first
        1 -> soFar(today, true).first.atStartOfDay(zone).toEpochSecond()
        2 -> 0L
        else -> month.atDay(1).atStartOfDay(zone).toEpochSecond()
    }
    // « Ce mois-ci » et « Cette année » s'arrêtent à aujourd'hui ; un mois touché va jusqu'à sa fin, comme sa colonne.
    val to = when (period) {
        4 -> free.second
        0, 1 -> soFar(today, period == 1).second.atStartOfDay(zone).toEpochSecond()
        2 -> Long.MAX_VALUE
        else -> month.plusMonths(1).atDay(1).atStartOfDay(zone).toEpochSecond()
    }
    val s = remember(bills, from, to, d.reimbursementCategory) { stats(bills, from, to, d.reimbursementCategory) }
    val evol = remember(bills, d.reimbursementCategory, today) { evolution(bills, today, zone, d.reimbursementCategory) }
    val shares = remember(s, d.members) { s.shares(d.members) }
    // Comme le site, seulement pour une année : la même période un an plus tôt.
    val prev = remember(bills, today, period, d.reimbursementCategory) { if (period == 1) sameLastYear(bills, today, zone, d.reimbursementCategory) else null }
    val prevShares = remember(prev, d.members) { prev?.shares(d.members) }
    val modes = d.paymentModes.associate { it.id to it.name }
    // Ce qui tombera encore ce mois-ci ; les répétitions d'un projet archivé sont arrêtées.
    val current = period == 0 || period == 3 && month == thisMonth
    val coming = remember(bills, today, current, d.project.archived) { if (current && !d.project.archived) upcoming(bills, today, zone) else emptyMap() }
    // Comme le site, un plafond compte tout le mois civil, dépenses datées de la suite comprises.
    val wholeMonth = remember(bills, thisMonth, d.reimbursementCategory) {
        stats(bills, thisMonth.atDay(1).atStartOfDay(zone).toEpochSecond(), thisMonth.plusMonths(1).atDay(1).atStartOfDay(zone).toEpochSecond(), d.reimbursementCategory).byCategory
    }
    // Une catégorie plafonnée sans dépense à ce jour se montre si le mois en porte plus tard, ou si quelque chose y est à venir.
    val expected = if (!current) emptyList() else budgets.orEmpty().keys
        .filter { it !in s.byCategory && ((wholeMonth[it] ?: 0.0) >= 0.005 || (coming[it] ?: 0.0) >= 0.005) }.map { it to 0.0 }
    val rows = s.byCategory.entries.sortedByDescending { it.value }.map { it.key to it.value } + expected
    val cur = d.project.currency
    val usual = remember(d.bills, one, month, period, d.reimbursementCategory) {
        // Sur tout le projet, même pour une seule catégorie : sa moyenne est alors celle de sa ligne parmi les autres.
        val u = if (period == 0 || period == 3) usualMonth(d.bills, month, zone, d.reimbursementCategory) else null
        if (one == null) u else u?.copy(total = u.byCategory[one] ?: 0.0)
    }
    val periods = listOf(R.string.stats_month, R.string.stats_year, R.string.stats_all)
    @Composable
    fun categoryName(id: Long) = categories[id]?.ifBlank { null } ?: stringResource(R.string.stats_no_category)
    if (choosing) AlertDialog(
        onDismissRequest = { choosing = false },
        title = { Text(stringResource(R.string.form_category)) },
        text = {
            LazyColumn {
                items(listOf<Long?>(null) + choices) { id ->
                    Row(
                        Modifier.fillMaxWidth().selectable(selected = one == id, role = Role.RadioButton) { only = id; choosing = false }.padding(vertical = 12.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        RadioButton(selected = one == id, onClick = null)
                        Text(if (id == null) stringResource(R.string.stats_all_categories) else categoryName(id), Modifier.padding(start = 12.dp))
                    }
                }
            }
        },
        confirmButton = { TextButton(onClick = { choosing = false }) { Text(stringResource(R.string.cancel)) } },
    )
    if (dating) {
        val valid = dFrom.isNotEmpty() && dTo.isNotEmpty() && dFrom <= dTo // des dates « 2026-08-01 » se comparent comme du texte
        AlertDialog(
            onDismissRequest = { dating = false },
            title = { Text(stringResource(R.string.dates_free)) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    DateBound(R.string.dates_from, dFrom) { dFrom = it }
                    DateBound(R.string.dates_to, dTo) { dTo = it }
                    Text(stringResource(R.string.dates_both), style = MaterialTheme.typography.bodySmall)
                }
            },
            confirmButton = { TextButton(enabled = valid, onClick = { sFrom = dFrom; sTo = dTo; period = 4; dating = false }) { Text(stringResource(R.string.ok)) } },
            dismissButton = { TextButton(onClick = { dating = false }) { Text(stringResource(R.string.cancel)) } },
        )
    }
    LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 96.dp)) {
        item(key = "top") {
            FlowRow(Modifier.padding(horizontal = 16.dp, vertical = 8.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                periods.forEachIndexed { i, label ->
                    FilterChip(selected = period == i, onClick = { period = i }, label = { Text(stringResource(label)) })
                }
                FilterChip(selected = period == 4, onClick = { dFrom = sFrom; dTo = sTo; dating = true }, label = { Text(stringResource(R.string.dates_free)) })
                if (choices.size > 1) FilterChip(selected = one != null, onClick = { choosing = true }, label = { Text(if (one == null) stringResource(R.string.stats_one_category) else categoryName(one)) })
            }
            StatsBoard(
                when (period) {
                    3 -> monthName(month).replaceFirstChar { it.uppercase() }
                    4 -> stringResource(R.string.dates_range, showDate(LocalDate.parse(sFrom)), showDate(LocalDate.parse(sTo)))
                    else -> stringResource(periods[period])
                }, money(s.total, cur), evol,
                on = { period == 2 || (period == 1 && it.year == today.year) || it == month && period != 1 && period != 4 }, cur = cur,
            ) { touched = it.toString(); period = 3 } // le mois entier, comme la colonne et comme le site
            if (usual != null) Text(stringResource(R.string.stats_usual_total, money(usual.total, cur)), Modifier.padding(horizontal = 16.dp), style = MaterialTheme.typography.bodySmall)
            if (prev != null) {
                val pct = change(s.total, prev.total)
                val note = when {
                    pct == null || pct == 0 -> ""
                    pct > 0 -> " (" + stringResource(R.string.stats_more, pct) + ")"
                    else -> " (" + stringResource(R.string.stats_less, -pct) + ")"
                }
                Text(stringResource(R.string.stats_last_year, today.year - 1, money(prev.total, cur)) + note, Modifier.padding(horizontal = 16.dp), style = MaterialTheme.typography.bodySmall)
            }
            // Des pastilles, qui passent à la ligne : des boutons accolés coupaient les mots en grand texte.
            FlowRow(Modifier.padding(horizontal = 16.dp, vertical = 8.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                listOf(R.string.stats_categories, R.string.stats_people, R.string.stats_expenses).forEachIndexed { i, label ->
                    FilterChip(selected = view == i, onClick = { view = i }, label = { Text(stringResource(label)) })
                }
            }
        }
        if (if (view != 0) s.bills.isEmpty() else rows.isEmpty()) item(key = "none") { Text(stringResource(R.string.stats_none), Modifier.padding(16.dp)) }
        else if (view == 2) {
            item(key = "big") { Heading(R.string.stats_biggest) }
            items(biggest(s.bills), key = { "b" + it.id }) { b ->
                Row(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
                    Column(Modifier.weight(1f)) {
                        Text(b.what)
                        Text(showDate(java.time.Instant.ofEpochSecond(b.timestamp).atZone(zone).toLocalDate()), style = MaterialTheme.typography.bodySmall)
                    }
                    Text(money(b.amount, cur))
                }
                HorizontalDivider()
            }
            item(key = "modes") { Heading(R.string.stats_by_mode) }
            items(byMode(s.bills, d.paymentModes), key = { "o" + it.first }) { (id, spent) ->
                Column(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
                    Row {
                        Text(modes[id] ?: stringResource(R.string.stats_no_mode), Modifier.weight(1f))
                        Text(money(spent, cur))
                    }
                    Bar(if (s.total > 0) spent / s.total else 0.0, MaterialTheme.colorScheme.outline)
                }
            }
        } else if (view == 1) {
            val top = d.members.maxOfOrNull { maxOf(s.byPayer[it.id] ?: 0.0, shares[it.id] ?: 0.0) } ?: 0.0
            items(d.members.filter { abs(s.byPayer[it.id] ?: 0.0) >= 0.005 || abs(shares[it.id] ?: 0.0) >= 0.005 }, key = { "p" + it.id }) { m ->
                Column(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
                    Text(m.name, style = MaterialTheme.typography.titleMedium)
                    listOf(R.string.stats_paid to s.byPayer[m.id], R.string.stats_share to shares[m.id]).forEachIndexed { i, (label, v) ->
                        Row(Modifier.padding(top = 4.dp)) {
                            Text(stringResource(label), Modifier.weight(1f))
                            Text(money(v ?: 0.0, cur))
                        }
                        Bar(if (top > 0) (v ?: 0.0) / top else 0.0, if (i == 0) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.outline)
                    }
                    if (prev != null) Text(
                        stringResource(R.string.stats_person_last_year, today.year - 1, money(prev.byPayer[m.id] ?: 0.0, cur), money(prevShares?.get(m.id) ?: 0.0, cur)),
                        style = MaterialTheme.typography.bodySmall,
                    )
                }
                HorizontalDivider()
            }
        } else items(rows, key = { "c" + it.first }) { (id, spent) ->
            // Le plafond est mensuel : il ne se compare qu'au mois en cours.
            val cap = budgets?.get(id)?.takeIf { current }
            val used = wholeMonth[id] ?: 0.0
            // Même catégorie, même période : la liste des dépenses qui font ce montant. 4 : le mois touché, 5 : les dates libres.
            val open = Opening(id, when (period) { 0 -> 1; 1 -> 3; 2 -> 0; 3 -> 4; else -> 5 }, if (period == 3) touched else "", if (period == 4) sFrom else "", if (period == 4) sTo else "")
            Column(Modifier.clickable(onClickLabel = stringResource(R.string.stats_open_bills)) { onOpen(open) }.padding(horizontal = 16.dp, vertical = 8.dp)) {
                // Le montant passe sous le nom quand les deux ne tiennent pas.
                FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                    Text(categoryName(id))
                    Text(if (cap == null) money(spent, cur) else stringResource(R.string.stats_of_cap, money(used, cur), money(cap, cur)))
                }
                if (cap != null) Bar(budgetPart(used, cap), if (overCap(used, cap)) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.primary)
                else Bar(if (s.total > 0) spent / s.total else 0.0, MaterialTheme.colorScheme.outline) // plus pâle : une part du total, pas un plafond
                val often = usual?.byCategory?.get(id) ?: 0.0
                if (prev != null) Text(stringResource(R.string.stats_cat_last_year, money(prev.byCategory[id] ?: 0.0, cur), today.year - 1), style = MaterialTheme.typography.bodySmall)
                if (often >= 0.005) Text(stringResource(R.string.stats_usual, money(often, cur)), style = MaterialTheme.typography.bodySmall)
                val next = if (cap == null) 0.0 else coming[id] ?: 0.0
                if (cap != null && next >= 0.005) Text(
                    if (!overCap(used, cap) && overCap(used + next, cap)) stringResource(R.string.stats_coming_over, money(next, cur), money(used + next - cap, cur))
                    else stringResource(R.string.stats_coming, money(next, cur)),
                    style = MaterialTheme.typography.bodySmall,
                )
            }
        }
    }
}

/** Les catégories et les moyens de paiement du projet. Par le réseau, comme le reste de l'onglet Projet. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun LabelsScreen(vm: ProjectViewModel, d: ProjectData, ui: ProjectUi, onBack: () -> Unit) {
    val canEdit = d.project.accessLevel >= 3 && !d.project.archived && !ui.managing
    var editing by remember { mutableStateOf<Pair<LabelKind, Label>?>(null) } // id 0 : une nouvelle ligne
    var removing by remember { mutableStateOf<Pair<LabelKind, Label>?>(null) } // à confirmer
    DisposableEffect(vm) { onDispose { vm.manageLeft() } }
    editing?.let { (kind, l) ->
        var name by remember(l) { mutableStateOf(l.name) }
        var icon by remember(l) { mutableStateOf(l.icon) }
        AlertDialog(
            onDismissRequest = { editing = null },
            title = { Text(stringResource(if (l.id != 0L) R.string.labels_edit else if (kind == LabelKind.CATEGORY) R.string.labels_new_category else R.string.labels_new_mode)) },
            text = {
                Column {
                    OutlinedTextField(name, { name = it }, label = { Text(stringResource(R.string.manage_name)) }, singleLine = true)
                    OutlinedTextField(
                        icon, { if (it.codePointCount(0, it.length) <= 8) icon = it }, // la limite du serveur, en caractères
                        label = { Text(stringResource(R.string.labels_icon)) }, supportingText = { Text(stringResource(R.string.labels_icon_help)) },
                        singleLine = true, modifier = Modifier.padding(top = 8.dp),
                    )
                    if (l.id != 0L) TextButton(onClick = { editing = null; removing = kind to l }) { Text(stringResource(R.string.labels_remove), color = MaterialTheme.colorScheme.error) }
                }
            },
            confirmButton = {
                TextButton(enabled = canEdit && name.isNotBlank(), onClick = {
                    editing = null
                    if (name.trim() != l.name || icon.trim() != l.icon) vm.saveLabel(kind, l.id, name.trim(), icon.trim().takeIf { it != l.icon })
                }) { Text(stringResource(R.string.save)) }
            },
            dismissButton = { TextButton(onClick = { editing = null }) { Text(stringResource(R.string.cancel)) } },
        )
    }
    removing?.let { (kind, l) ->
        // La corbeille perd la ligne aussi, mais n'est pas comptée.
        val n = d.bills.count { (if (kind == LabelKind.CATEGORY) it.categoryId else it.paymentModeId) == l.id }
        AlertDialog(
            onDismissRequest = { removing = null },
            title = { Text(stringResource(R.string.labels_remove_title, l.name)) },
            text = {
                Text(
                    (if (n == 0) stringResource(R.string.labels_remove_unused) else pluralStringResource(if (kind == LabelKind.CATEGORY) R.plurals.labels_remove_category else R.plurals.labels_remove_mode, n, n)) +
                        " " + stringResource(R.string.labels_remove_final),
                )
            },
            confirmButton = { TextButton(enabled = canEdit, onClick = { removing = null; vm.deleteLabel(kind, l.id) }) { Text(stringResource(R.string.labels_remove)) } },
            dismissButton = { TextButton(onClick = { removing = null }) { Text(stringResource(R.string.cancel)) } },
        )
    }
    Scaffold(topBar = {
        BoardBar(stringResource(R.string.labels_bar), navigation = { TextButton(onClick = onBack) { Text(stringResource(R.string.back)) } })
    }) { padding ->
        LazyColumn(Modifier.padding(padding).fillMaxSize(), contentPadding = PaddingValues(bottom = 24.dp)) {
            if (ui.managing) item { Loading() }
            if (ui.manageError != 0) item { Column(Modifier.padding(16.dp)) { ErrorLine(ui.manageError) } }
            listOf(LabelKind.CATEGORY to d.categories, LabelKind.MODE to d.paymentModes).forEach { (kind, labels) ->
                item { Heading(if (kind == LabelKind.CATEGORY) R.string.stats_categories else R.string.labels_modes) }
                items(labels.filter { it.name.isNotBlank() }, key = { kind.path + it.id }) { l ->
                    ListItem(
                        headlineContent = { Text(if (l.icon.isEmpty()) l.name else l.icon + " " + l.name) },
                        modifier = if (canEdit) Modifier.clickable(onClickLabel = stringResource(R.string.labels_edit)) { editing = kind to l } else Modifier,
                    )
                    HorizontalDivider()
                }
                item {
                    TextButton(enabled = canEdit, onClick = { editing = kind to Label(0, "") }, modifier = Modifier.padding(horizontal = 4.dp)) {
                        Text(stringResource(if (kind == LabelKind.CATEGORY) R.string.labels_new_category else R.string.labels_new_mode))
                    }
                }
            }
        }
    }
}

internal val EVERY = mapOf("d" to R.plurals.repeat_every_d, "w" to R.plurals.repeat_every_w, "m" to R.plurals.repeat_every_m, "y" to R.plurals.repeat_every_y)

/** Le rythme, avec le pas quand il dépasse 1 : « Tous les 3 mois ». */
@Composable
internal fun repeatLabel(b: Bill): String =
    EVERY[b.repeat]?.takeIf { b.repeatFreq > 1 }?.let { pluralStringResource(it, b.repeatFreq.toInt(), b.repeatFreq) } ?: stringResource(REPEATS[b.repeat] ?: R.string.repeat_n)

/** onSave : la dépense changée, et telle que l'écran la montrait. Les dépenses répétées du projet, leur prochaine date et le total estimé par mois, sur la copie du téléphone. Toucher une ligne ouvre la dépense pour qui peut la modifier. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun RepeatsScreen(d: ProjectData, canWrite: Boolean, busy: Boolean, onBack: () -> Unit, onSave: (Bill, Bill) -> Unit, onOpen: (Long) -> Unit) {
    var ending by remember { mutableStateOf<Bill?>(null) } // la répétition à arrêter, à confirmer
    ending?.let { b ->
        AlertDialog(
            onDismissRequest = { ending = null },
            title = { Text(stringResource(R.string.repeats_stop_title)) },
            text = { Text(stringResource(R.string.repeats_stop_text, b.what)) },
            confirmButton = { TextButton(onClick = { ending = null; onSave(b.copy(repeat = "n", repeatUntil = null, repeatSkip = ""), b) }) { Text(stringResource(R.string.repeats_stop)) } },
            dismissButton = { TextButton(onClick = { ending = null }) { Text(stringResource(R.string.cancel)) } },
        )
    }
    val rows = remember(d.bills) { repeats(d.bills, ZoneId.systemDefault()) }
    val names = d.members.associate { it.id to it.name }
    val cur = d.project.currency
    val stopped = d.project.archived // arrêtée, une répétition n'a plus de prochaine date ni de coût à venir
    Scaffold(topBar = {
        BoardBar(stringResource(R.string.repeats_title), navigation = { TextButton(onClick = onBack) { Text(stringResource(R.string.back)) } })
    }) { padding ->
        LazyColumn(Modifier.padding(padding).fillMaxSize(), contentPadding = PaddingValues(bottom = 24.dp)) {
            if (busy) item { Loading() }
            if (rows.isEmpty()) item {
                Column(Modifier.padding(16.dp)) {
                    Text(stringResource(R.string.repeats_none), Modifier.semantics { heading() }, style = MaterialTheme.typography.titleMedium)
                    Text(stringResource(R.string.repeats_none_help), Modifier.padding(top = 4.dp))
                }
            } else {
                item {
                    OnBoard {
                        Surface(Modifier.padding(horizontal = 16.dp, vertical = 8.dp).fillMaxWidth(), color = Board.background, contentColor = Board.Ink, shape = MaterialTheme.shapes.medium) {
                            Column(Modifier.padding(16.dp)) {
                                if (stopped) Text(stringResource(R.string.repeats_stopped))
                                else {
                                    Text(stringResource(R.string.repeats_total), Modifier.semantics { heading() }, style = MaterialTheme.typography.titleMedium)
                                    Text(money(monthlyTotal(rows, d.reimbursementCategory), cur), Modifier.padding(vertical = 4.dp), fontFamily = Chalk, style = MaterialTheme.typography.headlineMedium)
                                    Text(stringResource(R.string.repeats_help), color = Board.Muted, style = MaterialTheme.typography.bodySmall)
                                }
                            }
                        }
                    }
                }
                items(rows, key = { it.bill.id }) { r ->
                    val b = r.bill
                    ListItem(
                        headlineContent = { Text(b.what) },
                        supportingContent = {
                            Column {
                                Text(stringResource(R.string.repeats_who, names[b.payerId] ?: "?", repeatLabel(b)))
                                if (!stopped) Text(stringResource(R.string.detail_field, stringResource(R.string.repeats_next), showDate(r.next)))
                                r.until?.let { Text(stringResource(R.string.form_until, showDate(it))) }
                                runCatching { LocalDate.parse(b.repeatSkip) }.getOrNull()?.let { Text(stringResource(R.string.detail_field, stringResource(R.string.repeats_skipped), showDate(it))) }
                            }
                        },
                        trailingContent = { Text(money(b.amount, cur)) },
                        modifier = if (canWrite) Modifier.clickable(onClickLabel = stringResource(R.string.detail_edit)) { onOpen(b.id) } else Modifier,
                    )
                    // Une dépense pas encore envoyée n'a rien à sauter au serveur.
                    if (canWrite && !stopped && b.id > 0) FlowRow(Modifier.padding(horizontal = 4.dp)) {
                        TextButton(onClick = { onSave(b.copy(repeatSkip = r.next.toString()), b) }) { Text(stringResource(R.string.repeats_skip)) }
                        if (b.repeatSkip.isNotEmpty()) TextButton(onClick = { onSave(b.copy(repeatSkip = ""), b) }) { Text(stringResource(R.string.repeats_unskip)) }
                        TextButton(onClick = { ending = b }) { Text(stringResource(R.string.repeats_stop)) }
                    }
                    HorizontalDivider()
                }
            }
        }
    }
}

/** Les 200 dernières actions du projet, comme la page « Journal » du site. Par le réseau. */
@Composable
fun JournalScreen(vm: ProjectViewModel, onBack: () -> Unit) {
    var journal by remember { mutableStateOf<Journal?>(null) }
    LaunchedEffect(vm) { journal = vm.journal() }
    Scaffold(topBar = {
        BoardBar(stringResource(R.string.journal_title), navigation = { TextButton(onClick = onBack) { Text(stringResource(R.string.back)) } })
    }) { padding ->
        LazyColumn(Modifier.padding(padding).fillMaxSize(), contentPadding = PaddingValues(bottom = 24.dp)) {
            val read = journal
            if (read == null) item { Loading() }
            else if (read.rows == null) item { Column(Modifier.padding(16.dp)) { ErrorLine(read.error) } }
            else if (read.rows.isEmpty()) item { Text(stringResource(R.string.journal_none), Modifier.padding(16.dp)) }
            else {
                items(read.rows) { e ->
                    ListItem(
                        headlineContent = { Text("${e.actor} ${e.did} ${e.what}") },
                        supportingContent = { Text(showMoment(e.timestamp)) },
                    )
                    HorizontalDivider()
                }
                item { Text(stringResource(R.string.journal_last), Modifier.padding(16.dp), style = MaterialTheme.typography.bodySmall) }
            }
        }
    }
}
