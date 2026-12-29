package dev.sylvain.ardoise

import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.selection.toggleable
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.ListItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Switch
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
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import java.time.ZoneId

private val LEVELS = listOf(1 to R.string.level_1, 2 to R.string.level_2, 3 to R.string.level_3, 4 to R.string.level_4)
private val REMINDS = listOf("" to R.string.remind_never, "w" to R.string.remind_week, "m" to R.string.remind_month)

/** Une ligne de réglage : son nom, son état dessous ; on la touche pour l'ouvrir. */
@Composable
private fun Line(title: String, state: String? = null, onClick: (() -> Unit)? = null, trailing: (@Composable () -> Unit)? = null) {
    ListItem(
        headlineContent = { Text(title) },
        supportingContent = state?.let { { Text(it) } },
        trailingContent = trailing,
        modifier = if (onClick != null) Modifier.clickable(role = Role.Button, onClick = onClick) else Modifier,
    )
    HorizontalDivider()
}

/** Le menu de l'onglet Projet, le même rangement que la page Réglages du site. Une ligne qu'on ne peut pas ouvrir n'est pas montrée. */
@Composable
fun ManageTab(vm: ProjectViewModel, d: ProjectData, ui: ProjectUi, guest: Boolean, open: (String) -> Unit) {
    val context = LocalContext.current
    val level = d.project.accessLevel
    val maintainer = level >= 3 && !d.project.archived
    val admin = level >= 4 && !d.project.archived
    val running = remember(d.bills) { repeats(d.bills, ZoneId.systemDefault()).size }
    DisposableEffect(vm) { onDispose { vm.manageLeft() } }
    LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 96.dp)) {
        item { Heading(R.string.group_expenses) }
        item {
            Line(
                stringResource(R.string.repeats_title),
                if (running == 0) stringResource(R.string.menu_none_running) else pluralStringResource(R.plurals.menu_running, running, running),
                { open("repeats") },
            )
            Line(
                stringResource(R.string.trash_title),
                if (d.trashed.isEmpty()) stringResource(R.string.menu_trash_empty) else pluralStringResource(R.plurals.menu_expenses, d.trashed.size, d.trashed.size),
                { open("trash") },
            )
            Line(stringResource(R.string.journal_title), stringResource(R.string.journal_help), { open("journal") })
        }
        item { Heading(R.string.group_people) }
        item {
            Line(stringResource(R.string.manage_people), d.members.joinToString(", ") { it.name }.ifEmpty { stringResource(R.string.menu_no_one) }, { open("people") })
            if (admin) {
                val accounts = ui.access?.let { it.shares.size + 1 }
                val links = ui.links?.size
                val state = listOfNotNull(
                    accounts?.let { pluralStringResource(R.plurals.menu_accounts, it, it) },
                    links?.let { pluralStringResource(R.plurals.menu_links, it, it) },
                ).joinToString(", ")
                Line(stringResource(R.string.menu_access), state.ifEmpty { null }, { open("access") })
            }
        }
        if (maintainer || level >= 4) item { Heading(R.string.group_project) }
        item {
            if (maintainer) Line(stringResource(R.string.labels_title), stringResource(R.string.labels_entry_help), { open("labels") })
            val named = d.categories.filter { it.name.isNotBlank() }
            if (admin && named.isNotEmpty()) {
                val capped = named.filter { ui.budgets?.containsKey(it.id) == true }.joinToString(", ") { it.name }
                Line(stringResource(R.string.manage_budgets), ui.budgets?.let { capped.ifEmpty { stringResource(R.string.menu_no_cap) } }, { open("budgets") })
            }
            if (admin) Line(stringResource(R.string.menu_notifications), ui.notifications?.let { notificationState(it) }, { open("notifications") })
            // Ouvert aussi sur un projet archivé : c'est de là qu'on l'en sort.
            if (level >= 4) Line(stringResource(R.string.menu_project), if (d.project.archived) stringResource(R.string.project_archived_state) else d.project.name, { open("project") })
        }
        // Un invité n'a pas de compte sur le site.
        if (!guest) item {
            Column(Modifier.padding(horizontal = 16.dp, vertical = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(stringResource(R.string.manage_site_help), style = MaterialTheme.typography.bodySmall)
                OutlinedButton(onClick = {
                    runCatching { context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(vm.site))) }
                }) { Text(stringResource(R.string.manage_site)) }
            }
        }
    }
}

@Composable
private fun notificationState(n: Notifications) = stringResource(
    when {
        !n.available -> R.string.notif_unavailable
        !n.ntfy -> R.string.notif_off
        n.remind == "w" -> R.string.notif_on_week
        n.remind == "m" -> R.string.notif_on_month
        else -> R.string.notif_on
    },
)

/** Un écran secondaire : la barre avec « Retour », puis une liste. */
@Composable
internal fun ListPage(title: Int, onBack: () -> Unit, content: LazyListScope.() -> Unit) {
    Scaffold(topBar = {
        BoardBar(stringResource(title), navigation = { TextButton(onClick = onBack) { Text(stringResource(R.string.back)) } })
    }) { padding ->
        LazyColumn(Modifier.padding(padding).fillMaxSize(), contentPadding = PaddingValues(bottom = 24.dp), content = content)
    }
}

/** Le cadre d'une page de réglages : retour, chargement, message de refus. */
@Composable
internal fun Page(vm: ProjectViewModel, ui: ProjectUi, title: Int, onBack: () -> Unit, content: LazyListScope.() -> Unit) {
    DisposableEffect(vm) { onDispose { vm.manageLeft() } }
    ListPage(title, onBack) {
        if (ui.managing) item { Loading() }
        if (ui.manageError != 0) item { Column(Modifier.padding(16.dp)) { ErrorLine(ui.manageError) } }
        content()
    }
}

/** Une confirmation avant ce qui ne se rattrape pas. */
@Composable
private fun Confirm(title: String, text: String, action: String, onDismiss: () -> Unit, onConfirm: () -> Unit) = AlertDialog(
    onDismissRequest = onDismiss,
    title = { Text(title) },
    text = { Text(text) },
    confirmButton = { TextButton(onClick = { onDismiss(); onConfirm() }) { Text(action, color = MaterialTheme.colorScheme.error) } },
    dismissButton = { TextButton(onClick = onDismiss) { Text(stringResource(R.string.cancel)) } },
)

private fun LazyListScope.unread() = item { Text(stringResource(R.string.settings_unread), Modifier.padding(16.dp)) }

private fun LazyListScope.add(label: Int, enabled: Boolean, onClick: () -> Unit) =
    item { TextButton(enabled = enabled, onClick = onClick, modifier = Modifier.padding(horizontal = 4.dp)) { Text(stringResource(label)) } }

@Composable
fun SettingsScreen(section: String, vm: ProjectViewModel, d: ProjectData, ui: ProjectUi, me: String?, onBack: () -> Unit) {
    when (section) {
        "people" -> PeopleScreen(vm, d, ui, me, onBack)
        "access" -> AccessScreen(vm, d, ui, onBack)
        "budgets" -> BudgetsScreen(vm, d, ui, onBack)
        "notifications" -> NotificationsScreen(vm, ui, onBack)
        else -> ProjectSettingsScreen(vm, d, ui, onBack)
    }
}

@Composable
private fun PeopleScreen(vm: ProjectViewModel, d: ProjectData, ui: ProjectUi, me: String?, onBack: () -> Unit) {
    val maintainer = d.project.accessLevel >= 3 && !d.project.archived
    // « C'est moi » : un compte qui saisit et n'est encore lié à personne.
    val claimable = me != null && d.project.accessLevel >= 2 && !d.project.archived && d.members.none { it.userId == me }
    val busy = ui.managing
    var person by remember { mutableStateOf<Member?>(null) } // id 0 : une nouvelle personne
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
    Page(vm, ui, R.string.manage_people, onBack) {
        items(d.members, key = { it.id }) { m ->
            val claim = stringResource(R.string.claim)
            Line(
                m.name,
                stringResource(if (m.activated) R.string.manage_parts else R.string.manage_parts_inactive, plain(m.weight)),
                if (maintainer) ({ person = m }) else null,
                if (claimable && m.userId == null) ({
                    TextButton(enabled = !busy, onClick = { vm.claim(m.id) }, modifier = Modifier.semantics { contentDescription = "$claim : ${m.name}" }) { Text(claim) }
                }) else null,
            )
        }
        if (maintainer) add(R.string.manage_add_person, !busy) { person = Member(0, "", 1.0, true) }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun AccessScreen(vm: ProjectViewModel, d: ProjectData, ui: ProjectUi, onBack: () -> Unit) {
    val context = LocalContext.current
    val busy = ui.managing
    var linking by remember { mutableStateOf(false) }
    var sharing by remember { mutableStateOf<AccountShare?>(null) } // user vide : un nouveau partage
    var removing by remember { mutableStateOf<GuestLink?>(null) }
    var qrId by rememberSaveable { mutableStateOf<Long?>(null) }
    val qr = ui.links.orEmpty().firstOrNull { it.id == qrId }
    fun send(url: String) = context.startActivity(
        Intent.createChooser(Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, url), null),
    )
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
            send(url)
            vm.shareDone()
        }
    }
    removing?.let { l ->
        Confirm(stringResource(R.string.link_remove_title, l.label), stringResource(R.string.link_remove_text), stringResource(R.string.manage_link_remove), { removing = null }) { vm.deleteLink(l.id) }
    }
    sharing?.let { s ->
        var user by remember(s) { mutableStateOf(s.user.ifEmpty { ui.access?.others?.firstOrNull().orEmpty() }) }
        var level by remember(s) { mutableIntStateOf(s.level) }
        AlertDialog(
            onDismissRequest = { sharing = null },
            title = { Text(s.user.ifEmpty { stringResource(R.string.access_share) }) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    if (s.user.isEmpty()) FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        ui.access?.others.orEmpty().forEach { u -> FilterChip(selected = user == u, onClick = { user = u }, label = { Text(u) }) }
                    }
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        LEVELS.forEach { (n, label) -> FilterChip(selected = level == n, onClick = { level = n }, label = { Text(stringResource(label)) }) }
                    }
                    if (s.user.isNotEmpty()) TextButton(enabled = !busy, onClick = { sharing = null; vm.setShare(s.user, 0) }) {
                        Text(stringResource(R.string.access_remove), color = MaterialTheme.colorScheme.error)
                    }
                }
            },
            confirmButton = { TextButton(enabled = !busy && user.isNotEmpty(), onClick = { sharing = null; vm.setShare(user, level) }) { Text(stringResource(R.string.save)) } },
            dismissButton = { TextButton(onClick = { sharing = null }) { Text(stringResource(R.string.cancel)) } },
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
    Page(vm, ui, R.string.menu_access, onBack) {
        item { Heading(R.string.access_accounts) }
        val access = ui.access
        if (access == null) unread() else {
            item { Line(access.owner, stringResource(R.string.access_owner)) }
            items(access.shares, key = { "s" + it.user }) { s ->
                Line(s.user, LEVELS.firstOrNull { it.first == s.level }?.let { stringResource(it.second) }, { sharing = s })
            }
            if (access.others.isEmpty()) item { Text(stringResource(R.string.access_no_other), Modifier.padding(16.dp), style = MaterialTheme.typography.bodySmall) }
            else add(R.string.access_share, !busy) { sharing = AccountShare("", 2) }
        }
        item { Heading(R.string.manage_links) }
        items(ui.links.orEmpty(), key = { "l" + it.id }) { l ->
            Row(Modifier.padding(start = 16.dp, end = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    Text(l.label)
                    Text(stringResource(if (l.level >= 2) R.string.manage_link_write else R.string.manage_link_read), style = MaterialTheme.typography.bodySmall)
                }
                val share = stringResource(R.string.manage_link_share)
                val remove = stringResource(R.string.manage_link_remove)
                val code = stringResource(R.string.qr_show)
                TextButton(onClick = { send(l.url) }, modifier = Modifier.semantics { contentDescription = "$share, ${l.label}" }) { Text(share) }
                TextButton(onClick = { qrId = l.id }, modifier = Modifier.semantics { contentDescription = "$code, ${l.label}" }) { Text(code) }
                TextButton(enabled = !busy, onClick = { removing = l }, modifier = Modifier.semantics { contentDescription = "$remove, ${l.label}" }) {
                    Text(remove, color = MaterialTheme.colorScheme.error)
                }
            }
        }
        add(R.string.manage_new_link, !busy) { linking = true }
    }
}

@Composable
private fun BudgetsScreen(vm: ProjectViewModel, d: ProjectData, ui: ProjectUi, onBack: () -> Unit) {
    val budgets = ui.budgets
    // Hors de la liste, où un champ sorti de l'écran perdrait sa saisie. Vide : pas de plafond.
    val typed = remember(budgets) { mutableStateMapOf<Long, String>().apply { budgets?.forEach { (id, a) -> put(id, plain(a)) } } }
    Page(vm, ui, R.string.manage_budgets, onBack) {
        if (budgets == null) unread() else item {
            Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(stringResource(R.string.manage_budgets_help), style = MaterialTheme.typography.bodySmall)
                d.categories.filter { it.name.isNotBlank() }.forEach { c ->
                    OutlinedTextField(
                        typed[c.id].orEmpty(), { typed[c.id] = it }, label = { Text(c.name) }, singleLine = true,
                        modifier = Modifier.fillMaxWidth(), keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Decimal),
                    )
                }
                Button(onClick = {
                    val caps = typed.filterValues { it.isNotBlank() }.mapValues { it.value.trim().replace(',', '.').toDoubleOrNull() }
                    if (caps.values.any { it == null || it < 0 }) return@Button vm.refuse()
                    vm.setBudgets(caps.mapValues { it.value!! })
                }, enabled = !ui.managing) { Text(stringResource(R.string.manage_budgets_save)) }
            }
        }
    }
}

/** Chaque choix part aussitôt. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun NotificationsScreen(vm: ProjectViewModel, ui: ProjectUi, onBack: () -> Unit) {
    val n = ui.notifications
    Page(vm, ui, R.string.menu_notifications, onBack) {
        if (n == null) unread()
        else if (!n.available) item { Text(stringResource(R.string.notif_unavailable), Modifier.padding(16.dp)) }
        else item {
            Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                Row(
                    Modifier.fillMaxWidth().toggleable(value = n.ntfy, enabled = !ui.managing, role = Role.Switch) { vm.setNotifications(ntfy = it) },
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(stringResource(R.string.notif_switch), Modifier.weight(1f).padding(end = 12.dp))
                    Switch(checked = n.ntfy, onCheckedChange = null)
                }
                Text(stringResource(R.string.remind_label))
                FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    REMINDS.forEach { (every, label) ->
                        FilterChip(selected = n.remind == every, enabled = !ui.managing, onClick = { vm.setNotifications(remind = every) }, label = { Text(stringResource(label)) })
                    }
                }
                Text(stringResource(R.string.remind_help), style = MaterialTheme.typography.bodySmall)
            }
        }
    }
}

@Composable
private fun ProjectSettingsScreen(vm: ProjectViewModel, d: ProjectData, ui: ProjectUi, onBack: () -> Unit) {
    var name by rememberSaveable(d.project.name) { mutableStateOf(d.project.name) }
    Page(vm, ui, R.string.menu_project, onBack) {
        item {
            Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedTextField(name, { name = it }, Modifier.fillMaxWidth(), label = { Text(stringResource(R.string.project_name)) }, singleLine = true)
                Button(enabled = !ui.managing && name.isNotBlank() && name.trim() != d.project.name, onClick = { vm.rename(name.trim()) }) { Text(stringResource(R.string.project_rename)) }
                if (d.project.archived) Text(stringResource(R.string.project_archived_state))
                OutlinedButton(enabled = !ui.managing, onClick = { vm.archive(!d.project.archived) }) {
                    Text(stringResource(if (d.project.archived) R.string.project_unarchive else R.string.project_archive))
                }
                Text(stringResource(R.string.project_archive_help), style = MaterialTheme.typography.bodySmall)
            }
        }
    }
}

/**
 * La corbeille. Restaurer passe par la file, comme une saisie ; supprimer pour de bon demande le réseau et une
 * confirmation. Une dépense dont un envoi attend ne se supprime pas encore : le serveur ne la sait pas jetée.
 */
@Composable
fun TrashScreen(vm: ProjectViewModel, d: ProjectData, ui: ProjectUi, guest: Boolean, onBack: () -> Unit) {
    val canWrite = d.project.accessLevel >= 2 && !d.project.archived
    val canPurge = canWrite && !guest && !d.project.deletionDisabled // le serveur le refuse à un invité
    var purging by remember { mutableStateOf<Bill?>(null) }
    var emptying by remember { mutableStateOf(false) }
    purging?.let { b ->
        Confirm(stringResource(R.string.trash_purge_title, b.what), stringResource(R.string.trash_final), stringResource(R.string.trash_purge), { purging = null }) { vm.purge(b.id) }
    }
    if (emptying) Confirm(
        stringResource(R.string.trash_empty_title), stringResource(R.string.trash_empty_text) + " " + stringResource(R.string.trash_final),
        stringResource(R.string.trash_empty), { emptying = false },
    ) { vm.emptyTrash() }
    Page(vm, ui, R.string.trash_title, onBack) {
        if (d.trashed.isEmpty()) item { Text(stringResource(R.string.trash_none), Modifier.padding(16.dp)) }
        items(d.trashed, key = { it.id }) { b ->
            Column(Modifier.padding(horizontal = 16.dp, vertical = 8.dp)) {
                Text(b.what)
                Text(showDate(dateOf(b.timestamp)) + ", " + money(b.amount, d.project.currency), style = MaterialTheme.typography.bodySmall)
                if (canWrite) Row {
                    val restore = stringResource(R.string.trash_restore)
                    val purge = stringResource(R.string.trash_purge)
                    TextButton(onClick = { vm.restoreBill(b) }, modifier = Modifier.semantics { contentDescription = "$restore, ${b.what}" }) { Text(restore) }
                    if (canPurge && b.id > 0 && b.id !in d.waiting) TextButton(enabled = !ui.managing, onClick = { purging = b }, modifier = Modifier.semantics { contentDescription = "$purge, ${b.what}" }) {
                        Text(purge, color = MaterialTheme.colorScheme.error)
                    }
                }
            }
            HorizontalDivider()
        }
        // Vider, comme sur le site : qui gère les personnes et au-delà.
        if (canPurge && d.project.accessLevel >= 3 && d.trashed.isNotEmpty()) add(R.string.trash_empty, !ui.managing) { emptying = true }
    }
}
