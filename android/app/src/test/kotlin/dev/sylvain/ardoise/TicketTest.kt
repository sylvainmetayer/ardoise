package dev.sylvain.ardoise

import org.junit.Assert.assertEquals
import org.junit.Test

class TicketTest {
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
        assertEquals("a b", ctcText(intArrayOf(0, 1, 1, 0, 3, 2, 2), listOf("", "a", "b", " ")))
    }
}
