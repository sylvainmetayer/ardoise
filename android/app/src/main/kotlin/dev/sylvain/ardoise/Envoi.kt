package dev.sylvain.ardoise

import android.app.job.JobInfo
import android.app.job.JobParameters
import android.app.job.JobScheduler
import android.app.job.JobService
import android.content.ComponentName
import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.os.Handler
import android.os.Looper
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.sync.withLock
import kotlin.concurrent.thread

/** Reconnaît le retour du réseau : absent, puis là. Un passage du Wi-Fi au réseau mobile n'en est pas un. */
internal class NetworkReturn(private var up: Boolean) {
    fun seen(now: Boolean): Boolean = (now && !up).also { up = now }
}

/**
 * Appelle [back] quand le réseau revient pendant que l'écran est ouvert : [Envoi] envoie les saisies sans rien dire à
 * l'écran, qui resterait « Hors ligne ». Sur le fil de l'écran ; rend de quoi arrêter.
 */
fun onNetworkReturn(context: Context, back: () -> Unit): () -> Unit {
    val net = context.getSystemService(ConnectivityManager::class.java)
    fun works(c: NetworkCapabilities?) = c?.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED) == true
    val state = NetworkReturn(works(net.getNetworkCapabilities(net.activeNetwork)))
    val callback = object : ConnectivityManager.NetworkCallback() {
        override fun onCapabilitiesChanged(network: Network, capabilities: NetworkCapabilities) {
            if (state.seen(works(capabilities))) back()
        }
        override fun onLost(network: Network) {
            state.seen(false)
        }
    }
    net.registerDefaultNetworkCallback(callback, Handler(Looper.getMainLooper()))
    return { net.unregisterNetworkCallback(callback) }
}

/**
 * Envoie les saisies en attente quand le réseau revient, appli fermée. Android lance ce travail dès qu'une
 * connexion existe et le relance, en espaçant, tant qu'il reste quelque chose.
 * Il survit à un redémarrage du téléphone (travail persistant, permission de démarrage).
 *
 * Le même travail, périodique ([schedulePeriodic]), relit aussi le dernier projet ouvert et ceux des widgets :
 * leur solde reste à jour sans ouvrir l'appli.
 */
class Envoi : JobService() {
    override fun onStartJob(params: JobParameters): Boolean {
        stopped.remove(params.jobId)
        thread {
            var again = true // une panne imprévue (coffre, base) se réessaie aussi
            try {
                val session = Session(applicationContext)
                val base = Base.get(applicationContext)
                val server = session.server
                val token = session.token
                again = false
                if (server != null && token != null) {
                    val api = Api(server, token)
                    val periodic = params.jobId == PERIODIC
                    val shown = if (periodic) listOfNotNull(session.lastProject) + Widget.prefs(applicationContext).all.values.filterIsInstance<String>() else emptyList()
                    for (pid in (base.waitingProjects() + shown).distinct()) {
                        if (params.jobId in stopped) break
                        val e = runCatching { runBlocking { syncTurn.withLock { synchronize(pid, base, api) } } }.exceptionOrNull()
                        // Jeton révoqué : inutile d'insister, la personne se reconnectera.
                        // Le travail périodique revient de lui-même : pas de nouvel essai rapproché.
                        if (e != null && !(e is ApiException && e.status == 401) && !periodic) again = true
                    }
                }
            } finally {
                jobFinished(params, again)
            }
        }
        return true
    }

    // Interrompu (réseau reperdu, ou remplacé par un travail plus récent) : le fil s'arrête au projet suivant.
    override fun onStopJob(params: JobParameters): Boolean {
        stopped.add(params.jobId)
        return true
    }

    // Par travail : l'envoi et le travail périodique peuvent tourner ensemble sur ce même service.
    private val stopped = java.util.concurrent.ConcurrentHashMap.newKeySet<Int>()

    companion object {
        private const val PERIODIC = 2

        /** Toutes les six heures environ, avec du réseau et de la batterie, quand Android le juge bon ; retiré si le réglage est coupé. */
        fun schedulePeriodic(context: Context) {
            runCatching {
                val scheduler = context.getSystemService(JobScheduler::class.java)
                if (!Session(context).backgroundSync) return scheduler.cancel(PERIODIC)
                // Déjà prévu : le reprogrammer repousserait l'échéance. Celui d'une version d'avant, non persistant, est remplacé.
                if (scheduler.getPendingJob(PERIODIC)?.isPersisted == true) return
                scheduler.schedule(
                    JobInfo.Builder(PERIODIC, ComponentName(context, Envoi::class.java))
                        .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY).setRequiresBatteryNotLow(true)
                        .setPeriodic(6 * 60 * 60 * 1000L).setPersisted(true).build(),
                )
            }
        }

        fun schedule(context: Context) {
            val job = JobInfo.Builder(1, ComponentName(context, Envoi::class.java))
                .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY).setPersisted(true)
                .build()
            // Un refus d'Android ne doit pas faire tomber la saisie : elle partira à la prochaine ouverture.
            runCatching { context.getSystemService(JobScheduler::class.java).schedule(job) }
        }
    }
}
