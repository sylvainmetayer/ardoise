package dev.sylvain.ardoise

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/** Une connexion en attente du retour du navigateur. */
data class Pending(val server: String, val state: String, val verifier: String, val site: Boolean = false)

/**
 * Le serveur et le jeton de la personne. Le jeton est chiffré par une clé du coffre d'Android (Keystore),
 * qui ne sort pas du téléphone : une copie des préférences seule ne donne rien.
 */
class Session(context: Context) {
    private val prefs = context.getSharedPreferences("session", Context.MODE_PRIVATE)
    private val pieces = java.io.File(context.cacheDir, "pieces")
    private val tickets = java.io.File(context.filesDir, "tickets") // les photos de ticket qui attendent leur envoi

    val server: String? get() = prefs.getString("server", null)

    /** null si rien n'est enregistré, ou si la clé du coffre a disparu (appli restaurée ailleurs). */
    val token: String?
        get() = prefs.getString("token", null)?.let { stored ->
            runCatching {
                val (iv, data) = stored.split(':').map { Base64.decode(it, Base64.NO_WRAP) }
                val cipher = Cipher.getInstance(TRANSFORM)
                cipher.init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(128, iv))
                String(cipher.doFinal(data), Charsets.UTF_8)
            }.getOrNull()
        }

    fun save(server: String, token: String) {
        val cipher = Cipher.getInstance(TRANSFORM)
        cipher.init(Cipher.ENCRYPT_MODE, key())
        val data = cipher.doFinal(token.toByteArray(Charsets.UTF_8))
        val stored = Base64.encodeToString(cipher.iv, Base64.NO_WRAP) + ":" + Base64.encodeToString(data, Base64.NO_WRAP)
        prefs.edit().putString("server", server).putString("token", stored).apply()
    }

    /** Oublie le jeton, et les pièces jointes téléchargées ou photographiées qui traînent dans le cache. */
    fun clear() {
        prefs.edit().remove("token").apply()
        pieces.deleteRecursively()
        tickets.deleteRecursively()
    }

    /** Le dernier projet ouvert : l'appli y revient au lancement. */
    var lastProject: String?
        get() = prefs.getString("last_project", null)
        set(v) = prefs.edit().putString("last_project", v).apply()

    /** La personne du lien d'invité de cette session, 0 sinon : le payeur proposé à la saisie. */
    var guestMember: Long
        get() = prefs.getLong("guest_member", 0)
        set(v) = prefs.edit().putLong("guest_member", v).apply()

    /** Demander l'empreinte ou le code du téléphone à l'ouverture de l'appli. Survit à clear(). */
    var lock: Boolean
        get() = prefs.getBoolean("lock", false)
        set(v) = prefs.edit().putBoolean("lock", v).apply()

    /** Envoyer les saisies en attente et relire les projets affichés de temps en temps, appli fermée. Survit à clear(). */
    var backgroundSync: Boolean
        get() = prefs.getBoolean("background_sync", true)
        set(v) = prefs.edit().putBoolean("background_sync", v).apply()

    /** Le compte dont la copie est sur le téléphone ; nul pour un invité. Survit à clear(). */
    var who: String?
        get() = prefs.getString("who", null)
        set(v) = prefs.edit().putString("who", v).apply()

    var pending: Pending?
        get() {
            val server = prefs.getString("pending_server", null) ?: return null
            val state = prefs.getString("pending_state", null) ?: return null
            val verifier = prefs.getString("pending_verifier", null) ?: return null
            return Pending(server, state, verifier, prefs.getBoolean("pending_site", false))
        }
        set(p) {
            val e = prefs.edit()
            if (p == null) e.remove("pending_server").remove("pending_state").remove("pending_verifier").remove("pending_site")
            else e.putString("pending_server", p.server).putString("pending_state", p.state).putString("pending_verifier", p.verifier).putBoolean("pending_site", p.site)
            e.apply()
        }

    private fun key(): SecretKey {
        val store = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        (store.getKey(ALIAS, null) as? SecretKey)?.let { return it }
        val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore")
        gen.init(
            KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .build()
        )
        return gen.generateKey()
    }

    private companion object {
        const val ALIAS = "ardoise-session"
        const val TRANSFORM = "AES/GCM/NoPadding"
    }
}
