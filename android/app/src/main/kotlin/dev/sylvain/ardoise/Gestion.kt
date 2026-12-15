package dev.sylvain.ardoise

import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.ListItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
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
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import java.time.LocalDate
import java.time.ZoneId
import java.util.Locale

// Les onglets « Stats » et « Projet ». Les totaux se calculent sur la copie du téléphone ; gérer le projet
// (personnes, liens d'invité, plafonds) passe par le réseau, sans file d'attente.

/** Un nombre sans zéros inutiles, dans la langue du téléphone : 2, 1,5. */
private fun plain(v: Double): String = String.format(Locale.getDefault(), "%.2f", v).trimEnd('0').trimEnd(',', '.')

/** Le mois en toutes lettres, dans la langue du téléphone : décembre 2026. */
private fun monthName(m: java.time.YearMonth): String = m.format(java.time.format.DateTimeFormatter.ofPattern("LLLL yyyy", Locale.getDefault()))

@Composable
private fun Heading(text: Int) =
    Text(stringResource(text), Modifier.padding(start = 16.dp, end = 16.dp, top = 20.dp, bottom = 4.dp).semantics { heading() }, style = MaterialTheme.typography.titleMedium)

/** Les totaux d'une période, par catégorie et par payeur ; les plafonds du mois quand le serveur les a donnés. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun StatsTab(d: ProjectData, budgets: Map<Long, Double>?) {
    var period by rememberSaveable { mutableIntStateOf(0) } // 0 ce mois-ci, 1 cette année, 2 tout
    val zone = ZoneId.systemDefault()
    val today = LocalDate.now()
    val from = when (period) {
        0 -> today.withDayOfMonth(1).atStartOfDay(zone).toEpochSecond()
        1 -> today.withDayOfYear(1).atStartOfDay(zone).toEpochSecond()
        else -> 0L
    }
    val s = remember(d.bills, from, d.reimbursementCategory) { stats(d.bills, from, Long.MAX_VALUE, d.reimbursementCategory) }
    val evol = remember(d.bills, d.reimbursementCategory, today) { evolution(d.bills, today, zone, d.reimbursementCategory) }
    val top = evol.maxOf { it.second }
    val categories = d.categories.associate { it.id to it.name }
    val names = d.members.associate { it.id to it.name }
    val cur = d.project.currency
    LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 96.dp)) {
        item {
            FlowRow(Modifier.padding(horizontal = 16.dp, vertical = 8.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                listOf(R.string.stats_month, R.string.stats_year, R.string.stats_all).forEachIndexed { i, label ->
                    FilterChip(selected = period == i, onClick = { period = i }, label = { Text(stringResource(label)) })
                }
            }
            Text(stringResource(R.string.stats_total, money(s.total, cur)), Modifier.padding(horizontal = 16.dp), style = MaterialTheme.typography.titleLarge)
            Text(stringResource(R.string.stats_help), Modifier.padding(horizontal = 16.dp), style = MaterialTheme.typography.bodySmall)
        }
        item { Heading(R.string.stats_by_category) }
        if (s.byCategory.isEmpty()) item { Text(stringResource(R.string.stats_none), Modifier.padding(horizontal = 16.dp)) }
        items(s.byCategory.entries.sortedByDescending { it.value }, key = { "c" + it.key }) { (id, spent) ->
            // Le plafond est mensuel : il ne se compare qu'au mois en cours.
            val cap = budgets?.get(id)?.takeIf { period == 0 && it > 0 }
            Column(Modifier.padding(horizontal = 16.dp, vertical = 6.dp)) {
                Row {
                    Text(categories[id]?.ifBlank { null } ?: stringResource(R.string.stats_no_category), Modifier.weight(1f))
                    Text(if (cap == null) money(spent, cur) else stringResource(R.string.stats_of_cap, money(spent, cur), money(cap, cur)))
                }
                if (cap != null) {
                    LinearProgressIndicator(
                        progress = { (spent / cap).toFloat().coerceIn(0f, 1f) },
                        modifier = Modifier.fillMaxWidth().padding(top = 4.dp),
                        color = if (spent > cap) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.primary,
                        trackColor = MaterialTheme.colorScheme.outlineVariant,
                    )
                }
            }
        }
        item { Heading(R.string.stats_by_payer) }
        items(s.byPayer.entries.sortedByDescending { it.value }, key = { "p" + it.key }) { (id, paid) ->
            Row(Modifier.padding(horizontal = 16.dp, vertical = 6.dp)) {
                Text(names[id] ?: "?", Modifier.weight(1f))
                Text(money(paid, cur))
            }
        }
        // Les 12 derniers mois civils, quelle que soit la période choisie ; rien tant qu'il n'y a aucune dépense.
        if (evol.any { it.second != 0.0 }) {
            item { Heading(R.string.stats_evolution) }
            items(evol, key = { "m" + it.first }) { (month, total) ->
                Column(Modifier.padding(horizontal = 16.dp, vertical = 6.dp)) {
                    Row {
                        Text(monthName(month), Modifier.weight(1f))
                        Text(money(total, cur))
                    }
                    // La barre est décorative : le montant est déjà lu dans le texte.
                    Box(Modifier.fillMaxWidth(if (top > 0 && total > 0) (total / top).toFloat().coerceIn(0.02f, 1f) else 0f).padding(top = 4.dp).height(4.dp).background(MaterialTheme.colorScheme.primary))
                }
            }
        }
    }
}

/** Les personnes, les liens d'invité et les plafonds du projet, selon ce que le niveau d'accès permet. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun ManageTab(vm: ProjectViewModel, d: ProjectData, ui: ProjectUi, guest: Boolean) {
    val context = LocalContext.current
    val maintainer = d.project.accessLevel >= 3 && !d.project.archived
    val admin = d.project.accessLevel >= 4 && !d.project.archived
    val busy = ui.managing
    val budgets = ui.budgets
    var person by remember { mutableStateOf<Member?>(null) } // id 0 : une nouvelle personne
    var linking by remember { mutableStateOf(false) }
    var qrId by rememberSaveable { mutableStateOf<Long?>(null) }
    val qr = ui.links.orEmpty().firstOrNull { it.id == qrId }

    fun share(url: String) = context.startActivity(
        Intent.createChooser(Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, url), null),
    )
    DisposableEffect(vm) { onDispose { vm.manageLeft() } }
    qr?.let { l ->
        AlertDialog(
            onDismissRequest = { qrId = null },
            title = { Text(l.label) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    QrCode(l.url, stringResource(R.string.qr_of, l.label), Modifier.fillMaxWidth())
                    Text(stringResource(R.string.qr_help), style = MaterialTheme.typography.bodySmall)
                }
            },
            confirmButton = { TextButton(onClick = { qrId = null }) { Text(stringResource(R.string.close)) } },
        )
    }
    // Un lien tout juste créé part aussitôt par le partage d'Android.
    ui.share?.let { url ->
        LaunchedEffect(url) {
            share(url)
            vm.shareDone()
        }
    }
    // Hors de la liste, où un champ sorti de l'écran perdrait sa saisie. Vide : pas de plafond.
    val typed = remember(budgets) { mutableStateMapOf<Long, String>().apply { budgets?.forEach { (id, a) -> put(id, plain(a)) } } }

    person?.let { m ->
        var name by remember(m) { mutableStateOf(m.name) }
        var weight by remember(m) { mutableStateOf(plain(m.weight)) }
        var active by remember(m) { mutableStateOf(m.activated) }
        AlertDialog(
            onDismissRequest = { person = null },
            title = { Text(stringResource(if (m.id == 0L) R.string.manage_add_person else R.string.manage_edit_person)) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    OutlinedTextField(name, { name = it }, label = { Text(stringResource(R.string.manage_name)) }, singleLine = true)
                    OutlinedTextField(
                        weight, { weight = it }, label = { Text(stringResource(R.string.manage_weight)) }, singleLine = true,
                        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Decimal),
                        supportingText = { Text(stringResource(R.string.manage_weight_help)) },
                    )
                    if (m.id != 0L) FilterChip(selected = active, onClick = { active = !active }, label = { Text(stringResource(R.string.manage_active)) })
                }
            },
            confirmButton = {
                TextButton(onClick = {
                    // Un poids laissé tel quel n'est pas renvoyé : le serveur peut en garder plus de décimales.
                    val w = if (weight == plain(m.weight)) m.weight else weight.trim().replace(',', '.').toDoubleOrNull()?.takeIf { it > 0 && it <= 1000 }
                    val n = name.trim()
                    person = null
                    if (n.isEmpty() || w == null) return@TextButton vm.refuse()
                    if (m.id == 0L) vm.addMember(n, w)
                    else vm.patchMember(m.id, n.takeIf { it != m.name }, w.takeIf { it != m.weight }, active.takeIf { it != m.activated })
                }, enabled = !busy) { Text(stringResource(R.string.save)) }
            },
            dismissButton = { TextButton(onClick = { person = null }) { Text(stringResource(R.string.cancel)) } },
        )
    }

    if (linking) {
        val people = d.members.filter { it.activated }
        var who by remember { mutableStateOf(people.firstOrNull()?.id ?: 0L) }
        var level by remember { mutableIntStateOf(2) }
        AlertDialog(
            onDismissRequest = { linking = false },
            title = { Text(stringResource(R.string.manage_new_link)) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(stringResource(R.string.manage_link_who))
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        people.forEach { m -> FilterChip(selected = who == m.id, onClick = { who = m.id }, label = { Text(m.name) }) }
                    }
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        FilterChip(selected = level == 2, onClick = { level = 2 }, label = { Text(stringResource(R.string.manage_link_write)) })
                        FilterChip(selected = level == 1, onClick = { level = 1 }, label = { Text(stringResource(R.string.manage_link_read)) })
                    }
                    Text(stringResource(R.string.manage_link_help), style = MaterialTheme.typography.bodySmall)
                }
            },
            confirmButton = {
                TextButton(enabled = who != 0L && !busy, onClick = {
                    linking = false
                    vm.newLink(who, level)
                }) { Text(stringResource(R.string.manage_link_create)) }
            },
            dismissButton = { TextButton(onClick = { linking = false }) { Text(stringResource(R.string.cancel)) } },
        )
    }

    LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 96.dp)) {
        if (busy) item { Loading() }
        if (ui.manageError != 0) item { Column(Modifier.padding(16.dp)) { ErrorLine(ui.manageError) } }
        item { Heading(R.string.manage_people) }
        items(d.members, key = { "m" + it.id }) { m ->
            val parts = plain(m.weight)
            ListItem(
                headlineContent = { Text(m.name) },
                supportingContent = { Text(stringResource(if (m.activated) R.string.manage_parts else R.string.manage_parts_inactive, parts)) },
                modifier = if (maintainer) Modifier.clickable(onClickLabel = stringResource(R.string.manage_edit_person)) { person = m } else Modifier,
            )
            HorizontalDivider()
        }
        if (maintainer) {
            item { TextButton(onClick = { person = Member(0, "", 1.0, true) }, modifier = Modifier.padding(horizontal = 4.dp)) { Text(stringResource(R.string.manage_add_person)) } }
        }
        if (admin) {
            item { Heading(R.string.manage_links) }
            items(ui.links.orEmpty(), key = { "l" + it.id }) { l ->
                Row(Modifier.padding(start = 16.dp, end = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f)) {
                        Text(l.label)
                        Text(stringResource(if (l.level >= 2) R.string.manage_link_write else R.string.manage_link_read), style = MaterialTheme.typography.bodySmall)
                    }
                    val send = stringResource(R.string.manage_link_share)
                    val remove = stringResource(R.string.manage_link_remove)
                    val code = stringResource(R.string.qr_show)
                    TextButton(onClick = { share(l.url) }, modifier = Modifier.semantics { contentDescription = "$send, ${l.label}" }) { Text(send) }
                    TextButton(onClick = { qrId = l.id }, modifier = Modifier.semantics { contentDescription = "$code, ${l.label}" }) { Text(code) }
                    TextButton(enabled = !busy, onClick = { vm.deleteLink(l.id) }, modifier = Modifier.semantics { contentDescription = "$remove, ${l.label}" }) {
                        Text(stringResource(R.string.manage_link_remove), color = MaterialTheme.colorScheme.error)
                    }
                }
            }
            item { TextButton(onClick = { linking = true }, modifier = Modifier.padding(horizontal = 4.dp)) { Text(stringResource(R.string.manage_new_link)) } }

            val named = d.categories.filter { it.name.isNotBlank() }
            if (named.isNotEmpty() && budgets != null) {
                item { Heading(R.string.manage_budgets) }
                item {
                    Column(Modifier.padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        Text(stringResource(R.string.manage_budgets_help), style = MaterialTheme.typography.bodySmall)
                        named.forEach { c ->
                            OutlinedTextField(
                                typed[c.id].orEmpty(), { typed[c.id] = it }, label = { Text(c.name) }, singleLine = true,
                                modifier = Modifier.fillMaxWidth(), keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Decimal),
                            )
                        }
                        Button(onClick = {
                            val caps = typed.filterValues { it.isNotBlank() }.mapValues { it.value.trim().replace(',', '.').toDoubleOrNull() }
                            if (caps.values.any { it == null || it < 0 }) return@Button vm.refuse()
                            vm.setBudgets(caps.mapValues { it.value!! })
                        }, enabled = !busy) { Text(stringResource(R.string.manage_budgets_save)) }
                    }
                }
            }
        }
        // Un invité n'a pas de compte sur le site.
        if (!guest) item { Heading(R.string.manage_more) }
        if (!guest) item {
            Column(Modifier.padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(stringResource(R.string.manage_site_help), style = MaterialTheme.typography.bodySmall)
                OutlinedButton(onClick = {
                    runCatching { context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(vm.site))) }
                }) { Text(stringResource(R.string.manage_site)) }
            }
        }
    }
}
