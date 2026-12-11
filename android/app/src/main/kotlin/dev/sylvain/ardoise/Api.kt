package dev.sylvain.ardoise

import org.json.JSONArray
import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.URL

class ApiException(val status: Int, message: String) : Exception(message)

data class Oidc(val issuer: String, val clientId: String)
data class Project(val id: String, val name: String, val archived: Boolean)
data class Me(val guest: Boolean, val name: String?)

/** Réponse de /auth : le fournisseur OpenID Connect du serveur, s'il en a un. */
fun parseAuth(json: String): Oidc? {
    val root = JSONObject(json)
    if (!root.has("oidc")) throw org.json.JSONException("pas un serveur Ardoise")
    val o = root.optJSONObject("oidc") ?: return null
    return Oidc(o.getString("issuer").trimEnd('/'), o.getString("client_id"))
}

/** Réponse de /auth : le chemin de la page du site qui connecte l'appli, si le serveur en a une. */
fun parseWebLogin(json: String): String? =
    JSONObject(json).optString("web_login").takeIf { it.startsWith("/") && !it.startsWith("//") }

fun parseProjects(json: String): List<Project> {
    val a = JSONArray(json)
    return (0 until a.length()).map {
        val p = a.getJSONObject(it)
        Project(p.getString("id"), p.getString("name"), !p.isNull("archived_at"))
    }
}

fun parseMe(json: String): Me {
    val o = JSONObject(json)
    return if (o.getString("kind") == "guest") Me(true, if (o.isNull("label")) null else o.getString("label"))
    else Me(false, o.getString("user"))
}

/** Même schéma, même hôte, même port : la page de connexion annoncée par un fournisseur doit rester chez lui. */
fun sameOrigin(a: String, b: String): Boolean {
    fun origin(s: String) = runCatching { java.net.URI(s) }.getOrNull()
        ?.let { u -> u.host?.let { Triple(u.scheme?.lowercase(), it.lowercase(), u.port) } }
    val x = origin(a)
    return x != null && x == origin(b)
}

/** L'API /api/v1 d'un serveur Ardoise. Appels bloquants : à lancer hors du fil de l'interface. */
class Api(private val server: String, private val token: String? = null) {
    fun auth(): Pair<Oidc?, String?> = call("GET", "$server/api/v1/auth", null).let { parseAuth(it) to parseWebLogin(it) }

    /** Retire du serveur le jeton de cette session : la déconnexion. */
    fun revoke() {
        call("DELETE", "$server/api/v1/token", null)
    }

    /** Donne au serveur le code reçu de sa page « Connecter l'appli », avec le secret du défi. */
    fun exchangeSite(code: String, verifier: String): String =
        JSONObject(call("POST", "$server/api/v1/auth/code", JSONObject().put("code", code).put("code_verifier", verifier).toString()))
            .getString("token")
    fun me(): Me = parseMe(call("GET", "$server/api/v1/me", null))
    fun projects(): List<Project> = parseProjects(call("GET", "$server/api/v1/projects", null))

    /** Donne le code reçu du fournisseur au serveur, qui l'échange et rend un jeton Ardoise. */
    fun exchangeOidc(code: String, verifier: String, device: String): String {
        val body = JSONObject().put("code", code).put("code_verifier", verifier)
            .put("redirect_uri", OIDC_REDIRECT).put("device", device)
        return JSONObject(call("POST", "$server/api/v1/auth/oidc", body.toString())).getString("token")
    }

    /** La page de connexion du fournisseur, lue dans sa découverte ; elle doit rester chez lui. */
    fun authorizationEndpoint(issuer: String): String {
        val url = JSONObject(call("GET", "$issuer/.well-known/openid-configuration", null, withToken = false))
            .getString("authorization_endpoint")
        if (!sameOrigin(url, issuer)) throw org.json.JSONException("adresse de connexion hors du fournisseur")
        return url
    }

    private fun call(method: String, url: String, body: String?, withToken: Boolean = true): String {
        val c = URL(url).openConnection() as HttpURLConnection
        try {
            c.requestMethod = method
            c.connectTimeout = 10_000
            c.readTimeout = 20_000
            c.instanceFollowRedirects = false // un jeton ne suit pas une redirection
            c.setRequestProperty("Accept", "application/json")
            if (withToken && token != null) c.setRequestProperty("Authorization", "Bearer $token")
            if (body != null) {
                c.doOutput = true
                c.setRequestProperty("Content-Type", "application/json")
                c.outputStream.use { it.write(body.toByteArray()) }
            }
            val status = c.responseCode
            val text = (if (status < 400) c.inputStream else c.errorStream)?.bufferedReader()?.use { it.readText() }.orEmpty()
            if (status !in 200..299) {
                throw ApiException(status, runCatching { JSONObject(text).getString("error") }.getOrDefault("HTTP $status"))
            }
            return text
        } finally {
            c.disconnect()
        }
    }
}
