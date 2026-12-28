package dev.sylvain.ardoise

import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Test

/** Les cas inventés de calculs.json, écrits par le serveur (calculs_test.go) : l'appli doit trouver les mêmes résultats. */
class AccordServeurTest {
    private val file = JSONObject(javaClass.getResource("/calculs.json")!!.readText())

    private fun JSONArray.objects() = (0 until length()).map { getJSONObject(it) }
    private fun JSONArray.longs() = (0 until length()).map { getLong(it) }

    @Test fun soldesPlanEtDetail() = file.getJSONArray("cases").objects().forEachIndexed { n, c ->
        val expected = c.getJSONArray("members").objects()
        val members = expected.map { Member(it.getLong("id"), "p", it.getDouble("weight"), true) }
        val bills = c.getJSONArray("bills").objects().mapIndexed { i, b ->
            Bill(i + 1L, "x", "", b.getDouble("amount"), i.toLong(), b.getLong("payer"), b.getJSONArray("owers").longs(), b.getLong("category"), 0)
        }
        val bal = balances(members, bills)
        for (m in expected) {
            val id = m.getLong("id")
            assertEquals("cas $n, solde de $id", m.getLong("balance"), balanceCents(bal.getValue(id)))
            val d = balanceDetail(members, bills, id, -11)
            assertEquals("cas $n, détail de $id", m.getLong("balance"), toCents(d.balance))
            assertEquals("cas $n, lignes de $id", m.getLong("balance"), d.lines.sumOf { toCents(it.second) })
        }
        val plan = settlePlan(bal, members.map { it.id }).map { listOf(it.from, it.to, toCents(it.amount)) }
        val want = c.getJSONArray("plan").let { p -> (0 until p.length()).map { p.getJSONArray(it).longs() } }
        assertEquals("cas $n, plan", want, plan)
    }

    @Test fun pourcentages() = file.getJSONArray("percent").objects().forEachIndexed { n, c ->
        val pct = c.getJSONArray("pct").let { a -> (0 until a.length()).associate { it + 1L to a.getDouble(it) } }
        val members = pct.keys.map { Member(it, "p$it", 1.0, true) }
        val model = Bill(0, "x", "", c.getLong("total") / 100.0, 0, 1, pct.keys.toList(), 0, 0)
        val got = splitBills(model, Split.PERCENT, pct, members).associate { it.owerIds.single() to toCents(it.amount) }
        assertEquals("cas $n", c.getJSONArray("cents").longs(), members.map { got[it.id] ?: 0L })
    }

    @Test fun echeances() = file.getJSONArray("repeats").objects().forEachIndexed { n, c ->
        val zone = java.time.ZoneId.of("Europe/Paris")
        fun noon(d: java.time.LocalDate) = d.atTime(12, 0).atZone(zone).toEpochSecond()
        var b = Bill(1, "x", "", 1.0, noon(java.time.LocalDate.parse(c.getString("from"))), 1, listOf(1), 0, 0, repeat = c.getString("repeat"), repeatFreq = c.getLong("freq"))
        val want = c.getJSONArray("next").let { a -> (0 until a.length()).map { a.getString(it) } }
        val got = want.map {
            val next = nextRepeat(b, zone)!!
            // Le jour visé se garde d'une échéance à l'autre, comme sur le serveur.
            val day = maxOf(b.repeatDay, java.time.Instant.ofEpochSecond(b.timestamp).atZone(zone).dayOfMonth.toLong())
            b = b.copy(timestamp = noon(next), repeatDay = day)
            next.toString()
        }
        assertEquals("cas $n, ${c.getString("repeat")} depuis ${c.getString("from")}", want, got)
    }

    // Les chiffres de l'onglet Stats sont ceux de la page du site.
    @Test fun statistiques() = file.getJSONArray("stats").objects().forEachIndexed { n, c ->
        val zone = java.time.ZoneId.of("Europe/Paris")
        val today = java.time.LocalDate.parse(c.getString("today"))
        val month = java.time.YearMonth.from(today)
        val members = c.getJSONArray("members").objects().map { Member(it.getLong("id"), "p", it.getDouble("weight"), true) }
        val bills = c.getJSONArray("bills").objects().mapIndexed { i, b ->
            Bill(
                i + 1L, "x", "", b.getDouble("amount"), java.time.LocalDateTime.parse(b.getString("at")).atZone(zone).toEpochSecond(), b.getLong("payer"),
                b.getJSONArray("owers").longs(), b.getLong("category"), 0, deleted = b.getBoolean("deleted"),
                repeat = b.getString("repeat"), repeatFreq = b.getLong("freq"), repeatUntil = b.getString("until").ifEmpty { null },
            )
        }
        fun at(d: java.time.LocalDate) = d.atStartOfDay(zone).toEpochSecond()
        fun between(from: java.time.LocalDate, to: java.time.LocalDate) = stats(bills, at(from), at(to), -11)
        fun cents(o: JSONObject) = o.keys().asSequence().associate { it.toLong() to o.getLong(it) }
        fun same(label: String, want: JSONObject, got: Map<Long, Double>) {
            val expected = cents(want)
            for (id in expected.keys + got.keys) assertEquals("cas $n, $label $id", expected[id] ?: 0L, toCents(got[id] ?: 0.0))
        }
        fun period(label: String, got: Stats) = c.getJSONObject(label).let { want ->
            assertEquals("cas $n, $label, total", want.getLong("total"), toCents(got.total))
            same("$label, catégorie", want.getJSONObject("byCategory"), got.byCategory)
            same("$label, payé", want.getJSONObject("paid"), got.byPayer)
            same("$label, part", want.getJSONObject("share"), got.shares(members))
        }
        soFar(today, false).let { period("month", between(it.first, it.second)) }
        val year = soFar(today, true).let { between(it.first, it.second) }
        period("year", year)
        period("all", stats(bills, 0, Long.MAX_VALUE, -11))

        val last = sameLastYear(bills, today, zone, -11)
        val wanted = c.getJSONObject("lastYear")
        assertEquals("cas $n, l'an passé", wanted.getLong("total"), toCents(last.total))
        for ((id, v) in cents(wanted.getJSONObject("byCategory"))) assertEquals("cas $n, l'an passé, catégorie $id", v, toCents(last.byCategory[id] ?: 0.0))
        for ((id, v) in cents(wanted.getJSONObject("share"))) assertEquals("cas $n, l'an passé, part $id", v, toCents(last.shares(members).getValue(id)))
        val pct = change(year.total, last.total)?.takeIf { it != 0 }
        assertEquals("cas $n, écart", if (c.isNull("change")) null else c.getInt("change"), pct)

        val usual = usualMonth(bills, month, zone, -11)
        assertEquals("cas $n, habitude", if (c.isNull("usual")) null else c.getLong("usual"), usual?.let { toCents(it.total) })
        for ((id, v) in cents(c.getJSONObject("usualByCategory"))) assertEquals("cas $n, habitude $id", v, toCents(usual!!.byCategory.getValue(id)))

        val whole = between(month.atDay(1), month.plusMonths(1).atDay(1)).byCategory
        same("mois entier", c.getJSONObject("spent"), whole)
        val coming = upcoming(bills, today, zone)
        for ((id, cap) in cents(c.getJSONObject("caps"))) {
            val next = coming[id] ?: 0.0
            assertEquals("cas $n, à venir $id", cents(c.getJSONObject("coming"))[id] ?: 0L, if (next >= 0.005) toCents(next) else 0L)
            assertEquals("cas $n, dépassement $id", (cents(c.getJSONObject("spent"))[id] ?: 0L) > cap, overCap(whole[id] ?: 0.0, cap / 100.0))
        }
        assertEquals("cas $n, douze mois", c.getJSONArray("months").longs(), evolution(bills, today, zone, -11).map { toCents(it.second) })
    }

    // Le centime en trop va à la même personne que sur le site, quel que soit l'ordre où l'on a coché.
    @Test fun articlesDansLOrdreDesPersonnes() {
        val members = (1L..3).map { Member(it, "p$it", 1.0, true) }
        val bills = itemBills(Bill(0, "x", "", 10.0, 0, 1, emptyList(), 0, 0), listOf(Item("", 1000, listOf(3, 2, 1))), members)
        assertEquals(listOf(3.34, 3.33, 3.33), bills.map { it.amount })
    }

    // L'écran écrit un montant comme le site : 1,005 en binaire est un peu moins que 1,005.
    @Test fun montantsArrondisCommeLeSite() {
        java.util.Locale.setDefault(java.util.Locale.FRANCE)
        assertEquals("1,00", money(1.005, ""))
        assertEquals("-1,00", money(-1.005, ""))
        assertEquals("0,13", money(0.125, ""))
    }
}
