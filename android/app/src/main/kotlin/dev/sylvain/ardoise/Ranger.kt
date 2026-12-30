package dev.sylvain.ardoise

import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.AssistChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.ListItem
import androidx.compose.material3.ListItemDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.onClick
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp

// Les mêmes règles que web_ranger.go : ranger.json, écrit par le serveur (ranger_test.go), vérifie qu'elles s'accordent.

private val linkWords = setOf("les", "des", "une", "pour", "avec", "sur", "chez", "aux", "par", "the", "and", "for", "with", "from")

/** Les mots d'un libellé qui disent quelque chose, sans accents, sans chiffres ni mots de liaison. */
private fun labelWords(what: String): Set<String> =
    fold(what).split(Regex("\\P{L}+")).filterTo(LinkedHashSet()) { it.length > 2 && it !in linkWords }

/** Une catégorie proposée ; sure : le même libellé y est déjà rangé. Sinon un mot commun seulement, à relire. */
data class Guess(val category: Long, val sure: Boolean)

/** Apprend des dépenses rangées et rend la catégorie probable d'un libellé, ou nul : dans le doute, rien. */
fun categoryGuesser(bills: List<Bill>, categories: List<Label>): (String) -> Guess? {
    val whole = HashMap<String, HashMap<Long, Int>>()
    val words = HashMap<String, HashMap<Long, Int>>()
    val known = categories.map { it.id }.toSet()
    val names = categories.flatMap { c -> labelWords(c.name).map { it to c.id } }.toMap()
    for (b in bills) {
        if (b.categoryId !in known) continue // sans catégorie, remboursement, ou catégorie retirée
        whole.getOrPut(fold(b.what).trim()) { HashMap() }.merge(b.categoryId, 1, Int::plus)
        labelWords(b.what).forEach { w -> words.getOrPut(w) { HashMap() }.merge(b.categoryId, 1, Int::plus) }
    }
    fun top(votes: Map<Long, Int>?) = votes?.entries?.maxWithOrNull(compareBy({ it.value }, { -it.key }))?.let { Triple(it.key, it.value, votes.values.sum()) }
    return fun(what: String): Guess? {
        if (what.isBlank()) return null
        top(whole[fold(what).trim()])?.let { (best, n, total) -> if (n * 2 > total) return Guess(best, true) }
        // Un mot vu au moins deux fois et rangé quatre fois sur cinq au même endroit ; sinon le nom d'une catégorie.
        val said = labelWords(what)
        val word = said.mapNotNull { top(words[it]) }.filter { (_, n, total) -> n > 1 && n * 5 >= total * 4 }.maxByOrNull { it.second }
        return (word?.first ?: said.firstNotNullOfOrNull { names[it] })?.let { Guess(it, false) }
    }
}

/** « Ranger par catégorie », comme sur le site : les dépenses sans catégorie, chacune avec une proposition. Rien ne change avant « Enregistrer ». */
@Composable
fun SortScreen(d: ProjectData, onBack: () -> Unit, onSave: (List<Bill>) -> Unit) {
    val categories = d.categories.filter { it.name.isNotBlank() }
    val names = categories.associate { it.id to it.name }
    val unsorted = remember(d.bills) { d.bills.filter { it.categoryId == 0L } }
    val guesses = remember(d.bills, d.categories) {
        val guess = categoryGuesser(d.bills, categories)
        unsorted.associate { it.id to guess(it.what) }
    }
    var picked by rememberSaveable { mutableStateOf(mapOf<Long, Long>()) } // choisies à la main ; 0 : laisser sans catégorie
    var asking by rememberSaveable { mutableLongStateOf(0L) } // la dépense dont on choisit la catégorie ; 0 : aucune
    fun chosen(b: Bill) = (picked[b.id] ?: guesses[b.id]?.category ?: 0L).takeIf { it in names } ?: 0L
    val changed = unsorted.mapNotNull { b -> chosen(b).takeIf { it != 0L }?.let { b.copy(categoryId = it) } }

    val leave = stringResource(R.string.sort_leave)
    val pick = stringResource(R.string.sort_pick)
    unsorted.firstOrNull { it.id == asking }?.let { b ->
        AlertDialog(
            onDismissRequest = { asking = 0 },
            title = { Text(b.what.ifBlank { stringResource(R.string.sort_nameless) }) },
            text = {
                LazyColumn {
                    items(listOf(0L to leave) + categories.map { it.id to it.name }, key = { it.first }) { (id, name) ->
                        ListItem(
                            headlineContent = { Text(name) },
                            colors = ListItemDefaults.colors(containerColor = Color.Transparent),
                            modifier = Modifier.selectable(chosen(b) == id, role = Role.RadioButton) { picked = picked + (b.id to id); asking = 0 },
                        )
                    }
                }
            },
            confirmButton = {},
            dismissButton = { TextButton(onClick = { asking = 0 }) { Text(stringResource(R.string.cancel)) } },
        )
    }

    fun LazyListScope.group(title: Int, help: Int, bills: List<Bill>) {
        if (bills.isEmpty()) return
        item(key = "t$title") {
            Column(Modifier.padding(start = 16.dp, end = 16.dp, top = 20.dp, bottom = 4.dp)) {
                Text(stringResource(title), Modifier.semantics { heading() }, style = MaterialTheme.typography.titleMedium)
                if (help != 0) Text(stringResource(help), style = MaterialTheme.typography.bodySmall)
            }
        }
        items(bills, key = { it.id }) { b ->
            val what = b.what.ifBlank { stringResource(R.string.sort_nameless) }
            val category = names[chosen(b)] ?: leave
            val spoken = stringResource(R.string.detail_field, what, category)
            ListItem(
                headlineContent = { Text(what) },
                supportingContent = {
                    Column {
                        Text(showDate(dateOf(b.timestamp)))
                        // Le bouton dit aussi de quelle dépense il s'agit à qui n'entend que lui.
                        AssistChip(onClick = { asking = b.id }, label = { Text("$category ▾") }, modifier = Modifier.semantics { contentDescription = spoken; onClick(pick, null) })
                    }
                },
                trailingContent = { Text(money(b.amount, d.project.currency)) },
            )
            HorizontalDivider()
        }
    }
    Scaffold(topBar = {
        BoardBar(
            stringResource(R.string.sort_title),
            navigation = { TextButton(onClick = onBack) { Text(stringResource(R.string.back)) } },
            actions = {
                TextButton(enabled = changed.isNotEmpty(), onClick = {
                    onSave(changed)
                    if (changed.size == unsorted.size) onBack()
                }) { Text(stringResource(R.string.save)) }
            },
        )
    }) { padding ->
        LazyColumn(Modifier.padding(padding).fillMaxSize(), contentPadding = PaddingValues(bottom = 24.dp)) {
            item {
                val text = when {
                    unsorted.isEmpty() -> stringResource(R.string.sort_done)
                    categories.isEmpty() -> stringResource(R.string.sort_no_category)
                    else -> pluralStringResource(R.plurals.sort_count, unsorted.size, unsorted.size)
                }
                Text(text, Modifier.padding(start = 16.dp, end = 16.dp, top = 16.dp))
            }
            if (categories.isNotEmpty()) {
                val (guessed, others) = unsorted.partition { guesses[it.id] != null }
                val (sure, unsure) = guessed.partition { guesses.getValue(it.id)!!.sure }
                group(R.string.sort_sure, R.string.sort_sure_help, sure)
                group(R.string.sort_check, R.string.sort_check_help, unsure)
                group(R.string.sort_other, 0, others)
            }
        }
    }
}
