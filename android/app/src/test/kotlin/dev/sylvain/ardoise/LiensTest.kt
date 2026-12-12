package dev.sylvain.ardoise

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class LiensTest {
    private val token = "0123456789abcdef0123456789abcdef"

    @Test
    fun adresseDeServeur() {
        assertEquals(Entry("https://ardoise.exemple.fr", null), parseEntry(" Ardoise.Exemple.fr/ "))
        assertEquals(Entry("https://a.fr:8443/sous", null), parseEntry("https://a.fr:8443/sous/"))
        // Jamais de HTTP en clair, sauf pour l'hôte permis (essais).
        assertNull(parseEntry("http://a.fr"))
        assertNull(parseEntry("http://10.0.2.2:8080") { false })
        assertEquals(Entry("http://10.0.2.2:8080", null), parseEntry("http://10.0.2.2:8080") { it == "10.0.2.2" })
        for (bad in listOf("", "  ", "a b.fr", "ftp://a.fr", "https://moi:secret@a.fr", "https://")) {
            assertNull(bad, parseEntry(bad))
        }
    }

    @Test
    fun lienDInvite() {
        assertEquals(Entry("https://a.fr", token), parseEntry("https://a.fr/i/$token"))
        assertEquals(Entry("https://a.fr", token), parseEntry("https://a.fr/i/$token/soldes?x=1"))
        assertEquals(Entry("https://a.fr/sous", token), parseEntry("https://a.fr/sous/i/$token/"))
        // Trop court pour un jeton : une adresse de serveur comme une autre.
        assertEquals(Entry("https://a.fr/i/court", null), parseEntry("https://a.fr/i/court"))
    }

    @Test
    fun pkce() {
        // Valeur calculée à part (sha256 puis base64 sans remplissage).
        assertEquals(
            "eMH0Uc0WnU7cGiWA61RBz7bYlEdq_uf7QlGK7OX64ks",
            pkceChallenge("dBjftJeZ4CVP-mBKpXeA1BkmFXKs_LLGXAtXpBMg0y4"),
        )
        val a = randomUrlSafe()
        assertEquals(43, a.length) // 32 octets : la longueur minimale d'un vérificateur PKCE
        assertTrue(a.matches(Regex("[A-Za-z0-9_-]+")))
        assertNotEquals(a, randomUrlSafe())
    }

    @Test
    fun adresseDeConnexion() {
        val url = authorizeUrl("https://id.exemple.fr/authorize", "ardoise android", "e&t", "defi")
        assertEquals(
            "https://id.exemple.fr/authorize?response_type=code&client_id=ardoise+android" +
                "&redirect_uri=dev.sylvain.ardoise%3A%2Foidc&scope=openid+profile&state=e%26t" +
                "&code_challenge=defi&code_challenge_method=S256",
            url,
        )
    }

    @Test
    fun reponsesDuServeur() {
        assertTrue(sameOrigin("https://id.fr/application/o/authorize/", "https://id.fr/application/o/ardoise"))
        for (other in listOf("https://id.fr.evil.example/authorize", "http://id.fr/authorize", "https://id.fr:8443/a", "pas une adresse")) {
            assertTrue(other, !sameOrigin(other, "https://id.fr"))
        }
        assertNull(parseAuth("""{"oidc":null}"""))
        assertEquals("/compte/appli", parseWebLogin("""{"oidc":null,"web_login":"/compte/appli"}"""))
        for (bad in listOf("""{"oidc":null}""", """{"web_login":"//evil.example/x"}""", """{"web_login":"https://evil.example"}""")) {
            assertNull(bad, parseWebLogin(bad))
        }
        assertEquals("https://a.fr/compte/appli?challenge=C&state=S&device=Pixel+9", webLoginUrl("https://a.fr", "/compte/appli", "S", "C", "Pixel 9"))
        assertEquals(Oidc("https://id.fr", "c"), parseAuth("""{"oidc":{"issuer":"https://id.fr/","client_id":"c"}}"""))
        assertTrue(runCatching { parseAuth("""{"version":"31"}""") }.isFailure) // pas un serveur Ardoise

        val projects = parseProjects(
            """[{"id":"maison","name":"Maison","archived_at":null},{"id":"v","name":"Vacances","archived_at":1700000000}]""",
        )
        assertEquals(listOf(Project("maison", "Maison", false), Project("v", "Vacances", true)), projects)

        assertEquals(Me(false, "alice"), parseMe("""{"kind":"account","user":"alice"}"""))
        assertEquals(Me(true, null, 2), parseMe("""{"kind":"guest","label":null,"project_id":"maison","member_id":2}"""))
        assertEquals(Me(true, "Zoé", 2), parseMe("""{"kind":"guest","label":"Zoé","project_id":"maison","member_id":2}"""))
    }

    @Test fun `lien vers un projet, avec ou sans saisie`() {
        assertEquals("maison" to false, projectLink("/p/maison"))
        assertEquals("maison" to true, projectLink("/p/maison/ajouter"))
        for (bad in listOf(null, "", "/ajouter", "/p/", "/p//ajouter", "/p/maison/autre", "/p/maison/ajouter/x", "/oidc")) assertNull(bad, projectLink(bad))
    }
}
