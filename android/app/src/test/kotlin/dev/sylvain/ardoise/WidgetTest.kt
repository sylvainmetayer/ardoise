package dev.sylvain.ardoise

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class WidgetTest {
    private val members = listOf(Member(1, "Zoé", 1.0, true, "zoe"), Member(2, "Yann", 1.0, true), Member(3, "Max", 1.0, false, "max"))
    private fun data(vararg bills: Bill) = ProjectData(Project("p", "Vacances", false, "€"), members, emptyList(), emptyList(), 0, bills.toList(), emptyList(), emptySet(), 0, true)
    private val paid = Bill(10, "Resto", "", 30.0, 0, 1, listOf(1, 2, 3), 0, 0)

    @Test fun `le solde de la personne liée au compte`() {
        assertEquals(20.0, myBalance(data(paid), "zoe", 0)!!, 1e-9)
    }

    @Test fun `le solde de la personne du lien d'invité`() {
        assertEquals(-10.0, myBalance(data(paid), null, 2)!!, 1e-9)
    }

    @Test fun `aucun solde sans personne liée, ou si elle est désactivée`() {
        assertNull(myBalance(data(paid), "autre", 0))
        assertNull(myBalance(data(paid), "max", 0))
        assertNull(myBalance(data(paid), null, 0))
    }
}
