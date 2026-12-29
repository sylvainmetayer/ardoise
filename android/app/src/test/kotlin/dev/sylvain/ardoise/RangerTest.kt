package dev.sylvain.ardoise

import org.json.JSONArray
import org.junit.Assert.assertEquals
import org.junit.Test

/** Les projets inventés de ranger.json et ce que le serveur y propose (ranger_test.go) : l'appli doit proposer la même chose. */
class RangerTest {
    @Test fun commeLeServeur() {
        val projects = JSONArray(javaClass.getResource("/ranger.json")!!.readText())
        for (n in 0 until projects.length()) {
            val p = projects.getJSONObject(n)
            val names = p.getJSONArray("categories")
            val filed = p.getJSONArray("bills")
            val guess = categoryGuesser(
                (0 until filed.length()).map { i -> filed.getJSONObject(i).let { Bill(i + 1L, it.getString("what"), "", 1.0, 0, 1, listOf(1), it.getLong("cat"), 0) } },
                (0 until names.length()).map { Label(it + 1L, names.getString(it)) },
            )
            val asked = p.getJSONArray("asked")
            for (i in 0 until asked.length()) asked.getJSONObject(i).run {
                val want = if (getLong("cat") == 0L) null else Guess(getLong("cat"), getBoolean("sure"))
                assertEquals("projet $n, « ${getString("what")} »", want, guess(getString("what")))
            }
        }
    }
}
