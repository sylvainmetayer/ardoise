package dev.sylvain.ardoise

import org.junit.Assert.assertEquals
import org.junit.Test

/** Les repères « nouveau » : ce que la lecture du serveur apporte sans que ce téléphone l'ait envoyé, et ce qui compte comme un passage. */
class NouveautesTest {
    private fun bill(id: Long, what: String = "x", deleted: Boolean = false) = Bill(id, what, "", 10.0, 1_800_000_000, 1, listOf(1), 0, 0, deleted = deleted)

    @Test fun arriveeOuChangementParLeServeur() {
        val known = mapOf(1L to bill(1), 2L to bill(2), 3L to bill(3))
        val incoming = listOf(bill(1), bill(2, "autre"), bill(4), bill(5, deleted = true), bill(6))
        // 1 : identique (ses propres envois reviennent ainsi), 5 : à la corbeille, 6 : une saisie de ce téléphone attend.
        assertEquals(mapOf(2L to MARK_CHANGED, 4L to MARK_NEW), marksOf(known, incoming, waiting = setOf(6L), tracking = true))
    }

    @Test fun uneEcheanceNeMarquePasLAncienneDepense() {
        val known = mapOf(1L to bill(1).copy(repeat = "m", repeatFreq = 3))
        assertEquals(emptyMap<Long, Int>(), marksOf(known, listOf(bill(1).copy(hasAttachment = true)), emptySet(), tracking = true))
    }

    @Test fun premiereLectureOuSynchroCompleteNeRepereRien() {
        assertEquals(emptyMap<Long, Int>(), marksOf(emptyMap(), listOf(bill(1), bill(2)), emptySet(), tracking = false))
    }

    @Test fun uneDepenseSortieDeLaCorbeilleParUnAutreEstModifiee() {
        assertEquals(mapOf(1L to MARK_CHANGED), marksOf(mapOf(1L to bill(1, deleted = true)), listOf(bill(1)), emptySet(), tracking = true))
    }

    @Test fun laVisiteDureTrenteMinutes() {
        val t = 10_000_000L
        assertEquals(t to t, visitAt(null, t)) // première ouverture : rien de plus ancien
        assertEquals((t to t + 20 * 60_000), visitAt(t to t, t + 20 * 60_000)) // rotation, retour d'une dépense : le passage précédent reste
        assertEquals(t to t + 40 * 60_000, visitAt(t to t + 20 * 60_000, t + 40 * 60_000)) // la fenêtre glisse avec le dernier accès
        assertEquals(t + 40 * 60_000 to t + 80 * 60_000, visitAt(t to t + 40 * 60_000, t + 80 * 60_000)) // nouvelle visite
    }
}
