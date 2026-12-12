package dev.sylvain.ardoise

import java.net.URI
import java.net.URLEncoder
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.Base64

// Ce fichier ne dépend pas d'Android : il se teste sur le poste.

/** Adresse de retour de la connexion OpenID Connect, déclarée chez le fournisseur : l'identifiant de l'appli. */
const val OIDC_REDIRECT = "dev.sylvain.ardoise:/oidc"

/** Ce que la personne a saisi : un serveur, ou un lien d'invité (serveur et jeton). */
data class Entry(val server: String, val guestToken: String?)

private val guestPath = Regex("^(.*)/i/([0-9A-Za-z_-]{16,128})(/.*)?$")

/**
 * Lit une adresse de serveur (« ardoise.exemple.fr ») ou un lien d'invité (« https://…/i/<jeton> »).
 * Le HTTP en clair n'est accepté que pour les hôtes que [allowHttp] désigne (essais sur un poste).
 */
fun parseEntry(input: String, allowHttp: (String) -> Boolean = { false }): Entry? {
    var s = input.trim()
    if (s.isEmpty() || s.any { it.isWhitespace() }) return null
    if (!s.contains("://")) s = "https://$s"
    val u = runCatching { URI(s) }.getOrNull() ?: return null
    val host = u.host?.lowercase() ?: return null
    val scheme = u.scheme?.lowercase()
    if (scheme != "https" && !(scheme == "http" && allowHttp(host))) return null
    if (u.userInfo != null) return null
    val port = if (u.port == -1) "" else ":${u.port}"
    val base = "$scheme://$host$port"
    val path = u.path.orEmpty()
    val guest = guestPath.find(path)
    return if (guest != null) Entry(base + guest.groupValues[1].trimEnd('/'), guest.groupValues[2])
    else Entry(base + path.trimEnd('/'), null)
}

/** Une valeur au hasard, sûre dans une adresse : l'état et le vérificateur PKCE. */
fun randomUrlSafe(bytes: Int = 32): String =
    Base64.getUrlEncoder().withoutPadding().encodeToString(ByteArray(bytes).also { SecureRandom().nextBytes(it) })

/** Le défi PKCE (S256) d'un vérificateur. */
fun pkceChallenge(verifier: String): String =
    Base64.getUrlEncoder().withoutPadding()
        .encodeToString(MessageDigest.getInstance("SHA-256").digest(verifier.toByteArray(Charsets.US_ASCII)))

/** L'adresse de la page du site qui connecte l'appli : la personne s'y identifie comme sur le site. */
fun webLoginUrl(server: String, path: String, state: String, challenge: String, device: String): String =
    server + path + "?challenge=" + challenge + "&state=" + state + "&device=" + URLEncoder.encode(device, "UTF-8")

/** L'adresse à ouvrir dans le navigateur pour se connecter chez le fournisseur. */
fun authorizeUrl(endpoint: String, clientId: String, state: String, challenge: String): String {
    fun enc(v: String) = URLEncoder.encode(v, "UTF-8")
    val sep = if (endpoint.contains('?')) '&' else '?'
    return endpoint + sep + "response_type=code&client_id=" + enc(clientId) + "&redirect_uri=" + enc(OIDC_REDIRECT) +
        "&scope=" + enc("openid profile") + "&state=" + enc(state) +
        "&code_challenge=" + enc(challenge) + "&code_challenge_method=S256"
}

/**
 * Un lien vers un projet : « /p/<projet> » (notification ntfy, widget), suivi de « /ajouter » pour y ouvrir
 * la saisie (widget). Rend le projet, et vrai s'il faut ouvrir la saisie.
 */
fun projectLink(path: String?): Pair<String, Boolean>? {
    val parts = path?.split('/') ?: return null
    if (parts.size !in 3..4 || parts[0] != "" || parts[1] != "p" || parts[2].isEmpty()) return null
    if (parts.size == 4 && parts[3] != "ajouter") return null
    return parts[2] to (parts.size == 4)
}
