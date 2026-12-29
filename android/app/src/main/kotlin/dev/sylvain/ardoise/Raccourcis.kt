package dev.sylvain.ardoise

import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.ShortcutInfo
import android.content.pm.ShortcutManager
import android.graphics.drawable.Icon
import android.net.Uri
import android.os.Build
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService

internal fun deepLink(context: Context, path: String) =
    Intent(Intent.ACTION_VIEW, Uri.parse("dev.sylvain.ardoise:$path"), context, MainActivity::class.java)

/**
 * Appui long sur l'icône : un raccourci « Ajouter » par projet où la personne peut saisir, après celui du
 * dernier projet ouvert (shortcuts.xml). Trois au plus : un lanceur n'en montre guère davantage. Liste vide : aucun.
 */
fun publishShortcuts(context: Context, projects: List<Project>) {
    val shortcuts = projects.filter { !it.archived && it.accessLevel >= 2 && it.name.isNotBlank() }.take(3).map { p ->
        ShortcutInfo.Builder(context, "p:" + p.id)
            .setShortLabel(p.name)
            .setLongLabel(context.getString(R.string.widget_add_in, p.name))
            .setIcon(Icon.createWithResource(context, R.mipmap.ic_launcher))
            .setIntent(deepLink(context, "/p/${p.id}/ajouter"))
            .build()
    }
    // Un refus du lanceur ne doit rien casser : les raccourcis sont un confort.
    runCatching { context.getSystemService(ShortcutManager::class.java).dynamicShortcuts = shortcuts }
}

/** La tuile des réglages rapides : ouvre la saisie dans le dernier projet ouvert, comme le raccourci de l'icône. */
class Tuile : TileService() {
    // Une action, pas un interrupteur : jamais « allumée ».
    override fun onStartListening() {
        qsTile?.apply { state = Tile.STATE_INACTIVE; updateTile() }
    }

    override fun onClick() {
        val intent = deepLink(this, "/ajouter").addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        if (Build.VERSION.SDK_INT >= 34) startActivityAndCollapse(PendingIntent.getActivity(this, 0, intent, PendingIntent.FLAG_IMMUTABLE))
        else @Suppress("DEPRECATION", "StartActivityAndCollapseDeprecated") startActivityAndCollapse(intent)
    }
}
