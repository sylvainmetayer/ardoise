package dev.sylvain.ardoise

import kotlin.math.abs
import kotlin.math.min

data class Member(val id: Long, val name: String, val weight: Double, val activated: Boolean, val userId: String? = null)

/** Une dépense. id négatif : créée sur ce téléphone, pas encore connue du serveur. */
data class Bill(
    val id: Long,
    val what: String,
    val comment: String,
    val amount: Double,
    val timestamp: Long,
    val payerId: Long,
    val owerIds: List<Long>,
    val categoryId: Long,
    val paymentModeId: Long,
    val deleted: Boolean = false,
    val hasAttachment: Boolean = false,
    val repeat: String? = null, // nul : inconnue (copie d'une ancienne version), jamais envoyée ; n jamais, d jour, w semaine, b deux semaines, s le 1er et le 15, m mois, y année
    val repeatUntil: String? = null, // AAAA-MM-JJ
    val repeatFreq: Long = 1, // répétée tous les N jours, semaines, mois ou ans ; 1 si le serveur ne la donne pas
    val repeatSkip: String = "", // AAAA-MM-JJ : les échéances jusqu'à ce jour sont sautées ; vide : aucune
    val repeatResume: String = "", // AAAA-MM-JJ, donné par le serveur : le projet est sorti des archives ce jour-là, rien d'antérieur ne se crée ; vide : jamais
    val repeatDay: Long = 0, // donné par le serveur : le jour du mois visé (29 à 31) quand un mois plus court a fait reculer la date ; 0 sinon
    val ticketTotal: Double = 0.0, // le total du ticket dont c'est une part (saisie par articles), 0 sinon ; fixé à la création
)

/** Le modèle d'une copie, comme sur le site : datée de maintenant, sans commentaire, répétition ni pièce ; les personnes désactivées en sortent. */
fun Bill.duplicate(active: Set<Long>, self: Long, now: Long) =
    Bill(0, what, "", amount, now, if (payerId in active) payerId else self, owerIds.filter { it in active }, categoryId, paymentModeId, repeat = "n")

/**
 * Modification en masse : rend les seules dépenses qui changent. Nul : ne pas toucher à ce champ.
 * Un remboursement garde sa catégorie et son payeur, comme sur le site : les changer fausserait soldes et stats.
 */
fun bulkChange(bills: List<Bill>, reimbursement: Long, category: Long?, mode: Long?, payer: Long?): List<Bill> = bills.mapNotNull { b ->
    val keep = reimbursement != 0L && b.categoryId == reimbursement
    b.copy(
        categoryId = if (keep) b.categoryId else category ?: b.categoryId,
        payerId = if (keep) b.payerId else payer ?: b.payerId,
        paymentModeId = mode ?: b.paymentModeId,
    ).takeIf { it != b }
}

data class Transfer(val from: Long, val to: Long, val amount: Double)

/**
 * Le calcul du serveur (calc.go), à garder identique : le payeur est crédité du montant, chaque bénéficiaire
 * débité de montant ÷ somme des poids × son poids ; un poids nul compte pour 1 ; rien n'est arrondi.
 * Les dépenses en corbeille sont à écarter par l'appelant.
 */
fun balances(members: List<Member>, bills: List<Bill>): Map<Long, Double> {
    val weight = members.associate { it.id to if (it.weight == 0.0) 1.0 else it.weight }
    val bal = LinkedHashMap<Long, Double>()
    members.forEach { bal[it.id] = 0.0 }
    for (b in bills) {
        bal[b.payerId]?.let { bal[b.payerId] = it + b.amount }
        val shares = b.owerIds.sumOf { weight[it] ?: 0.0 } // une personne disparue ne compte pas
        for (o in b.owerIds) {
            val w = weight[o] ?: continue
            bal[o] = bal.getValue(o) - b.amount / shares * w
        }
    }
    return bal
}

/** math.Round du serveur, en centimes : le demi s'éloigne de zéro, sur la valeur binaire (String.format, lui, lit 1.005 comme un demi). */
fun toCents(v: Double): Long = Math.round(abs(v) * 100).let { if (v < 0) -it else it }

/** balanceCents du serveur : un solde ou un remboursement en centimes, le demi-centime vers zéro pour que les deux voient la même somme. */
fun balanceCents(v: Double): Long = kotlin.math.ceil(abs(v) * 100 - 0.5 - 1e-6).toLong().let { if (v < 0) -it else it }

fun roundBalance(v: Double) = balanceCents(v) / 100.0

/** D'où vient le solde d'une personne. lines : les dépenses qui comptent pour elle, de la plus récente à la plus ancienne, avec leur effet au centime. */
data class BalanceDetail(val paid: Double, val share: Double, val given: Double, val received: Double, val balance: Double, val lines: List<Pair<Bill, Double>>)

/**
 * Comme webBalanceOf du serveur : l'effet d'une dépense est celui que balances() lui donne seule, arrondi au centime en cumulé
 * de la plus ancienne à la plus récente, pour que la somme des lignes soit exactement le solde ; la part se déduit du solde.
 */
fun balanceDetail(members: List<Member>, bills: List<Bill>, id: Long, reimbursementCategory: Long): BalanceDetail {
    var cum = 0.0
    var shown = 0L
    var paid = 0.0
    var given = 0.0
    var received = 0.0
    val lines = ArrayList<Pair<Bill, Double>>()
    val mine = bills.filter { it.payerId == id || id in it.owerIds }.sortedWith(compareBy({ it.timestamp }, { it.id }))
    val total = balances(members, bills).getValue(id) // le solde de l'onglet Soldes : la dernière ligne retombe dessus, même sur un demi-centime
    for (b in mine) {
        val effect = balances(members, listOf(b)).getValue(id)
        cum += effect
        val c = balanceCents(if (b === mine.last()) total else cum)
        lines += b to (c - shown) / 100.0
        shown = c
        val p = if (b.payerId == id) b.amount else 0.0
        if (reimbursementCategory != 0L && b.categoryId == reimbursementCategory) { given += p; received += p - effect } else paid += p
    }
    fun r(v: Double) = toCents(v) / 100.0
    val balance = shown / 100.0
    return BalanceDetail(r(paid), r(r(paid) + r(given) - r(received) - balance), r(given), r(received), balance, lines.asReversed())
}

/** La personne du compte (lié par son nom) ou du lien d'invité dans le projet, si elle y est active. */
fun selfMember(members: List<Member>, me: String?, guestMember: Long) =
    members.firstOrNull { it.activated && ((me != null && it.userId == me) || it.id == guestMember) }

// Range e comme le fait Cospend : croissant, un égal après les égaux ; en sens inverse, décroissant, un égal
// avant les égaux. L'ordre des égalités décide de qui rembourse qui.
private fun insertSorted(res: MutableList<Pair<Long, Double>>, e: Pair<Long, Double>, reverse: Boolean) {
    var i = 0
    while (i < res.size && ((reverse && e.second < res[i].second) || (!reverse && e.second >= res[i].second))) i++
    res.add(i, e)
}

private fun sorted(src: List<Pair<Long, Double>>, reverse: Boolean) =
    mutableListOf<Pair<Long, Double>>().also { out -> src.forEach { insertSorted(out, it, reverse) } }

/** Le plan de remboursement du serveur : à chaque tour, le plus gros débiteur paie le plus gros créditeur. */
fun settle(bal: Map<Long, Double>, order: List<Long>): List<Transfer> {
    var cred = order.filter { (bal[it] ?: 0.0) > 0 }.map { it to bal.getValue(it) }.toMutableList()
    var deb = order.filter { (bal[it] ?: 0.0) < 0 }.map { it to bal.getValue(it) }.toMutableList()
    val out = mutableListOf<Transfer>()
    while (cred.isNotEmpty() && deb.isNotEmpty()) {
        cred = sorted(cred, false)
        deb = sorted(deb, true)
        val d = deb.removeAt(deb.size - 1)
        val c = cred.removeAt(cred.size - 1)
        val amount = min(abs(d.second), abs(c.second))
        out.add(Transfer(d.first, c.first, amount))
        if (d.second + amount < 0) deb.add(d.first to d.second + amount)
        if (c.second - amount > 0) cred.add(c.first to c.second - amount)
    }
    return out
}

/** Le plan montré : au centime, sans les miettes du calcul. */
fun settlePlan(bal: Map<Long, Double>, order: List<Long>): List<Transfer> =
    settle(bal, order).map { it.copy(amount = roundBalance(it.amount)) }.filter { it.amount >= 0.01 }

/** La part de chaque bénéficiaire d'une dépense, selon les mêmes poids que balances(). */
fun shares(members: List<Member>, b: Bill): Map<Long, Double> {
    val weight = members.associate { it.id to if (it.weight == 0.0) 1.0 else it.weight }
    val owers = b.owerIds.filter { it in weight }
    val total = owers.sumOf { weight.getValue(it) }
    return owers.associateWith { b.amount / total * weight.getValue(it) }
}

private val accents = Regex("\\p{M}") // compilée une fois : la recherche passe toutes les dépenses par fold

/** Sans accents ni majuscules, la virgule lue comme un point : « resto » trouve « Restó », « 12,50 » trouve 12.50. */
fun fold(s: String) = java.text.Normalizer.normalize(s, java.text.Normalizer.Form.NFD).replace(accents, "").replace(',', '.').lowercase()

/** Une recherche trouve une dépense quand chacun de ses mots est dans le texte de la dépense (déjà passé par fold). */
fun found(query: String, text: String) = fold(query).split(' ').all { it in text }

data class Stats(val total: Double, val byCategory: Map<Long, Double>, val byPayer: Map<Long, Double>, val bills: List<Bill>) {
    /** La part de chacun dans ces dépenses. Un solde vaut « payé moins part » : la part est donc « payé moins solde ». */
    fun shares(members: List<Member>): Map<Long, Double> = balances(members, bills).mapValues { (id, balance) -> (toCents(byPayer[id] ?: 0.0) - balanceCents(balance)) / 100.0 }
}

/** Les dépenses datées de from (compris) à to (exclu), hors remboursements, qui ne sont pas des dépenses. */
fun stats(bills: List<Bill>, from: Long, to: Long, reimbursementCategory: Long): Stats {
    val kept = bills.filter { !it.deleted && it.timestamp >= from && it.timestamp < to && !(reimbursementCategory != 0L && it.categoryId == reimbursementCategory) }
    return Stats(
        kept.sumOf { it.amount },
        kept.groupBy { it.categoryId }.mapValues { e -> e.value.sumOf { it.amount } },
        kept.groupBy { it.payerId }.mapValues { e -> e.value.sumOf { it.amount } },
        kept,
    )
}

/** « Ce mois-ci » ou, avec year, « Cette année », comme le site : jusqu'à aujourd'hui compris. Rend (du, au exclu). */
fun soFar(today: java.time.LocalDate, year: Boolean): Pair<java.time.LocalDate, java.time.LocalDate> =
    (if (year) today.withDayOfYear(1) else today.withDayOfMonth(1)) to today.plusDays(1)

/** La part du plafond dépensée, comme budgetPct du serveur : un plafond à zéro est atteint à la moindre dépense. */
fun budgetPart(spent: Double, cap: Double): Double = if (spent < 0.005) 0.0 else if (cap < 0.005) 1.0 else spent / cap

/** Dépassé d'au moins un demi-centime : 0,10 + 0,20 ne dépasse pas 0,30. */
fun overCap(spent: Double, cap: Double) = spent - cap >= 0.005

/** Les plus grosses dépenses de ces statistiques, comme le site : à montant égal, la plus ancienne d'abord. */
fun biggest(bills: List<Bill>): List<Bill> = bills.sortedWith(compareByDescending<Bill> { it.amount }.thenBy { it.timestamp }.thenBy { it.id }).take(5)

/** Le total par moyen de paiement, du plus gros au plus petit ; 0 : non précisé, ou un moyen disparu. */
fun byMode(bills: List<Bill>, modes: List<Label>): List<Pair<Long, Double>> {
    val known = modes.filter { it.name.isNotBlank() }.map { it.id }.toSet()
    return bills.groupBy { it.paymentModeId.takeIf { id -> id in known } ?: 0L }.map { (id, b) -> id to b.sumOf { it.amount } }.sortedByDescending { it.second }
}

/** Comme webStats pour « cette année » : la même période un an plus tôt, du 1er janvier à aujourd'hui (un 29 février s'arrête au 28). */
fun sameLastYear(bills: List<Bill>, today: java.time.LocalDate, zone: java.time.ZoneId, reimbursementCategory: Long): Stats {
    val end = today.minusYears(1)
    return stats(bills, end.withDayOfYear(1).atStartOfDay(zone).toEpochSecond(), end.plusDays(1).atStartOfDay(zone).toEpochSecond(), reimbursementCategory)
}

/** L'écart en pour cent avec l'an dernier ; nul s'il n'y avait rien. */
fun change(now: Double, before: Double): Int? = if (before < 0.005) null else ((now - before) / before * 100).let { p ->
    // Comme math.Round du site : à la moitié, en s'éloignant de zéro (Math.round arrondit -12,5 à -12).
    (kotlin.math.sign(p) * kotlin.math.floor(kotlin.math.abs(p) + 0.5)).toInt()
}

/** « En tout » de la liste des projets : mes soldes additionnés, hors archives, une somme par devise. */
fun totalBalances(projects: List<Project>): Map<String, Double> =
    projects.filter { !it.archived && it.balance != null }.groupBy { it.currency }.mapValues { (_, p) -> Math.round(p.sumOf { roundBalance(it.balance!!) } * 100) / 100.0 }

/** Le total de chaque mois civil, du plus ancien au mois de today (12 mois), hors remboursements, comme evolution() du serveur. */
fun evolution(bills: List<Bill>, today: java.time.LocalDate, zone: java.time.ZoneId, reimbursementCategory: Long): List<Pair<java.time.YearMonth, Double>> {
    val last = java.time.YearMonth.from(today)
    val totals = DoubleArray(12)
    for (b in bills) {
        if (b.deleted || (reimbursementCategory != 0L && b.categoryId == reimbursementCategory)) continue
        val i = 11 - java.time.temporal.ChronoUnit.MONTHS.between(java.time.YearMonth.from(java.time.Instant.ofEpochSecond(b.timestamp).atZone(zone)), last).toInt()
        if (i in 0..11) totals[i] += b.amount // les mois futurs (i > 11) restent dehors
    }
    return totals.mapIndexed { i, t -> last.minusMonths(11L - i) to t }
}

/** Les catégories qui ont des dépenses, hors remboursements : dans l'ordre du projet, puis 0 (sans). */
fun usedCategories(bills: List<Bill>, categories: List<Label>, reimbursementCategory: Long): List<Long> {
    val used = bills.filter { !it.deleted && !(reimbursementCategory != 0L && it.categoryId == reimbursementCategory) }.map { it.categoryId }.toSet()
    return categories.map { it.id }.filter { it in used } + listOf(0L).filter { it in used }
}

/** Ce que le projet dépense d'habitude par mois, en tout et par catégorie. */
data class Usual(val total: Double, val byCategory: Map<Long, Double>)

/** Même règle que usualMonth du serveur : les mois entiers d'avant, six au plus ; nul s'il y en a moins de trois, sans compter le premier mois du projet. */
fun usualMonth(bills: List<Bill>, month: java.time.YearMonth, zone: java.time.ZoneId, reimbursementCategory: Long): Usual? {
    val dated = bills.filter { !it.deleted && !(reimbursementCategory != 0L && it.categoryId == reimbursementCategory) }
        .map { java.time.YearMonth.from(java.time.Instant.ofEpochSecond(it.timestamp).atZone(zone)) to it }
    val first = dated.minOfOrNull { it.first } ?: return null
    val n = minOf(6, java.time.temporal.ChronoUnit.MONTHS.between(first, month).toInt() - 1)
    if (n < 3) return null
    val kept = dated.filter { it.first < month && it.first >= month.minusMonths(n.toLong()) }.map { it.second }
    // La somme au centime puis divisée, comme le serveur.
    fun mean(l: List<Bill>) = toCents(l.sumOf { it.amount }) / 100.0 / n
    return Usual(mean(kept), kept.groupBy { it.categoryId }.mapValues { mean(it.value) })
}

/** Un calcul simple, comme « 12,50+8 » ou « 45/3 » : + - × ÷ sans parenthèses, virgule ou point. Nul s'il ne se lit pas. */
fun compute(text: String): Double? {
    val s = text.filterNot { it.isWhitespace() }.replace(',', '.').replace('×', '*').replace('÷', '/').replace('−', '-')
    val numbers = s.split('+', '-', '*', '/').map { it.toDoubleOrNull() ?: return null }
    val terms = mutableListOf(numbers[0]) // les produits d'abord, la somme ensuite
    s.filter { it in "+-*/" }.forEachIndexed { i, op ->
        val n = numbers[i + 1]
        when (op) {
            '*' -> terms[terms.lastIndex] *= n
            '/' -> terms[terms.lastIndex] /= n
            '-' -> terms += -n
            else -> terms += n
        }
    }
    return terms.sum()
}

/** Ce que les statistiques demandent à la liste des dépenses : une catégorie (0 : sans), une période (celles de Filter dans la liste), pour le mois touché « 2026-08 », pour les dates libres « 2026-08-01 » (from, to). */
data class Opening(val category: Long, val period: Int, val month: String, val from: String = "", val to: String = "") : java.io.Serializable

/** Les dates libres « Du / Au » comme le site : jours entiers en heure locale, bornes comprises, une seule permise, une date illisible compte pour absente. Rend (from, to exclu) pour Filter ; l'ordre inversé ne garde rien. */
fun freeRange(from: String, to: String, zone: java.time.ZoneId): Pair<Long, Long> {
    fun day(s: String) = runCatching { java.time.LocalDate.parse(s) }.getOrNull()
    return (day(from)?.atStartOfDay(zone)?.toEpochSecond() ?: 0L) to (day(to)?.plusDays(1)?.atStartOfDay(zone)?.toEpochSecond() ?: Long.MAX_VALUE)
}

/** Les dépenses déjà saisies qui ressemblent à une nouvelle (#64) : même montant, ou même total de ticket, (au demi-centime), date à un jour près, hors corbeille et remboursements. La plus récente d'abord. */
fun similar(bills: List<Bill>, amount: Double, day: java.time.LocalDate, zone: java.time.ZoneId, reimbursementCategory: Long): List<Bill> =
    bills.filter {
        !it.deleted && (abs(it.amount - amount) < 0.005 || it.ticketTotal > 0 && abs(it.ticketTotal - amount) < 0.005) && !(reimbursementCategory != 0L && it.categoryId == reimbursementCategory) &&
            abs(java.time.temporal.ChronoUnit.DAYS.between(java.time.Instant.ofEpochSecond(it.timestamp).atZone(zone).toLocalDate(), day)) <= 1
    }.sortedByDescending { it.timestamp }

/** Les filtres de la liste des dépenses. Nul (0 pour person) : tout ; category 0 : sans catégorie. person : payeur ou bénéficiaire. from compris, to exclu. */
data class Filter(val category: Long? = null, val mode: Long? = null, val person: Long = 0, val from: Long = 0, val to: Long = Long.MAX_VALUE) {
    val active get() = this != Filter()

    fun keeps(b: Bill) = (category == null || b.categoryId == category) && (mode == null || b.paymentModeId == mode) &&
        (person == 0L || b.payerId == person || person in b.owerIds) && b.timestamp >= from && b.timestamp < to
}

/** Une cellule de CSV : désamorcée si un tableur la prendrait pour une formule (comme le serveur), entre guillemets au besoin. */
private fun csvCell(v: String): String {
    val safe = if (v.isNotEmpty() && v[0] in "=+-@\t\r") "'$v" else v
    return if (safe.any { it in ",\"\n\r" }) "\"" + safe.replace("\"", "\"\"") + "\"" else safe
}

/** Les dépenses en CSV, colonnes de l'export du site : date, libellé, montant, payé par, pour, catégorie, moyen, commentaire. */
fun csv(head: String, d: ProjectData, bills: List<Bill>, reimbursement: String, zone: java.time.ZoneId): String {
    val names = d.members.associate { it.id to it.name }
    val categories = d.categories.associate { it.id to it.name }
    val modes = d.paymentModes.associate { it.id to it.name }
    return bills.joinToString("", prefix = head + "\n") { b ->
        listOf(
            java.time.Instant.ofEpochSecond(b.timestamp).atZone(zone).toLocalDate().toString(),
            csvCell(b.what),
            String.format(java.util.Locale.ROOT, "%.2f", b.amount),
            csvCell(names[b.payerId].orEmpty()),
            csvCell(b.owerIds.joinToString(", ") { names[it].orEmpty() }),
            csvCell(if (d.isReimbursement(b)) reimbursement else categories[b.categoryId].orEmpty()),
            csvCell(modes[b.paymentModeId].orEmpty()),
            csvCell(b.comment),
        ).joinToString(",") + "\n"
    }
}

/** Un article d'un ticket, en centimes, et qui le prend, à parts égales. */
data class Item(val label: String, val cents: Long, val takers: List<Long>)

/** La part de chacun sur l'article, au centime : le reste du partage va aux premiers preneurs. */
fun Item.parts(): Map<Long, Long> {
    val t = takers.distinct()
    return t.withIndex().associate { (i, id) -> id to cents / t.size + if (i < cents % t.size) 1 else 0 }
}

/**
 * Une dépense saisie article par article devient, comme la répartition « montants » du site, une dépense par
 * personne, « quoi (nom) », pour elle seule : le serveur, Cospend et MoneyBuster n'y voient que des dépenses
 * ordinaires. Le commentaire de chacune rappelle ses articles nommés. model : la dépense telle que saisie.
 */
fun itemBills(model: Bill, items: List<Item>, members: List<Member>): List<Bill> {
    // Dans l'ordre des personnes, pas dans celui des coches : le centime en trop va à la même que sur le site.
    val parts = items.map { i -> i to i.copy(takers = members.map { it.id }.filter { it in i.takers }).parts() }
    val bills = members.mapNotNull { m ->
        val mine = parts.filter { (_, p) -> (p[m.id] ?: 0) > 0 }
        if (mine.isEmpty()) return@mapNotNull null
        val detail = mine.filter { (i, _) -> i.label.isNotBlank() }
            .joinToString(", ") { (i, p) -> i.label.trim() + " " + String.format(java.util.Locale.getDefault(), "%.2f", p.getValue(m.id) / 100.0) }
        model.copy(comment = listOf(model.comment, detail).filter { it.isNotEmpty() }.joinToString("\n").take(1000))
            .forOne(m, mine.sumOf { (_, p) -> p.getValue(m.id) })
    }
    return withTicketTotal(bills)
}

/** La part d'une seule personne dans une saisie découpée : « quoi (nom) », pour elle seule, comme le site. */
private fun Bill.forOne(m: Member, cents: Long): Bill {
    val suffix = " (${m.name})"
    return copy(what = what.take((300 - suffix.length).coerceAtLeast(0)) + suffix, amount = cents / 100.0, owerIds = listOf(m.id))
}

// Plusieurs dépenses : chacune retient le total du ticket, pour prévenir quand on le ressaisit (#64).
private fun withTicketTotal(bills: List<Bill>): List<Bill> {
    val total = Math.round(bills.sumOf { it.amount } * 100) / 100.0
    return if (bills.size > 1) bills.map { it.copy(ticketTotal = total) } else bills
}

/** Les répartitions de la saisie, comme le champ « Répartition » du site. ITEMS passe par itemBills. */
enum class Split { PARTS, AMOUNTS, PERSONAL, PERCENT, ITEMS }

/** Ce qui reste à répartir : en points de pourcentage pour PERCENT, sinon en argent (négatif : on a dépassé). */
fun splitRest(split: Split, total: Double, parts: Map<Long, Double>): Double =
    if (split == Split.PERCENT) 100 - parts.values.sum() else (toCents(total) - parts.values.sumOf { toCents(it) }) / 100.0

/** La règle du site : les montants font le total, les parts perso ne le dépassent pas, les pourcentages font 100 (à 0,01 près). */
fun splitValid(split: Split, total: Double, parts: Map<Long, Double>): Boolean {
    val rest = splitRest(split, total, parts)
    return when (split) {
        Split.AMOUNTS -> rest == 0.0
        Split.PERSONAL -> rest >= 0
        Split.PERCENT -> abs(rest) <= 0.01 + 1e-9
        else -> true
    }
}

/**
 * Les dépenses d'une saisie « montants », « perso » ou « pourcentages » déjà acceptée par splitValid : une par personne
 * et, pour les parts perso, le reste entre les bénéficiaires de model. Comme webSaveBill et pctToAmounts du serveur :
 * le centime d'arrondi des pourcentages va au plus gros, le premier en cas d'égalité.
 */
fun splitBills(model: Bill, split: Split, parts: Map<Long, Double>, members: List<Member>): List<Bill> {
    val total = toCents(model.amount)
    val each = members.associateWith { m ->
        val v = parts[m.id] ?: 0.0
        if (split == Split.PERCENT) Math.round(total * v / 100) else toCents(v)
    }.toMutableMap()
    if (split == Split.PERCENT) members.maxByOrNull { parts[it.id] ?: 0.0 }?.let { big ->
        each[big] = each.getValue(big) + total - each.values.sum()
        // Quelques centimes entre beaucoup de monde : ce que le plus gros ne peut pas rendre est repris aux autres.
        for (m in members) while (each.getValue(big) < 0 && each.getValue(m) > 0) {
            each[m] = each.getValue(m) - 1
            each[big] = each.getValue(big) + 1
        }
    }
    val bills = members.mapNotNull { m -> each.getValue(m).takeIf { it > 0 }?.let { model.forOne(m, it) } }
    val rest = total - each.values.sum()
    return withTicketTotal(if (split == Split.PERSONAL && rest > 0) bills + model.copy(amount = rest / 100.0) else bills)
}

/**
 * Comme suggere.js et Hints du serveur : la catégorie de la dépense la plus récente du même libellé, sans casse ni
 * accents ; « Resto (Alice) » compte pour « Resto ». 0 : aucune.
 */
fun lastCategory(bills: List<Bill>, members: List<Member>, what: String): Long {
    val wanted = fold(what.trim())
    if (wanted.isEmpty()) return 0
    val names = members.map { " (" + fold(it.name) + ")" }
    fun key(s: String): String {
        val k = fold(s.trim())
        return names.firstOrNull { k.endsWith(it) }?.let { k.removeSuffix(it).trim() } ?: k
    }
    return bills.filter { !it.deleted && it.categoryId > 0 && key(it.what) == wanted }
        .maxWithOrNull(compareBy({ it.timestamp }, { it.id }))?.categoryId ?: 0
}

/** La date de la prochaine occurrence d'une dépense répétée, celles qu'on a choisi de sauter ou que le projet a passées aux archives exclues ; nulle si elle ne se répète pas. Même règle que nextRepeat du serveur (recur.go). */
fun nextRepeat(b: Bill, zone: java.time.ZoneId): java.time.LocalDate? {
    val skip = runCatching { java.time.LocalDate.parse(b.repeatSkip) }.getOrNull()
    val resume = runCatching { java.time.LocalDate.parse(b.repeatResume) }.getOrNull()
    var at = b
    while (true) {
        val next = stepRepeat(at, zone) ?: return null
        if ((skip == null || next > skip) && (resume == null || next >= resume)) return next
        at = at.copy(timestamp = next.atTime(12, 0).atZone(zone).toEpochSecond(), repeatDay = wantedDay(at, zone))
    }
}

/** Le jour du mois visé : une dépense du 31 passe par le 28 février puis revient au 31, comme sur le serveur. */
private fun wantedDay(b: Bill, zone: java.time.ZoneId) =
    maxOf(b.repeatDay, java.time.Instant.ofEpochSecond(b.timestamp).atZone(zone).dayOfMonth.toLong())

private fun stepRepeat(b: Bill, zone: java.time.ZoneId): java.time.LocalDate? {
    val t = java.time.Instant.ofEpochSecond(b.timestamp).atZone(zone)
    val freq = maxOf(b.repeatFreq, 1)
    // Le jour visé, ou le dernier quand le mois est plus court (31 janvier + 1 mois = 28 février, puis 31 mars).
    fun months(n: Long) = t.plusMonths(n).let { it.withDayOfMonth(minOf(wantedDay(b, zone).toInt(), it.toLocalDate().lengthOfMonth())) }
    return when (b.repeat) {
        "d" -> t.plusDays(freq)
        "w" -> t.plusDays(7 * freq)
        "b" -> t.plusDays(14)
        "s" -> if (t.dayOfMonth < 15) t.plusDays(15L - t.dayOfMonth) else t.withDayOfMonth(1).plusMonths(1) // le 1er et le 15
        "m" -> months(freq)
        "y" -> months(12 * freq)
        else -> null
    }?.toLocalDate()
}

/** Une dépense répétée encore en cours, avec sa prochaine date. */
data class Repeated(val bill: Bill, val next: java.time.LocalDate, val until: java.time.LocalDate?)

/** Les dépenses répétées du projet, de la plus proche à la plus lointaine. Corbeille et répétitions finies exclues, comme sur le site. */
fun repeats(bills: List<Bill>, zone: java.time.ZoneId): List<Repeated> = bills.filter { !it.deleted }.mapNotNull { b ->
    val next = nextRepeat(b, zone) ?: return@mapNotNull null
    val until = b.repeatUntil?.let { runCatching { java.time.LocalDate.parse(it) }.getOrNull() }
    if (until != null && next > until) null else Repeated(b, next, until)
}.sortedBy { it.next }

/** Par catégorie, ce que les dépenses répétées ajouteront encore au mois de today. Même règle que upcoming du serveur (recur.go). */
fun upcoming(bills: List<Bill>, today: java.time.LocalDate, zone: java.time.ZoneId): Map<Long, Double> {
    val start = today.withDayOfMonth(1)
    val end = start.plusMonths(1)
    val out = mutableMapOf<Long, Double>()
    for (b in bills) {
        if (b.deleted) continue
        val until = b.repeatUntil?.let { runCatching { java.time.LocalDate.parse(it) }.getOrNull() }
        var at = b
        for (guard in 0 until 1000) { // une date absurde ne doit pas bloquer l'écran
            val next = nextRepeat(at, zone) ?: break
            if (next >= end || until != null && next > until) break
            if (next >= start) out[b.categoryId] = (out[b.categoryId] ?: 0.0) + b.amount
            at = at.copy(timestamp = next.atTime(12, 0).atZone(zone).toEpochSecond(), repeatDay = wantedDay(at, zone))
        }
    }
    return out
}

/** Une dépense répétée ramenée à un montant moyen par mois, comme monthlyCost du serveur. « b » et « s » ignorent le pas. */
fun monthlyCost(b: Bill): Double {
    val month = 365.25 / 12 // jours
    val freq = maxOf(b.repeatFreq, 1).toDouble()
    return when (b.repeat) {
        "d" -> b.amount * month / freq
        "w" -> b.amount * month / (7 * freq)
        "b" -> b.amount * month / 14
        "s" -> b.amount * 2
        "m" -> b.amount / freq
        "y" -> b.amount / (12 * freq)
        else -> 0.0
    }
}

/** Le total estimé par mois : les remboursements répétés sont listés mais ne sont pas des dépenses. */
fun monthlyTotal(rows: List<Repeated>, reimbursementCategory: Long): Double =
    rows.filter { !(reimbursementCategory != 0L && it.bill.categoryId == reimbursementCategory) }.sumOf { monthlyCost(it.bill) }
