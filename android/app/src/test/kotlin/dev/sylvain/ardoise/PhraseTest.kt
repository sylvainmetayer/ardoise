package dev.sylvain.ardoise

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Test
import java.time.LocalDate

/** Les phrases de phrases.json et ce que le serveur y lit (phrase_test.go) : l'appli doit lire la même chose. */
class PhraseTest {
    @Test fun commeLeServeur() {
        val file = JSONObject(javaClass.getResource("/phrases.json")!!.readText())
        val names = file.getJSONArray("names")
        val members = (0 until names.length()).map { Member(it + 1L, names.getString(it), 1.0, true) }
        val cases = file.getJSONArray("cases")
        for (i in 0 until cases.length()) cases.getJSONObject(i).run {
            val expected = PhraseRead(
                getString("what"),
                if (has("amount")) getDouble("amount") else null,
                if (has("date")) LocalDate.parse(getString("date")) else null,
                if (has("payer")) getLong("payer") else null,
                optJSONArray("owers")?.let { a -> (0 until a.length()).map { a.getLong(it) } },
            )
            assertEquals(getString("in"), expected, readPhrase(getString("in"), members, getLong("me"), LocalDate.parse(getString("today"))))
        }
    }
}
