package dev.sylvain.ardoise

import java.time.DateTimeException
import java.time.LocalDate

/** Ce qu'une phrase a donné ; un champ nul n'est pas dit, ou pas sûr. */
data class PhraseRead(val what: String = "", val amount: Double? = null, val date: LocalDate? = null, val payer: Long? = null, val owers: List<Long>? = null)

/**
 * « 18,50 resto hier », lue sur le téléphone, donc aussi sans réseau. Copie de phrase.go, mêmes règles et mêmes noms :
 * toute règle change des deux côtés, PhraseTest compare les deux sur phrases.json, écrit par le serveur.
 */
fun readPhrase(phrase: String, members: List<Member>, me: Long, today: LocalDate): PhraseRead = Phrase(phrase.trim()).run {
    val date = date(today)
    val (payer, owers) = people(members, me)
    val amount = amount()
    PhraseRead(label(), amount, date, payer.takeIf { it != 0L }, owers)
}

private const val PHRASE_MAX = 300L

// [0-9] et non \d, que l'Android étend aux chiffres d'autres écritures.
private const val NUMBER = "((?:[0-9]{1,3}(?: [0-9]{3})+|[0-9]+)(?:\\.[0-9]{1,2})?)"
private val weekdays = "lundi|mardi|mercredi|jeudi|vendredi|samedi|dimanche|monday|tuesday|wednesday|thursday|friday|saturday|sunday".split("|")
private val months = ("janvier|fevrier|mars|avril|mai|juin|juillet|aout|septembre|octobre|novembre|decembre|" +
    "january|february|march|april|may|june|july|august|september|october|november|december").split("|")
private val WEEKDAY = weekdays.joinToString("|", "(", ")")
private val MONTH = months.joinToString("|", "(", ")")

private val eurosRe = Regex("(?:^|[ (])$NUMBER ?(?:€([0-9]{2})?|euros?(?: (?:et )?([0-9]{2})(?: centimes?)?)?|eur)(?:$|[ .;!)])")
private val centsRe = Regex("(?:^| )([0-9]{1,2}) centimes?(?:$|[ .;!])")
private val numberRe = Regex("(?:^|[ €])$NUMBER[.;!]?(?:$| )")
private val multipleRe = Regex("[0-9] ?(?:x|\\*|fois)(?: |$|[0-9])|(?:^| )x ?[0-9]|\\b(?:fois|chacune?|chaque|each|piece|l'unite|par personne|per person)\\b")
private val brokenRe = Regex("^ ?(?:[0-9]{2}(?: |$)|virgule|et demi|et quart)")
private val countedRe = Regex("(?:^| )(?:pour|a|de|sp|for|at|numero|n°) ?$")
private val unitRe = Regex("^ ?(?:%|°|(?:personnes?|pers|people|adultes?|enfants?|places|billets|tickets|menus|pizzas|parts|paquets|bouteilles|boites|go|gb|mo|kg|g|cl|l|litres?|km|h|heures?|min|minutes?|jours?|nuits?|mois|ans)\\b)")

private val nearRe = Regex("\\b(avant[ -]hier|hier|yesterday|aujourd'hui|today|ce)(?: (matin|midi|soir))?\\b")
private val agoRe = Regex("\\bil y a ([0-9]{1,3}|une?|deux|trois) (jour|semaine)s?\\b")
private val longRe = Regex("\\b(?:(?:le|du|on) )?(?:$WEEKDAY )?([0-9]{1,2})(?:er)? $MONTH(?: ([0-9]{4}))?\\b")
private val slashRe = Regex("\\b(?:(?:le|du|on) )?([0-9]{1,2})/([0-9]{2})(?:/([0-9]{4}|[0-9]{2}))?\\b")
private val slashLeRe = Regex("\\b(?:le|du|on) ([0-9]{1,2})/([0-9]{1,2})(?:/([0-9]{4}|[0-9]{2}))?\\b")
private val weekdayRe = Regex("\\b(?:(?:le|du|on) )?$WEEKDAY(?: (?:dernier|passe))?\\b")
private val dayRe = Regex("\\ble ([0-9]{1,2})(?:er)?(?:[.;!]?(?: |$))")
private val shortYearRe = Regex("^ [0-9]{2}(?: |$)")
private val otherDayRe = Regex("\\b(?:prochaine?|suivante?|next|(?:mois|semaine|an|annee) (?:derniere?|passee?)|mardi gras|vendredi saint)\\b")

private val exceptRe = Regex("\\b(?:pas|sauf|sans|moitie|except|not|without|half)\\b")
private val afterNameRe = Regex("^[ .;!?]*(?:$|[0-9€(]|(?:chez|a|au|aux|en|dans|sur|at|in|pour|avec|for|with|par|by)\\b)")

private val leadRe = Regex("^(?:(?:j'ai (?:paye|achete|depense)|paye|achete|depense|de la|de|du|des|a la|a|au|aux|pour|for|of) |(?:de l|d|a l)'|[ .;:!€-])")
private val tailRe = Regex("(?: (?:de|du|le|a|et|pour|for)|[ .;:!€-])$")

/** La phrase et sa version sans accents ni majuscules, de même longueur : un morceau trouvé dans l'une se retire aux deux. */
private class Phrase(s: String) {
    private var orig = ""
    private var f = ""

    init {
        val o = StringBuilder()
        val folded = StringBuilder()
        s.codePoints().limit(PHRASE_MAX).forEach { cp ->
            val c = String(Character.toChars(cp))
            val one = c.singleOrNull()
            o.append(if (one?.isWhitespace() == true) " " else c)
            folded.append(
                when {
                    one == null -> c // un émoji compte pour deux, dans les deux versions
                    one == '’' -> "'"
                    one.isWhitespace() -> " "
                    else -> fold(c).take(1).ifEmpty { c }
                },
            )
        }
        orig = o.toString()
        f = folded.toString()
    }

    private fun cut(r: IntRange) {
        orig = orig.replaceRange(r, " ")
        f = f.replaceRange(r, " ")
    }

    private fun MatchResult.range(i: Int) = groups[i]!!.range
    private fun MatchResult.rest() = f.substring(range.last + 1)

    fun amount(): Double? {
        fun read(s: String, cents: String = "") =
            (if (cents != "" && '.' !in s) "$s.$cents" else s).replace(" ", "").toDoubleOrNull()?.takeIf { it > 0 && it < 1e9 }
        if (multipleRe.containsMatchIn(f)) return null
        eurosRe.find(f)?.let { m ->
            // « 20 € et 5 € », « 32 € 50 » : lequel, ou combien en tout ?
            if (brokenRe.containsMatchIn(m.rest()) || eurosRe.containsMatchIn(" " + m.rest())) return null
            read(m.groupValues[1], m.groupValues[3].ifEmpty { m.groupValues[2] })?.let { cut(m.range); return it }
        }
        centsRe.find(f)?.let { m -> read(m.groupValues[1])?.let { cut(m.range); return it / 100 } }
        val found = mutableListOf<IntRange>()
        var from = 0
        while (true) {
            val r = numberRe.find(f.substring(from))?.range(1) ?: break
            found += from + r.first..from + r.last
            from += r.last + 1 // l'espace qui suit peut ouvrir le nombre suivant
        }
        val n = found.singleOrNull() ?: return null
        if (countedRe.containsMatchIn(f.substring(0, n.first)) || unitRe.containsMatchIn(f.substring(n.last + 1))) return null // « ciné pour 4 », « 2 menus »
        return read(f.substring(n))?.also { cut(n) }
    }

    fun date(today: LocalDate): LocalDate? {
        if (otherDayRe.containsMatchIn(f)) return null
        fun at(y: Int, m: Int, d: Int) = try { LocalDate.of(y, m, d) } catch (_: DateTimeException) { null }
        fun past(day: String, month: Int, year: String): LocalDate? {
            if (year != "") return at(year.toInt() + if (year.length < 3) 2000 else 0, month, day.toInt())?.takeIf { it.year in 1970..2099 }
            return (0 until 8).firstNotNullOfOrNull { back -> at(today.year - back, month, day.toInt())?.takeIf { it <= today } } // huit ans : le 29 février d'avant 2100
        }
        val slash = { m: MatchResult -> past(m.groupValues[1], m.groupValues[2].toInt(), m.groupValues[3]) }
        val rules = listOf<Pair<Regex, (MatchResult) -> LocalDate?>>(
            nearRe to { m ->
                when (m.groupValues[1]) {
                    "hier", "yesterday" -> today.minusDays(1)
                    "ce" -> today.takeIf { m.groupValues[2] != "" } // « ce matin », pas « ce livre »
                    "aujourd'hui", "today" -> today
                    else -> today.minusDays(2)
                }
            },
            agoRe to { m ->
                val n = m.groupValues[1].let { it.toLongOrNull() ?: if (it == "deux") 2 else if (it == "trois") 3 else 1 }
                today.minusDays(if (m.groupValues[2] == "semaine") 7 * n else n)
            },
            longRe to { m ->
                when {
                    f.substring(0, m.range.first).endsWith(" de ") -> null // « lot de 6 mars »
                    shortYearRe.containsMatchIn(m.rest()) && eurosRe.containsMatchIn(f) -> null // « 40 € le 15 août 25 »
                    else -> past(m.groupValues[2], months.indexOf(m.groupValues[3]) % 12 + 1, m.groupValues[4])
                }
            },
            slashRe to slash,
            slashLeRe to slash,
            weekdayRe to { m ->
                val back = (today.dayOfWeek.value - 1 - weekdays.indexOf(m.groupValues[1]) % 7 + 7) % 7
                today.minusDays(if (back == 0) 7 else back.toLong()) // le jour même se dit « aujourd'hui »
            },
            dayRe to { m ->
                val d = m.groupValues[1].toInt()
                val rest = f.substring(m.range(1).last + 1).trim()
                if (d !in 1..31 || rest.startsWith("€") || rest.startsWith("euro")) null
                else generateSequence(today.withDayOfMonth(1)) { it.minusMonths(1) }.firstNotNullOf { at(it.year, it.monthValue, d)?.takeIf { v -> v <= today } }
            },
        )
        for ((re, read) in rules) {
            val m = re.find(f) ?: continue
            read(m)?.let { cut(m.range); return it }
        }
        return null
    }

    /** Le payeur (0 : pas dit) et les personnes concernées (nul : pas dit). */
    fun people(members: List<Member>, me: Long): Pair<Long, List<Long>?> {
        if (exceptRe.containsMatchIn(f)) return 0L to null
        val ids = members.groupBy { Phrase(it.name.trim()).f }.mapValues { it.value.singleOrNull()?.id ?: 0L }.toMutableMap() // deux du même nom : on ne choisit pas
        for (w in listOf("moi", "me")) ids.putIfAbsent(w, me)
        val names = ids.filter { it.key != "" && it.value != 0L }.keys.sortedByDescending { it.length } // « Jean-Paul » avant « Jean »
        if (names.isEmpty()) return 0L to null
        val who = names.joinToString("|", "(?:", ")") { Regex.escape(it) }
        // Une tournure finie par un nom suivi d'un mot inconnu (« pour Bob et Chloé ») est laissée entière.
        fun find(pat: String, endsWithName: Boolean): List<Long> {
            val m = Regex("(?:^|[ .])$pat(?:$|[ .;!?])").find(f) ?: return emptyList()
            if (endsWithName && !afterNameRe.containsMatchIn(m.rest())) return emptyList()
            return Regex(who).findAll(m.groupValues[1]).map { ids.getValue(it.value) }.toList().also { cut(m.range) }
        }
        val paid = "(?:paye|regle|avance)"
        val byThem = find("(?:(?:${paid}e?s?|paid) )?(?:par|by) ($who)", true)
        val theyPaid = find("($who) (?:a $paid|paid)", false)
        val payer = (byThem + theyPaid).firstOrNull() ?: 0L
        val list = "($who(?:(?: ?[.&+] ?| et | and )$who)*)"
        val owers = sortedSetOf<Long>()
        owers += find("(?:pour|for) $list", true)
        // « avec Bob » : le payeur en est ; sans payeur connu, la tournure reste dans le libellé.
        val with = if (payer != 0L) payer else me
        if (with != 0L) find("(?:avec|with) $list", true).takeIf { it.isNotEmpty() }?.let { owers += it + with }
        if (owers.isEmpty()) {
            find("(?:pour|avec|for|with) (tous|tout le monde|everyone)", false)
            return payer to null
        }
        return payer to owers.toList()
    }

    /** Ce qui reste, sans les petits mots des bords. */
    fun label(): String {
        while (true) {
            val r = (leadRe.find(f) ?: tailRe.find(f))?.range ?: break
            orig = orig.removeRange(r)
            f = f.removeRange(r)
        }
        val words = orig.split(" ").filter { it != "" }.joinToString(" ")
        if (words == "") return ""
        val first = words.codePointAt(0)
        return String(Character.toChars(Character.toUpperCase(first))) + words.substring(Character.charCount(first))
    }
}
