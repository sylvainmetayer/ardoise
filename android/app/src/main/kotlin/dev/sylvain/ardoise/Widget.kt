package dev.sylvain.ardoise

import android.app.PendingIntent
import android.appwidget.AppWidgetManager
import android.appwidget.AppWidgetProvider
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.view.View
import android.widget.RemoteViews
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.math.abs

/** Le solde de la personne dans le projet, comme l'onglet Soldes ; nul si aucune personne active ne lui est liée. */
fun myBalance(d: ProjectData, me: String?, guestMember: Long): Double? =
    selfMember(d.members, me, guestMember)?.let { balances(d.members, d.bills)[it.id] }?.let(::roundBalance)

/** Le widget : le solde du dernier projet ouvert, lu dans la base du téléphone, sans réseau. */
class Widget : AppWidgetProvider() {
    override fun onUpdate(context: Context, manager: AppWidgetManager, ids: IntArray) {
        val pending = goAsync() // garde le processus en vie jusqu'à la fin de la lecture
        refresh(context) { pending.finish() }
    }

    override fun onDeleted(context: Context, ids: IntArray) =
        prefs(context).edit().apply { ids.forEach { remove(it.toString()) } }.apply()

    companion object {
        private val worker = Executors.newSingleThreadExecutor()
        private val queued = AtomicBoolean()

        /**
         * Appelée après chaque écriture dans la base ; ne doit jamais la faire échouer ni la ralentir : la
         * lecture du projet se fait sur un autre fil, une demande après l'autre.
         */
        fun refresh(context: Context, done: () -> Unit = {}) {
            // Une lecture attend déjà son tour : elle verra aussi cette écriture.
            if (queued.getAndSet(true)) return done()
            worker.execute {
                queued.set(false)
                runCatching {
                    val manager = AppWidgetManager.getInstance(context)
                    val ids = manager.getAppWidgetIds(ComponentName(context, Widget::class.java))
                    ids.forEach { id -> runCatching { manager.updateAppWidget(id, views(context, id)) } }
                }
                done()
            }
        }

        /** Le projet choisi pour chaque widget, par identifiant de widget ; absent : le dernier projet ouvert. */
        fun prefs(context: Context) = context.getSharedPreferences("widgets", Context.MODE_PRIVATE)

        private fun open(context: Context, requestCode: Int, intent: Intent) =
            PendingIntent.getActivity(context, requestCode, intent, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)

        private fun views(context: Context, id: Int): RemoteViews {
            val v = RemoteViews(context.packageName, R.layout.widget)
            // Sans projet : un appui ouvre l'appli, qui mène à la connexion ou à la liste.
            v.setOnClickPendingIntent(R.id.widget_root, open(context, 2 * id, Intent(context, MainActivity::class.java)))
            val session = Session(context)
            val chosen = prefs(context).getString(id.toString(), null)
            // Lecture en échec (base, coffre de clés) : comme sans projet, plutôt que le texte de l'aperçu.
            val d = runCatching {
                if (session.token == null) null else (chosen ?: session.lastProject)?.let { Base.get(context).load(it) }
            }.getOrNull()
            v.setViewVisibility(R.id.widget_balance, if (d == null) View.GONE else View.VISIBLE)
            v.setViewVisibility(R.id.widget_amount, View.GONE)
            v.setViewVisibility(R.id.widget_add, if (d == null) View.GONE else View.VISIBLE)
            if (d == null) return v.also { it.setTextViewText(R.id.widget_name, context.getString(R.string.widget_empty)) }
            v.setTextViewText(R.id.widget_name, d.project.name)
            // Projet choisi : les liens « /p/<projet> » de MainActivity, comme une notification. Sinon le même
            // intent que le raccourci de l'icône (shortcuts.xml), dans le dernier projet ouvert.
            if (chosen != null) v.setOnClickPendingIntent(R.id.widget_root, open(context, 2 * id, deepLink(context, "/p/$chosen")))
            v.setOnClickPendingIntent(R.id.widget_add, open(context, 2 * id + 1, deepLink(context, if (chosen != null) "/p/$chosen/ajouter" else "/ajouter")))
            v.setContentDescription(R.id.widget_add, context.getString(R.string.widget_add_in, d.project.name))
            val bal = myBalance(d, session.who, session.guestMember)
            v.setViewVisibility(R.id.widget_balance, if (bal == null) View.GONE else View.VISIBLE)
            if (bal != null && session.lock) {
                // L'appli est verrouillée : l'écran d'accueil ne montre pas ce qu'elle protège.
                v.setTextViewText(R.id.widget_balance, context.getString(R.string.widget_hidden))
                v.setTextColor(R.id.widget_balance, context.getColor(R.color.board_muted))
            } else if (bal != null) {
                val gets = bal >= 0.005
                val owes = bal <= -0.005
                val word = context.getString(if (gets) R.string.widget_gets else if (owes) R.string.widget_owes else R.string.balance_even)
                val color = context.getColor(if (gets) R.color.gets else if (owes) R.color.owes else R.color.board_muted)
                v.setTextViewText(R.id.widget_balance, word)
                v.setTextColor(R.id.widget_balance, color)
                v.setTextViewText(R.id.widget_amount, money(abs(bal), d.project.currency))
                v.setTextColor(R.id.widget_amount, color)
                v.setViewVisibility(R.id.widget_amount, View.VISIBLE)
            }
            return v
        }
    }
}
