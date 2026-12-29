package dev.sylvain.ardoise

import org.json.JSONArray
import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.URL

/** fromApi : la réponse est bien une erreur d'Ardoise ({"error": …}), pas la page d'un proxy ou d'un portail. */
class ApiException(val status: Int, message: String, val fromApi: Boolean = true, val missing: List<String> = emptyList()) : Exception(message)

data class Oidc(val issuer: String, val clientId: String)
data class Project(
    val id: String,
    val name: String,
    val archived: Boolean,
    val currency: String = "",
    val deletionDisabled: Boolean = false,
    val accessLevel: Int = 1, // 1 lire, 2 saisir des dépenses, plus : gérer
    val balance: Double? = null, // mon solde, lu avec la liste des projets ; nul : personne rattachée au compte, ou ancien serveur
)
data class Me(val guest: Boolean, val name: String?, val memberId: Long = 0) // memberId : la personne d'un lien d'invité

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
    return (0 until a.length()).map { parseProject(a.getJSONObject(it)) }
}

fun parseProject(p: JSONObject) = Project(
    p.getString("id"), p.getString("name"), !p.isNull("archived_at"),
    if (p.isNull("currency")) "" else p.optString("currency"), p.optBoolean("deletion_disabled"), p.optInt("access_level", 1),
    if (p.has("my_balance")) p.getDouble("my_balance") else null,
)

fun parseMe(json: String): Me {
    val o = JSONObject(json)
    return if (o.getString("kind") == "guest") Me(true, if (o.isNull("label")) null else o.getString("label"), o.optLong("member_id"))
    else Me(false, o.getString("user"))
}

/** Même schéma, même hôte, même port : la page de connexion annoncée par un fournisseur doit rester chez lui. */
fun sameOrigin(a: String, b: String): Boolean {
    fun origin(s: String) = runCatching { java.net.URI(s) }.getOrNull()
        ?.let { u -> u.host?.let { Triple(u.scheme?.lowercase(), it.lowercase(), u.port) } }
    val x = origin(a)
    return x != null && x == origin(b)
}

data class GuestLink(val id: Long, val label: String, val level: Int, val url: String)

/** Les comptes qui ont le projet, et ceux à qui le proposer. */
data class Access(val owner: String, val shares: List<AccountShare>, val others: List<String>)
data class AccountShare(val user: String, val level: Int)

/** available : le serveur a ntfy. remind : "" jamais, "w" chaque semaine, "m" chaque mois. */
data class Notifications(val available: Boolean, val ntfy: Boolean, val remind: String)

fun parseAccess(json: String): Access {
    val o = JSONObject(json)
    val shares = o.getJSONArray("shares")
    val others = o.getJSONArray("others")
    return Access(
        o.getString("owner"),
        (0 until shares.length()).map { shares.getJSONObject(it).run { AccountShare(getString("user_id"), getInt("access_level")) } },
        (0 until others.length()).map { others.getString(it) },
    )
}

fun parseNotifications(json: String): Notifications =
    JSONObject(json).run { Notifications(getBoolean("available"), getBoolean("ntfy"), getString("remind")) }

/** L'API /api/v1 d'un serveur Ardoise. Appels bloquants : à lancer hors du fil de l'interface. */
class Api(private val server: String, private val token: String? = null) : Remote {
    /** La page du projet sur le site, pour ce que l'appli ne fait pas. */
    fun webProject(pid: String) = "$server/p/" + segment(pid)

    fun createProject(name: String): Project = parseProject(JSONObject(call("POST", "$server/api/v1/projects", JSONObject().put("name", name).toString())))

    fun addMember(pid: String, name: String, weight: Double) {
        call("POST", "${project(pid)}/members", JSONObject().put("name", name).put("weight", weight).toString())
    }

    /** Seuls les champs non nuls changent. */
    fun patchMember(pid: String, id: Long, name: String?, weight: Double?, activated: Boolean?) {
        val o = JSONObject()
        name?.let { o.put("name", it) }
        weight?.let { o.put("weight", it) }
        activated?.let { o.put("activated", it) }
        call("PATCH", "${project(pid)}/members/$id", o.toString())
    }

    /** id 0 : une nouvelle ligne. icon nulle : inchangée, le serveur garde la sienne. */
    fun saveLabel(pid: String, kind: LabelKind, id: Long, name: String, icon: String?) {
        val body = JSONObject().put("name", name).apply { if (icon != null) put("icon", icon) }.toString()
        if (id == 0L) call("POST", "${project(pid)}/${kind.path}", body) else call("PATCH", "${project(pid)}/${kind.path}/$id", body)
    }

    fun deleteLabel(pid: String, kind: LabelKind, id: Long) {
        call("DELETE", "${project(pid)}/${kind.path}/$id", null)
    }

    private fun link(o: JSONObject) = GuestLink(o.getLong("id"), o.optString("label"), o.getInt("access_level"), o.getString("url"))

    fun links(pid: String): List<GuestLink> = org.json.JSONArray(call("GET", "${project(pid)}/links", null)).let { a -> (0 until a.length()).map { link(a.getJSONObject(it)) } }

    fun newLink(pid: String, memberId: Long, level: Int): GuestLink =
        link(JSONObject(call("POST", "${project(pid)}/links", JSONObject().put("member_id", memberId).put("access_level", level).toString())))

    fun deleteLink(pid: String, id: Long) {
        call("DELETE", "${project(pid)}/links/$id", null)
    }

    fun moveBill(pid: String, id: Long, to: String) {
        call("POST", "${project(pid)}/bills/$id/move", JSONObject().put("to", to).toString())
    }

    fun history(pid: String, id: Long): History = parseHistory(call("GET", "${project(pid)}/bills/$id/history", null))

    fun journal(pid: String): List<HistoryRow> = parseJournal(call("GET", "${project(pid)}/journal", null))

    /** Le serveur lit la phrase, avec les règles du site ; il n'enregistre rien. */
    fun phrase(pid: String, text: String): PhraseRead = parsePhrase(call("POST", "${project(pid)}/phrase", JSONObject().put("phrase", text).toString()))

    fun claim(pid: String, member: Long) {
        call("POST", "${project(pid)}/members/$member/claim", null)
    }

    /** Seul le champ non nul change. */
    fun updateProject(pid: String, name: String?, archived: Boolean?) {
        val o = JSONObject()
        name?.let { o.put("name", it) }
        archived?.let { o.put("archived", it) }
        call("PATCH", project(pid), o.toString())
    }

    fun access(pid: String): Access = parseAccess(call("GET", "${project(pid)}/shares", null))

    /** level 0 : retirer le partage. */
    fun setShare(pid: String, user: String, level: Int): Access =
        parseAccess(call("PUT", "${project(pid)}/shares", JSONObject().put("user_id", user).put("access_level", level).toString()))

    fun notifications(pid: String): Notifications = parseNotifications(call("GET", "${project(pid)}/notifications", null))

    /** Seul le champ non nul change : l'autre a pu être réglé ailleurs depuis la lecture. */
    fun setNotifications(pid: String, ntfy: Boolean?, remind: String?): Notifications {
        val o = JSONObject()
        ntfy?.let { o.put("ntfy", it) }
        remind?.let { o.put("remind", it) }
        return parseNotifications(call("PUT", "${project(pid)}/notifications", o.toString()))
    }

    fun purge(pid: String, id: Long) {
        call("DELETE", "${project(pid)}/trash/$id", null)
    }

    fun emptyTrash(pid: String) {
        call("DELETE", "${project(pid)}/trash", null)
    }

    private fun caps(json: String): Map<Long, Double> =
        org.json.JSONArray(json).let { a -> (0 until a.length()).associate { a.getJSONObject(it).run { getLong("category_id") to getDouble("amount") } } }

    /** Le plafond mensuel de chaque catégorie qui en a un. */
    fun budgets(pid: String): Map<Long, Double> = caps(call("GET", "${project(pid)}/budgets", null))

    fun setBudgets(pid: String, budgets: Map<Long, Double>): Map<Long, Double> {
        val list = org.json.JSONArray(budgets.map { JSONObject().put("category_id", it.key).put("amount", it.value) })
        return caps(call("PUT", "${project(pid)}/budgets", JSONObject().put("budgets", list).toString()))
    }

    fun auth(): Pair<Oidc?, String?> = call("GET", "$server/api/v1/auth", null).let { parseAuth(it) to parseWebLogin(it) }

    private fun segment(pid: String) = java.net.URLEncoder.encode(pid, "UTF-8").replace("+", "%20")

    private fun project(pid: String) = "$server/api/v1/projects/" + segment(pid)

    override fun sync(pid: String, since: Long?): SyncAnswer =
        parseSync(call("GET", project(pid) + "/sync" + (since?.let { "?since=$it" } ?: ""), null))

    override fun createBill(pid: String, key: String, body: String): Bill {
        // Le total du ticket part en en-tête : un serveur plus ancien refuse un champ inconnu du corps, et ignore un en-tête.
        val json = JSONObject(body)
        val total = json.remove("ticket_total")
        return parseBill(JSONObject(call("POST", project(pid) + "/bills", json.toString(), key = key, ticket = total?.toString())))
    }

    // PATCH : accepté par le HttpURLConnection d'Android, pas par celui d'un JDK de bureau.
    override fun patchBill(pid: String, id: Long, body: String): Bill =
        parseBill(JSONObject(call("PATCH", project(pid) + "/bills/$id", body)))

    override fun deleteBill(pid: String, id: Long) {
        call("DELETE", project(pid) + "/bills/$id", null)
    }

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

    /** Télécharge la pièce jointe d'une dépense dans un fichier, et rend son type. */
    fun attachment(pid: String, id: Long, into: java.io.File): String = binary("GET", "${project(pid)}/bills/$id/attachment", null, into)

    /** Joint un fichier à une dépense, à la place du précédent. Le serveur lit le type dans le contenu. */
    override fun putAttachment(pid: String, id: Long, file: ByteArray) {
        binary("PUT", "${project(pid)}/bills/$id/attachment", file, null)
    }

    fun deleteAttachment(pid: String, id: Long) {
        binary("DELETE", "${project(pid)}/bills/$id/attachment", null, null)
    }

    private fun open(method: String, url: String, readTimeout: Int, withToken: Boolean = true) = (URL(url).openConnection() as HttpURLConnection).also {
        it.requestMethod = method
        it.connectTimeout = 10_000
        it.readTimeout = readTimeout
        it.instanceFollowRedirects = false // un jeton ne suit pas une redirection
        if (withToken && token != null) it.setRequestProperty("Authorization", "Bearer $token")
    }

    private fun binary(method: String, url: String, body: ByteArray?, into: java.io.File?): String {
        val c = open(method, url, 60_000)
        try {
            if (body != null) {
                c.doOutput = true
                c.setRequestProperty("Content-Type", "application/octet-stream")
                c.setFixedLengthStreamingMode(body.size)
                c.outputStream.use { it.write(body) }
            }
            val status = c.responseCode
            if (status !in 200..299) {
                val said = runCatching { JSONObject(c.errorStream.bufferedReader().use { it.readText() }).getString("error") }.getOrNull()
                throw ApiException(status, said ?: "HTTP $status", said != null)
            }
            if (into != null) c.inputStream.use { i -> into.outputStream().use { i.copyTo(it) } }
            return c.contentType.orEmpty().substringBefore(';').trim()
        } finally {
            c.disconnect()
        }
    }

    private fun call(method: String, url: String, body: String?, withToken: Boolean = true, key: String? = null, ticket: String? = null): String {
        val c = open(method, url, 20_000, withToken)
        try {
            c.setRequestProperty("Accept", "application/json")
            c.setRequestProperty("Accept-Language", java.util.Locale.getDefault().language)
            if (key != null) c.setRequestProperty("Idempotency-Key", key)
            if (ticket != null) c.setRequestProperty("Ticket-Total", ticket)
            if (body != null) {
                c.doOutput = true
                c.setRequestProperty("Content-Type", "application/json")
                c.outputStream.use { it.write(body.toByteArray()) }
            }
            val status = c.responseCode
            val text = (if (status < 400) c.inputStream else c.errorStream)?.bufferedReader()?.use { it.readText() }.orEmpty()
            if (status !in 200..299) {
                val said = runCatching { JSONObject(text).getString("error") }.getOrNull()
                val missing = runCatching { JSONObject(text).getJSONArray("missing").let { a -> (0 until a.length()).map { a.getString(it) } } }.getOrDefault(emptyList())
                throw ApiException(status, said ?: "HTTP $status", said != null, missing)
            }
            return text
        } finally {
            c.disconnect()
        }
    }
}

/** Ce que le serveur a lu dans une phrase ; un champ nul n'y a pas été trouvé. */
data class PhraseRead(val what: String = "", val amount: Double? = null, val date: java.time.LocalDate? = null, val payer: Long? = null, val owers: List<Long>? = null, val error: Int = 0)

fun parsePhrase(json: String): PhraseRead = JSONObject(json).run {
    PhraseRead(
        getString("what"),
        if (has("amount")) getDouble("amount") else null,
        if (has("date")) java.time.LocalDate.parse(getString("date")) else null,
        if (has("payer_id")) getLong("payer_id") else null,
        optJSONArray("ower_ids")?.let { a -> (0 until a.length()).map { a.getLong(it) } },
    )
}

/** Une ligne de l'historique : la phrase vient du serveur, dans la langue du téléphone. */
data class HistoryRow(val timestamp: Long, val actor: String, val did: String, val what: String)

/** complete : la première ligne est la création de la dépense ; sinon les actions plus anciennes n'ont pas été gardées. */
data class History(val complete: Boolean, val rows: List<HistoryRow>)

fun parseHistory(json: String): History = JSONObject(json).let { History(it.getBoolean("complete"), rows(it)) }

/** Le journal du projet, la plus récente d'abord. */
fun parseJournal(json: String): List<HistoryRow> = rows(JSONObject(json))

private fun rows(o: JSONObject): List<HistoryRow> {
    val a = o.getJSONArray("entries")
    return (0 until a.length()).map { a.getJSONObject(it).run { HistoryRow(getLong("timestamp"), getString("actor"), getString("did"), getString("what")) } }
}
