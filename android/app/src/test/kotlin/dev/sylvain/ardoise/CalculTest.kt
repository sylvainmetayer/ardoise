package dev.sylvain.ardoise

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import kotlin.math.abs

/** Les mêmes cas que calc_test.go du serveur : les deux calculs doivent rester d'accord. */
class CalculTest {
    @Test
    fun `une copie repart de zéro, sans les personnes désactivées`() {
        val src = Bill(7, "Courses", "note", 12.5, 100, 3, listOf(1, 2, 3), 4, 5, hasAttachment = true, repeat = "m", repeatUntil = "2030-01-01")
        assertEquals(Bill(0, "Courses", "", 12.5, 900, 1, listOf(1, 2), 4, 5, repeat = "n"), src.duplicate(setOf(1, 2), 1, 900))
        assertEquals(3L, src.duplicate(setOf(1, 2, 3), 1, 900).payerId)
    }

    @Test fun datesLibres() {
        val zone = java.time.ZoneId.of("Europe/Paris")
        fun at(d: String, h: Int = 0) = java.time.LocalDate.parse(d).atTime(h, 0).atZone(zone).toEpochSecond()
        // Les deux bornes sont comprises : le 10 à 23 h entre, le 11 à 0 h non.
        val (from, to) = freeRange("2026-12-05", "2026-12-10", zone)
        val f = Filter(from = from, to = to)
        fun b(t: Long) = Bill(1, "x", "", 1.0, t, 1, listOf(1), 0, 0)
        assertEquals(listOf(false, true, true, false), listOf(at("2026-12-04", 23), at("2026-12-05"), at("2026-12-10", 23), at("2026-12-11")).map { f.keeps(b(it)) })
        // Une seule borne suffit ; une date illisible compte pour absente.
        assertEquals(0L to Long.MAX_VALUE, freeRange("", "pas une date", zone))
        assertEquals(at("2026-12-05") to Long.MAX_VALUE, freeRange("2026-12-05", "", zone))
        assertEquals(0L to at("2026-12-11"), freeRange("", "2026-12-10", zone))
        // Ordre inversé : rien n'est gardé, comme sur le site.
        val (a, z) = freeRange("2026-12-10", "2026-12-05", zone)
        assertFalse(Filter(from = a, to = z).keeps(b(at("2026-12-07"))))
    }

    @Test fun totaux() {
        fun b(id: Long, amount: Double, t: Long, payer: Long, cat: Long, deleted: Boolean = false) = Bill(id, "x", "", amount, t, payer, listOf(1), cat, 0, deleted)
        val s = stats(listOf(b(1, 10.0, 100, 1, 5), b(2, 4.0, 150, 2, 5), b(3, 7.0, 150, 1, 0), b(4, 99.0, 50, 1, 5), b(5, 99.0, 150, 1, -11), b(6, 99.0, 150, 1, 5, true)), 100, 200, -11)
        assertEquals(21.0, s.total, 1e-9)
        assertEquals(mapOf(5L to 14.0, 0L to 7.0), s.byCategory)
        assertEquals(mapOf(1L to 17.0, 2L to 4.0), s.byPayer)
    }

    @Test fun depenseDejaSaisie() {
        val zone = java.time.ZoneId.of("Europe/Paris")
        val day = java.time.LocalDate.of(2026, 12, 10)
        fun b(id: Long, amount: Double, d: java.time.LocalDate, cat: Long = 0, deleted: Boolean = false) = Bill(id, "x", "", amount, d.atTime(12, 0).atZone(zone).toEpochSecond(), 1, listOf(1), cat, 0, deleted)
        val bills = listOf(b(1, 12.5, day), b(2, 12.5, day.minusDays(1)), b(3, 12.5, day.plusDays(2)), b(4, 12.51, day), b(5, 12.5, day, deleted = true), b(6, 12.5, day, cat = -11), b(7, 12.504, day.plusDays(1)))
        assertEquals(listOf(7L, 1L, 2L), similar(bills, 12.5, day, zone, -11).map { it.id })
        assertTrue(similar(bills, 99.0, day, zone, -11).isEmpty())
        // Le total d'un ticket découpé : ses parts préviennent aussi, sans avoir le montant du total (ni 0 pour tout le monde).
        val parts = listOf(b(8, 4.0, day).copy(ticketTotal = 12.5), b(9, 8.5, day).copy(ticketTotal = 12.5), b(10, 3.0, day).copy(ticketTotal = 20.0), b(11, 12.5, day.minusDays(3)).copy(ticketTotal = 12.5))
        assertEquals(listOf(8L, 9L), similar(parts, 12.5, day, zone, -11).map { it.id })
        assertTrue(similar(parts, 0.0, day, zone, -11).isEmpty())
    }

    @Test fun totalDuTicketAller_retour() {
        val b = Bill(1, "x", "", 4.0, 100, 1, listOf(1), 0, 0, ticketTotal = 12.5)
        assertEquals(12.5, parseBill(billJson(b)).ticketTotal, 0.0)
        assertEquals(0.0, parseBill(billJson(b.copy(ticketTotal = 0.0))).ticketTotal, 0.0)
        assertFalse(billJson(b.copy(ticketTotal = 0.0)).has("ticket_total"))
    }

    @Test fun categoriesDesStats() {
        fun b(cat: Long, deleted: Boolean = false) = Bill(1, "x", "", 1.0, 1, 1, listOf(1), cat, 0, deleted)
        val cats = listOf(Label(7, "Courses"), Label(5, "Sport"), Label(6, "Vide"), Label(8, "Jetée"))
        assertEquals(listOf(7L, 5L, 0L), usedCategories(listOf(b(0), b(5), b(7), b(-11), b(8, true)), cats, -11))
        assertEquals(emptyList<Long>(), usedCategories(listOf(b(-11)), cats, -11))
    }

    @Test fun evolutionSur12Mois() {
        val zone = java.time.ZoneId.of("Europe/Paris")
        fun t(y: Int, m: Int, d: Int) = java.time.LocalDate.of(y, m, d).atStartOfDay(zone).toEpochSecond()
        fun b(id: Long, amount: Double, t: Long, cat: Long = 5, deleted: Boolean = false) = Bill(id, "x", "", amount, t, 1, listOf(1), cat, 0, deleted)
        val bills = listOf(
            b(1, 10.0, t(2026, 12, 1)), b(2, 5.0, t(2026, 12, 15)), // décembre
            b(3, 7.0, t(2026, 1, 31)), // janvier, juste dans la fenêtre : la frontière tombe à minuit locale
            b(4, 99.0, t(2025, 12, 31)), // trop ancienne
            b(5, 99.0, t(2027, 1, 1)), // future
            b(6, 99.0, t(2026, 12, 2), cat = -11), // remboursement
            b(7, 99.0, t(2026, 12, 2), deleted = true),
            b(8, 3.0, t(2026, 2, 1)),
        )
        val e = evolution(bills, java.time.LocalDate.of(2026, 12, 20), zone, -11)
        assertEquals(12, e.size)
        assertEquals(java.time.YearMonth.of(2026, 1), e.first().first)
        assertEquals(java.time.YearMonth.of(2026, 12), e.last().first)
        assertEquals(15.0, e.last().second, 1e-9)
        assertEquals(7.0, e.first().second, 1e-9)
        assertEquals(3.0, e[1].second, 1e-9)
        assertEquals(0.0, e[5].second, 1e-9) // un mois vide reste dans la liste
        assertEquals(25.0, e.sumOf { it.second }, 1e-9)
        // Changement d'année : en février 2027, la fenêtre va de mars 2026 à février 2027.
        val f = evolution(bills, java.time.LocalDate.of(2027, 2, 3), zone, -11)
        assertEquals(java.time.YearMonth.of(2026, 3), f.first().first)
        assertEquals(java.time.YearMonth.of(2027, 1), f[10].first)
        assertEquals(99.0, f[10].second, 1e-9)
        assertEquals(15.0, f[9].second, 1e-9)
    }

    @Test fun partDeChacun() {
        fun b(id: Long, amount: Double, t: Long, payer: Long, owers: List<Long>, cat: Long = 5) = Bill(id, "x", "", amount, t, payer, owers, cat, 0)
        val members = listOf(Member(1, "A", 1.0, true), Member(2, "B", 0.5, true))
        val s = stats(listOf(b(1, 30.0, 10, 1, listOf(1, 2)), b(2, 6.0, 11, 2, listOf(2)), b(3, 99.0, 12, 2, listOf(1), cat = -11), b(4, 99.0, 20, 1, listOf(2))), 0, 20, -11)
        assertEquals(36.0, s.total, 1e-9) // ni le remboursement, ni la dépense d'après la période
        assertEquals(20.0, s.shares(members).getValue(1), 1e-9) // deux tiers de 30 : le poids compte
        assertEquals(16.0, s.shares(members).getValue(2), 1e-9)
    }

    @Test fun modificationEnMasse() {
        fun b(id: Long, payer: Long, cat: Long, mode: Long) = Bill(id, "x", "", 1.0, 0, payer, listOf(1, 2), cat, mode)
        val bills = listOf(b(1, 1, 5, 0), b(2, 1, 7, 3), b(3, 2, -11, 0))
        // Seules les dépenses qui changent reviennent ; le remboursement garde sa catégorie et son payeur.
        assertEquals(listOf(b(1, 1, 7, 0)), bulkChange(bills, -11, 7, null, null))
        assertEquals(listOf(b(1, 2, 5, 0), b(2, 2, 7, 3)), bulkChange(bills, -11, null, null, 2))
        assertEquals(listOf(b(1, 1, 5, 3), b(3, 2, -11, 3)), bulkChange(bills, -11, null, 3, null))
        assertEquals(listOf(b(2, 1, 0, 3)), bulkChange(bills.drop(1), -11, 0, null, null))
    }

    @Test fun recherche() {
        val text = fold("Restó du midi Zoé Courses")
        assertTrue(found("resto zoe", text))
        assertTrue(found("", text))
        assertFalse(found("resto yann", text))
        assertTrue(found("12,50", fold("Pain 12.50")))
    }

    @Test fun parts() {
        val members = listOf(Member(1, "a", 1.0, true), Member(2, "b", 2.0, true), Member(3, "c", 0.0, true))
        val s = shares(members, Bill(1, "x", "", 12.0, 0, 1, listOf(1, 2, 9), 0, 0))
        assertEquals(mapOf(1L to 4.0, 2L to 8.0), s)
        // Les mêmes parts que le calcul des soldes : payeur hors de la dépense, chacun doit sa part.
        val bill = Bill(1, "x", "", 10.0, 0, 9, listOf(1, 2, 3), 0, 0)
        val bal = balances(members, listOf(bill))
        shares(members, bill).forEach { (id, part) -> assertEquals(-part, bal.getValue(id), 1e-9) }
    }

    private fun m(id: Long, w: Double) = Member(id, "m$id", w, true)
    private fun b(amount: Double, payer: Long, vararg owers: Long) = Bill(0, "x", "", amount, 0, payer, owers.toList(), 0, 0)

    @Test fun soldes() {
        val got = balances(
            listOf(m(1, 1.0), m(2, 2.0), m(3, 0.0)),
            listOf(b(40.0, 1, 1, 2, 3), b(9.0, 2, 1, 99), b(5.0, 99, 3)),
        )
        assertEquals(mapOf(1L to 40.0 - 10 - 9, 2L to 9.0 - 20, 3L to -10.0 - 5), got.mapValues { Math.round(it.value * 1e9) / 1e9 })
    }

    @Test fun tiersNonArrondis() {
        val got = balances(listOf(m(1, 1.0), m(2, 1.0), m(3, 1.0)), listOf(b(10.0, 1, 1, 2, 3)))
        assertTrue(abs(got.values.sum()) < 1e-9)
        assertEquals(-10.0 / 3, got.getValue(2), 1e-9)
    }

    @Test fun plan() {
        val got = settle(mapOf(1L to 50.0, 2L to 10.0, 3L to -45.0, 4L to -15.0), listOf(1, 2, 3, 4))
        assertEquals(listOf(Transfer(3, 1, 45.0), Transfer(4, 2, 10.0), Transfer(4, 1, 5.0)), got)
        assertTrue(settle(mapOf(1L to 0.0, 2L to 0.0), listOf(1, 2)).isEmpty())
    }

    @Test fun planAEgalite() {
        // À égalité, Cospend prend le dernier créditeur et le dernier débiteur de la liste.
        val got = settle(mapOf(1L to 10.0, 2L to 10.0, 3L to -10.0, 4L to -10.0), listOf(1, 2, 3, 4))
        assertEquals(listOf(Transfer(3, 2, 10.0), Transfer(4, 1, 10.0)), got)
    }

    @Test fun montantPasTouche() {
        // Un import peut porter un montant que le formulaire refuserait : le reste de la dépense se modifie quand même.
        for (v in listOf(-31.0, 10.333, 0.0)) assertEquals(v, editedAmount(amountText(v), v)!!, 0.0)
        assertEquals(null, editedAmount("-12,00", -31.0)) // un nouveau montant reste positif
        assertEquals(12.0, editedAmount("12", -31.0)!!, 0.0)
        assertEquals(null, editedAmount("", null))
    }

    @Test fun montants() {
        assertEquals(12.5, parseAmount(" 12,50 ")!!, 0.0)
        assertEquals(0.34, parseAmount("0.335")!!, 1e-9)
        for (bad in listOf("", "0", "-3", "abc", "1e12", "5-8", "3+", "2**3", "1/0", "0/0")) assertEquals(bad, null, parseAmount(bad))
        assertEquals(20.5, parseAmount("12,50+8")!!, 1e-9)
        assertEquals(15.0, parseAmount("45 ÷ 3")!!, 1e-9)
        assertEquals(14.0, parseAmount("2+3×4")!!, 1e-9) // les produits d'abord
        assertEquals(6.67, parseAmount("20/3")!!, 1e-9)
        // Une moitié exacte de centime monte, comme sur le site : 1/8 = 0,125 donne 0,13 et non 0,12.
        assertEquals(0.13, parseAmount("1/8")!!, 1e-9)
        assertEquals(0.63, parseAmount("5/8")!!, 1e-9)
        assertEquals(1.5, parseAmount("10−8,5")!!, 1e-9)
        java.util.Locale.setDefault(java.util.Locale.FRANCE)
        assertEquals("0,00\u00A0€", money(-0.001, "€"))
        assertEquals("-3,50", money(-3.5, ""))
    }

    @Test fun planSansMiettes() {
        val bal = balances(listOf(m(1, 1.0), m(2, 1.0), m(3, 1.0)), listOf(b(10.0, 1, 1, 2, 3)))
        assertEquals(listOf(Transfer(2, 1, 3.33), Transfer(3, 1, 3.33)), settlePlan(bal, listOf(1, 2, 3)).sortedBy { it.from })
        // Une moitié exacte de centime va vers zéro dans le plan et dans les soldes : après 0,12, plus personne ne doit rien.
        assertEquals(listOf(Transfer(2, 1, 0.12)), settlePlan(mapOf(1L to 0.125, 2L to -0.125), listOf(1, 2)))
        assertEquals("+0,12" to "-0,12", signed(0.125, "") to signed(-0.125, ""))
        assertEquals("0,00", signed(0.005, ""))
    }

    @Test fun filtres() {
        val b = Bill(1, "Courses", "", 10.0, 1000, 1, listOf(2, 3), 5, 7)
        assertEquals(false, Filter().active)
        assertEquals(true, Filter().keeps(b))
        assertEquals(true, Filter(category = 5, mode = 7, person = 3, from = 1000, to = 1001).keeps(b))
        assertEquals(true, Filter(person = 1).keeps(b)) // le payeur compte aussi
        for (f in listOf(Filter(category = 0), Filter(mode = 0), Filter(person = 4), Filter(from = 1001), Filter(to = 1000))) {
            assertEquals(f.toString(), false, f.keeps(b))
        }
    }

    @Test fun lignesDesStatsEtListeFiltree() {
        fun b(id: Long, amount: Double, t: Long, cat: Long) = Bill(id, "x", "", amount, t, 1, listOf(1), cat, 0)
        val bills = listOf(b(1, 10.5, 100, 5), b(2, 4.25, 199, 5), b(3, 7.0, 150, 0), b(4, 99.0, 99, 5), b(5, 99.0, 200, 5), b(6, 99.0, 150, -11))
        val s = stats(bills, 100, 200, -11)
        for ((cat, amount) in s.byCategory) { // la liste ouverte depuis une ligne donne le même total que la ligne
            val f = Filter(category = cat, from = 100, to = 200)
            assertEquals(amount, bills.filter { f.keeps(it) }.sumOf { it.amount }, 1e-9)
        }
        assertEquals(setOf(5L, 0L), s.byCategory.keys)
    }

    @Test fun detailDuSolde() {
        val ms = listOf(Member(1, "A", 1.0, true), Member(2, "B", 2.0, true), Member(3, "C", 1.0, true))
        // Des tiers qui ne tombent pas juste, un remboursement, une personne disparue (9) parmi les bénéficiaires.
        val bills = (1L..7).map { Bill(it, "x", "", 10.0, it, 1, listOf(1, 2), 0, 0) } +
            Bill(8, "Rbt", "", 5.0, 8, 3, listOf(1), -11, 0) + Bill(9, "Y", "", 9.0, 9, 3, listOf(3, 9), 0, 0)
        val bal = balances(ms, bills)
        for (m in ms) {
            val d = balanceDetail(ms, bills, m.id, -11)
            assertEquals(roundBalance(bal.getValue(m.id)), d.balance, 1e-9)
            assertEquals(d.balance, d.lines.sumOf { Math.round(it.second * 100) } / 100.0, 1e-9) // la somme des lignes écrites est le solde écrit
            assertEquals(d.balance, d.paid - d.share + d.given - d.received, 1e-9)
        }
        // Des demi-centimes : le détail écrit le même solde que l'onglet Soldes.
        val two = ms.take(2).map { it.copy(weight = 1.0) }
        val odd = (0L..24).map { Bill(it + 1, "x", "", (1001 + it * 346) / 100.0, it, 1 + it % 2, listOf(1, 2), 0, 0) }
        for (n in 1..odd.size) for (m in two) {
            val d = balanceDetail(two, odd.take(n), m.id, -11)
            assertEquals(signed(balances(two, odd.take(n)).getValue(m.id), ""), signed(d.balance, ""))
            assertEquals(d.balance, d.lines.sumOf { Math.round(it.second * 100) } / 100.0, 1e-9)
        }
        val a = balanceDetail(ms, bills, 1, -11)
        assertEquals((8L downTo 1L).toList(), a.lines.map { it.first.id }) // du plus récent au plus ancien
        assertEquals(70.0, a.paid, 1e-9)
        assertEquals(5.0, a.received, 1e-9)
    }

    @Test fun exportCsv() {
        val d = ProjectData(
            Project("p", "Projet", false), listOf(Member(1, "Alice", 1.0, true), Member(2, "Bob, dit \"B\"", 1.0, true)),
            listOf(Label(5, "Courses")), listOf(Label(7, "Carte")), 9, emptyList(), emptyList(), emptySet(), 0, true,
        )
        val bills = listOf(
            Bill(1, "=SOMME(A1)", "ligne 1\nligne 2", 12.5, 0, 1, listOf(1, 2), 5, 7),
            Bill(2, "Alice → Bob", "", 3.0, 86_400, 1, listOf(2), 9, 0),
        )
        assertEquals(
            "tête\n" +
                "1970-01-01,'=SOMME(A1),12.50,Alice,\"Alice, Bob, dit \"\"B\"\"\",Courses,Carte,\"ligne 1\nligne 2\"\n" +
                "1970-01-02,Alice → Bob,3.00,Alice,\"Bob, dit \"\"B\"\"\",Remboursement,,\n",
            csv("tête", d, bills, "Remboursement", java.time.ZoneOffset.UTC),
        )
    }

    @Test fun articles() {
        java.util.Locale.setDefault(java.util.Locale.FRANCE)
        val members = listOf(Member(1, "Alice", 1.0, true), Member(2, "Bob", 1.0, true), Member(3, "Chloé", 1.0, true))
        // 10,00 à trois : le centime de reste va à la première.
        assertEquals(mapOf(1L to 334L, 2L to 333L, 3L to 333L), Item("", 1000, listOf(1, 2, 3)).parts())
        val model = Bill(0, "Courses", "ticket", 0.0, 1000, 2, listOf(1, 2, 3), 5, 7, repeat = "n")
        val got = itemBills(model, listOf(Item("Pain", 250, listOf(1)), Item(" Vin ", 1000, listOf(1, 2, 2)), Item("", 100, listOf(2))), members)
        assertEquals(
            listOf(
                model.copy(what = "Courses (Alice)", comment = "ticket\nPain 2,50, Vin 5,00", amount = 7.5, owerIds = listOf(1), ticketTotal = 13.5),
                model.copy(what = "Courses (Bob)", comment = "ticket\nVin 5,00", amount = 6.0, owerIds = listOf(2), ticketTotal = 13.5),
            ),
            got,
        )
        // Le total des dépenses est celui du ticket, au centime.
        assertEquals(1350, got.sumOf { Math.round(it.amount * 100) })
        // Une seule personne : une seule dépense, sans total à retenir.
        assertEquals(0.0, itemBills(model, listOf(Item("", 100, listOf(3))), members)[0].ticketTotal, 0.0)
        assertEquals(300, itemBills(model.copy(what = "x".repeat(300)), listOf(Item("", 100, listOf(3))), members)[0].what.length)
    }

    // Mêmes cas que TestNextRepeat, TestMonthlyCost et TestRepeatsPage du serveur (extras_test.go, petites_test.go).
    private val paris = java.time.ZoneId.of("Europe/Paris")
    private fun at(day: String) = java.time.LocalDate.parse(day).atTime(12, 0).atZone(paris).toEpochSecond()
    private fun rep(repeat: String?, from: String = "2026-12-10", freq: Long = 1, amount: Double = 100.0, id: Long = 1, cat: Long = 0, until: String? = null, deleted: Boolean = false) =
        Bill(id, "x", "", amount, at(from), 1, listOf(1), cat, 0, deleted, repeat = repeat, repeatUntil = until, repeatFreq = freq)

    @Test fun prochaineRepetition() {
        for ((repeat, from, want) in listOf(
            Triple("d", "2026-12-31", "2027-01-01"), Triple("w", "2026-12-10", "2026-12-17"), Triple("b", "2026-12-10", "2026-12-24"),
            Triple("s", "2026-12-03", "2026-12-15"), Triple("s", "2026-12-15", "2027-01-01"), Triple("m", "2026-01-31", "2026-02-28"),
            Triple("m", "2026-12-10", "2027-01-10"), Triple("y", "2024-02-29", "2025-02-28"),
        )) assertEquals("$repeat depuis $from", java.time.LocalDate.parse(want), nextRepeat(rep(repeat, from), paris))
        assertEquals(java.time.LocalDate.parse("2027-03-10"), nextRepeat(rep("m", freq = 3), paris))
        assertEquals(java.time.LocalDate.parse("2026-12-24"), nextRepeat(rep("d", freq = 14), paris))
        assertEquals(java.time.LocalDate.parse("2028-12-10"), nextRepeat(rep("y", freq = 2), paris))
        assertEquals(java.time.LocalDate.parse("2027-01-01"), nextRepeat(rep("s", "2026-12-20", 5), paris)) // « s » ignore le pas
        assertNull(nextRepeat(rep("n"), paris))
        assertNull(nextRepeat(rep(null), paris))
    }

    @Test fun coutParMois() {
        val month = 365.25 / 12
        for ((repeat, freq, want) in listOf(
            Triple("m", 1L, 100.0), Triple("m", 3L, 100.0 / 3), Triple("y", 1L, 100.0 / 12), Triple("y", 2L, 100.0 / 24), Triple("w", 1L, 100 * month / 7),
            Triple("w", 2L, 100 * month / 14), Triple("d", 1L, 100 * month), Triple("b", 5L, 100 * month / 14), Triple("s", 5L, 200.0), Triple("n", 1L, 0.0), Triple("m", 0L, 100.0),
        )) assertEquals("$repeat pas $freq", want, monthlyCost(rep(repeat, freq = freq)), 1e-9)
    }

    @Test fun listeDesRepetees() {
        val bills = listOf(
            rep("m", "2026-12-01", amount = 600.0, id = 1), // la plus proche : le 1er janvier
            rep("m", "2026-12-10", amount = 50.0, id = 2, freq = 3, cat = -11), // remboursement : listé, hors du total
            rep("m", "2026-12-05", id = 3, until = "2026-12-20"), // finie : la suite tombe après la fin
            rep("m", "2026-12-06", id = 4, until = "2027-01-06"), // la fin tombe le jour même : encore en cours
            rep("m", id = 5, deleted = true), // corbeille
            rep("n", id = 6), rep(null, id = 7),
        )
        val rows = repeats(bills, paris)
        assertEquals(listOf(1L, 4L, 2L), rows.map { it.bill.id })
        assertEquals(java.time.LocalDate.parse("2027-01-06"), rows[1].next)
        assertEquals(java.time.LocalDate.parse("2027-03-10"), rows[2].next)
        assertEquals(700.0, monthlyTotal(rows, -11), 1e-9) // 600 + 100, sans les 50 remboursés
    }

    @Test
    fun dateSautee() {
        val b = rep("w", "2026-12-10")
        for ((skip, want) in mapOf("" to "2026-12-17", "2026-12-17" to "2026-12-24", "2026-12-25" to "2026-12-31", "2026-12-01" to "2026-12-17"))
            assertEquals(want, nextRepeat(b.copy(repeatSkip = skip), paris).toString())
    }

    @Test
    fun sortieDesArchives() {
        val b = rep("m", "2026-01-31")
        for ((resume, want) in mapOf("" to "2026-02-28", "2026-06-10" to "2026-06-30", "2026-06-30" to "2026-06-30"))
            assertEquals(want, nextRepeat(b.copy(repeatResume = resume), paris).toString())
        assertEquals("2026-07-31", nextRepeat(b.copy(repeatResume = "2026-06-10", repeatSkip = "2026-06-30"), paris).toString())
    }

    @Test
    fun le31RevientApresFevrier() {
        assertEquals("2027-02-28", nextRepeat(rep("m", "2027-01-31"), paris).toString())
        assertEquals("2027-03-31", nextRepeat(rep("m", "2027-02-28").copy(repeatDay = 31), paris).toString())
        assertEquals("2027-03-28", nextRepeat(rep("m", "2027-02-28"), paris).toString()) // un vrai 28 reste un 28
        assertEquals("2027-03-31", nextRepeat(rep("m", "2027-01-31").copy(repeatSkip = "2027-02-28"), paris).toString())
        assertEquals("2028-02-29", nextRepeat(rep("y", "2027-02-28").copy(repeatDay = 29), paris).toString())
    }

    @Test
    fun aVenirCeMois() {
        val today = java.time.LocalDate.parse("2026-12-15")
        val bills = listOf(
            rep("w", "2026-12-10", amount = 10.0, id = 1), // le 17, le 24 et le 31
            rep("m", "2026-11-20", amount = 5.0, id = 2), // le 20
            rep("m", "2026-12-05", amount = 99.0, id = 3), // en janvier
            rep("w", "2026-12-10", amount = 1.0, id = 4, until = "2026-12-17", cat = 7), // le 17 seulement
            rep("d", "2026-12-10", amount = 99.0, id = 5, deleted = true),
        )
        val out = upcoming(bills, today, paris)
        assertEquals(35.0, out[bills[0].categoryId]!!, 1e-9)
        assertEquals(1.0, out[7L]!!, 1e-9)
        assertEquals(2, out.size)
    }

    @Test
    fun moisHabituel() {
        val month = java.time.YearMonth.parse("2026-12")
        val bills = listOf(
            rep("n", "2026-08-31", amount = 500.0), // premier mois du projet : hors moyenne
            rep("n", "2026-09-01", amount = 30.0, cat = 1), rep("n", "2026-11-30", amount = 60.0, cat = 1),
            rep("n", "2026-10-10", amount = 9.0, cat = 2), rep("n", "2026-10-10", amount = 99.0, cat = -11), // remboursement
            rep("n", "2026-12-01", amount = 99.0, cat = 1), // le mois montré
        )
        val u = usualMonth(bills, month, paris, -11)!!
        assertEquals(33.0, u.total, 1e-9)
        assertEquals(30.0, u.byCategory[1L]!!, 1e-9)
        assertNull(usualMonth(bills, month.minusMonths(1), paris, -11)) // deux mois entiers seulement
    }

    private val trois = listOf(Member(1, "Alice", 1.0, true), Member(2, "Bruno", 1.0, true), Member(3, "Chloé", 1.0, true))
    private fun saisie(amount: Double) = Bill(0, "Resto", "note", amount, 100, 1, listOf(1, 2, 3), 4, 0)
    private fun centimes(bills: List<Bill>) = bills.sumOf { Math.round(it.amount * 100) }

    @Test fun montantsALaMain() {
        val parts = mapOf(1L to 10.10, 2L to 20.20)
        assertTrue(splitValid(Split.AMOUNTS, 30.30, parts))
        assertFalse(splitValid(Split.AMOUNTS, 30.31, parts))
        val out = splitBills(saisie(30.30), Split.AMOUNTS, parts, trois)
        assertEquals(listOf("Resto (Alice)", "Resto (Bruno)"), out.map { it.what })
        assertEquals(listOf(listOf(1L), listOf(2L)), out.map { it.owerIds })
        assertEquals(3030L, centimes(out))
        assertEquals(30.30, out[0].ticketTotal, 0.0)
    }

    @Test fun partsPersoLeResteEstPartage() {
        val out = splitBills(saisie(50.0), Split.PERSONAL, mapOf(2L to 12.5), trois)
        assertEquals(listOf("Resto (Bruno)", "Resto"), out.map { it.what })
        assertEquals(listOf(1L, 2L, 3L), out[1].owerIds)
        assertEquals(5000L, centimes(out))
        assertFalse(splitValid(Split.PERSONAL, 10.0, mapOf(2L to 12.5)))
        // Aucune part perso : une dépense ordinaire.
        assertEquals(listOf(saisie(50.0)), splitBills(saisie(50.0), Split.PERSONAL, emptyMap(), trois))
    }

    @Test fun pourcentagesAuCentime() {
        val tiers = mapOf(1L to 33.33, 2L to 33.33, 3L to 33.33)
        assertTrue(splitValid(Split.PERCENT, 100.0, tiers))
        assertFalse(splitValid(Split.PERCENT, 100.0, mapOf(1L to 99.0)))
        // Comme le serveur : le centime qui manque va au plus gros pourcentage, au premier à égalité.
        assertEquals(listOf(33.34, 33.33, 33.33), splitBills(saisie(100.0), Split.PERCENT, tiers, trois).map { it.amount })
        for (total in listOf(0.01, 0.05, 10.0, 99.99, 1234.57)) assertEquals(Math.round(total * 100), centimes(splitBills(saisie(total), Split.PERCENT, tiers, trois)))
    }

    @Test fun statistiquesDeLecture() {
        val zone = java.time.ZoneId.of("Europe/Paris")
        fun at(d: String) = java.time.LocalDate.parse(d).atTime(12, 0).atZone(zone).toEpochSecond()
        fun b(id: Long, amount: Double, d: String, mode: Long = 0) = Bill(id, "x", "", amount, at(d), 1, listOf(1), 0, mode)
        val bills = listOf(b(1, 5.0, "2027-02-28", 7), b(2, 9.0, "2027-03-01"), b(3, 2.0, "2027-01-01", 99), b(4, 100.0, "2026-12-31"))
        // Le 29 février : l'an passé s'arrête au 28, et ne prend rien de l'année d'avant.
        assertEquals(7.0, sameLastYear(bills, java.time.LocalDate.parse("2028-02-29"), zone, -11).total, 1e-9)
        assertEquals(listOf(4L, 2L, 1L, 3L), biggest(bills).map { it.id })
        assertEquals(listOf(0L to 111.0, 7L to 5.0), byMode(bills, listOf(Label(7, "Carte"))))
        assertEquals(50, change(15.0, 10.0))
        assertEquals(-13, change(7.0, 8.0))
        assertEquals(13, change(9.0, 8.0))
        assertNull(change(15.0, 0.0))
    }

    @Test fun totalDesSoldes() {
        fun p(balance: Double?, currency: String = "€", archived: Boolean = false) = Project("$balance$currency$archived", "P", archived, currency, balance = balance)
        assertEquals(mapOf("€" to 0.3, "CHF" to -4.0), totalBalances(listOf(p(0.1), p(0.2), p(null), p(8.0, archived = true), p(-4.0, "CHF"))))
        assertTrue(totalBalances(listOf(p(null))).isEmpty())
    }

    @Test fun categorieDeLaDerniereFois() {
        fun b(id: Long, what: String, t: Long, cat: Long, deleted: Boolean = false) = Bill(id, what, "", 1.0, t, 1, listOf(1), cat, 0, deleted)
        val bills = listOf(b(1, "Café", 100, 4), b(2, "cafe (Alice)", 200, 5), b(3, "Café", 300, 6, deleted = true), b(4, "Café", 400, -11))
        assertEquals(5L, lastCategory(bills, trois, " CAFÉ "))
        assertEquals(0L, lastCategory(bills, trois, "Thé"))
        assertEquals(0L, lastCategory(bills, trois, ""))
    }

    // « Ce mois-ci » et « Cette année » s'arrêtent à aujourd'hui, comme le site.
    @Test fun cesPeriodesSArretentAAujourdhui() {
        val today = java.time.LocalDate.parse("2026-12-15")
        assertEquals(java.time.LocalDate.parse("2026-12-01") to java.time.LocalDate.parse("2026-12-16"), soFar(today, false))
        assertEquals(java.time.LocalDate.parse("2026-01-01") to java.time.LocalDate.parse("2026-12-16"), soFar(today, true))
    }

    @Test fun plafonds() {
        assertEquals(false, overCap(0.1 + 0.2, 0.3))
        assertEquals(true, overCap(0.31, 0.3))
        assertEquals(1.0, budgetPart(0.01, 0.0), 0.0) // un plafond à zéro est atteint à la moindre dépense
        assertEquals(0.0, budgetPart(0.0, 0.0), 0.0)
    }
}
