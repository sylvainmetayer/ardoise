package dev.sylvain.ardoise

import org.junit.Assert.assertEquals
import org.junit.Test

class TicketTest {
    // Un total de remises, d'articles ou de TVA n'est pas le total à payer : il ne ferme pas la lecture avec le mauvais montant.
    @Test fun totauxAnnexes() {
        val remises = ticketItems(listOf("PIZZA  12,50", "CAFE  2,00", "TOTAL REMISES  2,00", "TOTAL A PAYER  12,50"))
        assertEquals(listOf("PIZZA" to "12.50", "CAFE" to "2.00"), remises.items)
        assertEquals("12.50", remises.total)
        val articles = ticketItems(listOf("PIZZA  12,50", "TOTAL ARTICLES  3", "TOTAL  12,50"))
        assertEquals("12.50", articles.total)
        assertEquals("12.50", ticketItems(listOf("PIZZA  12,50", "Total des remises  1,00", "Total TVA  2,08", "TOTAL  12,50")).total)
    }

    // Les milliers rangés par une espace (ou une insécable) : « 1 234,56 » vaut 1234,56, pas 234,56 sous le libellé « … 1 ».
    @Test fun milliersALEspace() {
        val t = ticketItems(listOf("TELE  1 234,56 €", "VELO  12\u202f345,00", "PIZZA 4  125,00", "TOTAL  13\u00a0704,56"))
        assertEquals(listOf("TELE" to "1234.56", "VELO" to "12345.00", "PIZZA 4" to "125.00"), t.items)
        assertEquals("13704.56", t.total)
    }

    // « 3 x 2.50 » est le prix à l'unité de la ligne d'avant, pas un article « 3 x ».
    @Test fun prixALUnite() {
        val t = ticketItems(listOf("PIZZA  12,50", "3 x 2.50", "CAFE  1,00", "TOTAL  13,50"))
        assertEquals(listOf("PIZZA" to "12.50", "CAFE" to "1.00"), t.items)
        assertEquals(listOf("PIZZA" to "12.50", "3 x 2,50" to "7.50"), ticketItems(listOf("PIZZA  12,50", "3 x 2,50  7,50")).items)
    }

    @Test fun lignesEtArticles() {
        // Deux lignes penchées (pente 0,2) : libellé à gauche, prix à droite, 40 points plus bas pour la seconde.
        fun w(x: Float, y: Float, t: String) = Word(x, y + 0.2f * x, 0.98f, 0.196f, 20f, t)
        val lines = ticketLines(listOf(w(700f, 40f, "7,60 A."), w(100f, 0f, "2 CREPE"), w(100f, 40f, "CHOCOLAT"), w(700f, 0f, "8,00"), w(100f, 80f, "@"), w(700f, 80f, "3,80"), w(100f, 120f, "TOTAL:"), w(700f, 120f, "15,60"), w(100f, 160f, "Carte"), w(700f, 160f, "15,60")))
        assertEquals(listOf("2 CREPE  8,00", "CHOCOLAT  7,60 A.", "@  3,80", "TOTAL:  15,60", "Carte  15,60"), lines)
        val ticket = ticketItems(lines)
        assertEquals(listOf("2 CREPE" to "8.00", "CHOCOLAT" to "7.60"), ticket.items)
        assertEquals("15.60", ticket.total)
        // Ni la ligne à zéro ni la remise ne sont des articles ; un total sans prix arrête quand même la lecture.
        val sans = ticketItems(listOf("1 SUR PLACE  0,00", "CAFE  1,50", "REMISE  -0,50", "TOTAL", "Carte  1,00"))
        assertEquals(listOf("CAFE" to "1.50"), sans.items)
        assertEquals(null, sans.total)
        // Ni téléphone ni date ne sont des prix ; un libellé peut finir par un chiffre ; sous-total, hors taxes et
        // TVA ne sont ni des articles ni le total ; les milliers sont rangés par un point.
        val t = ticketItems(listOf("Tel 01.23.45.67.89", "Le 12.05.26", "PIZZA 4  12,50", "COCA 0,33  2,50 EUR", "REMISE - 1,00", "SOUS-TOTAL  14,00", "TELE  1.234,56 €", "Total H.T. :  1040,47", "TVA 20%  208,09", "TOTAL TTC  1248,56"))
        assertEquals(listOf("PIZZA 4" to "12.50", "COCA 0,33" to "2.50", "TELE" to "1234.56"), t.items)
        assertEquals("1248.56", t.total)
        // Un mot court (une quantité) lu de travers ne casse pas sa ligne : l'angle de la photo le remplace.
        val q = ticketLines(listOf(Word(50f, 100f, 0.9f, 0.43f, 20f, "1", 12f), Word(300f, 100f, 1f, 0f, 20f, "CAFE", 200f), Word(700f, 100f, 1f, 0f, 20f, "1,50", 90f), Word(300f, 140f, 1f, 0f, 20f, "THE", 150f), Word(700f, 140f, 1f, 0f, 20f, "2,00", 90f)))
        assertEquals(listOf("1  CAFE  1,50", "THE  2,00"), q)
        // L'enseigne : ni le slogan chiffré, ni l'adresse, ni le téléphone ; la date : ni la fin de garantie ni une date trop vieille.
        val jour = java.time.LocalDate.of(2026, 12, 13)
        val haut = listOf("***", "CAFE DU PORT", "12 rue des Lilas", "33000 BORDEAUX", "Tel 05.56.00.00.00", "Garantie jusqu'au 12/12/2028", "Le 03/01/2024", "12.12.26  14:32", "CAFE  1,50", "BAR TABAC", "TOTAL  1,50")
        assertEquals("CAFE DU PORT" to jour.minusDays(1), ticketHeader(haut, jour))
        assertEquals("NEW YORK SANDWICH", ticketHeader(listOf("83  +n", "====  =  BIENVENUE A NEW YORK SANDWICH", "====="), jour).first)
        assertEquals("ÉPICERIE DUPRÉ" to null, ticketHeader(listOf("* ÉPICERIE DUPRÉ *", "Tel 05.12.25.67.89"), jour))
        assertEquals(null, ticketHeader(listOf("Vendeur:  TCA", "QtéCode Art Description  Montant", "1 HUILE  6,90"), jour).first)
        assertEquals(null to java.time.LocalDate.of(2026, 2, 28), ticketHeader(listOf("12 rue X", "30/02/2026 2026-02-28", "PAIN  1,00"), jour))
        assertEquals("a b", ctcText(intArrayOf(0, 1, 1, 0, 3, 2, 2), listOf("", "a", "b", " ")))
    }
}
