package dev.sylvain.ardoise

import org.junit.Assert.assertEquals
import org.junit.Test

class EnvoiTest {
    @Test
    fun `le retour du réseau n'est signalé qu'une fois`() {
        val sansReseau = NetworkReturn(false)
        assertEquals(listOf(false, true, false, false, true), listOf(false, true, true, false, true).map(sansReseau::seen))
        assertEquals("déjà connecté à l'ouverture", false, NetworkReturn(true).seen(true))
    }
}
