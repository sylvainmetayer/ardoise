package dev.sylvain.ardoise

import android.appwidget.AppWidgetManager
import android.content.Intent
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.ListItem
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role

/** Le choix du projet d'un widget, ouvert par « Reconfigurer » : un projet de la copie du téléphone, ou le dernier ouvert. */
class WidgetConfig : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        val id = intent.getIntExtra(AppWidgetManager.EXTRA_APPWIDGET_ID, AppWidgetManager.INVALID_APPWIDGET_ID)
        // Quitter sans choisir laisse le widget tel quel.
        setResult(RESULT_CANCELED, Intent().putExtra(AppWidgetManager.EXTRA_APPWIDGET_ID, id))
        if (id == AppWidgetManager.INVALID_APPWIDGET_ID) return finish()
        val projects = if (Session(applicationContext).token == null) emptyList() else Base.get(applicationContext).projects()
        val current = Widget.prefs(this).getString(id.toString(), null)
        fun choose(pid: String?) {
            Widget.prefs(this).edit().apply { if (pid == null) remove(id.toString()) else putString(id.toString(), pid) }.apply()
            Widget.refresh(applicationContext)
            setResult(RESULT_OK, Intent().putExtra(AppWidgetManager.EXTRA_APPWIDGET_ID, id))
            finish()
        }
        setContent {
            ArdoiseTheme {
                Scaffold(topBar = { BoardBar(stringResource(R.string.widget_choose)) }) { padding ->
                    LazyColumn(Modifier.padding(padding).fillMaxSize()) {
                        item { ListItem(headlineContent = { Text(stringResource(R.string.widget_last)) }, modifier = Modifier.selectable(current == null, role = Role.RadioButton) { choose(null) }) }
                        items(projects, key = { it.id }) { p ->
                            ListItem(headlineContent = { Text(p.name) }, modifier = Modifier.selectable(current == p.id, role = Role.RadioButton) { choose(p.id) })
                        }
                    }
                }
            }
        }
    }
}
