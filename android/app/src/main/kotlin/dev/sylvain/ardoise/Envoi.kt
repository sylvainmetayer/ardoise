package dev.sylvain.ardoise

import android.app.job.JobInfo
import android.app.job.JobParameters
import android.app.job.JobScheduler
import android.app.job.JobService
import android.content.ComponentName
import android.content.Context
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.sync.withLock
import kotlin.concurrent.thread

/**
 * Envoie les saisies en attente quand le réseau revient, appli fermée. Android lance ce travail dès qu'une
 * connexion existe et le relance, en espaçant, tant qu'il reste quelque chose.
 * shortcut: le travail ne survit pas à un redémarrage du téléphone (il faudrait la permission de démarrage) ;
 * les saisies partent alors à la prochaine ouverture de l'appli.
 */
class Envoi : JobService() {
    override fun onStartJob(params: JobParameters): Boolean {
        stopped = false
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
                    for (pid in base.waitingProjects()) {
                        if (stopped) break
                        val e = runCatching { runBlocking { syncTurn.withLock { synchronize(pid, base, api) } } }.exceptionOrNull()
                        // Jeton révoqué : inutile d'insister, la personne se reconnectera.
                        if (e != null && !(e is ApiException && e.status == 401)) again = true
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
        stopped = true
        return true
    }

    @Volatile private var stopped = false

    companion object {
        fun schedule(context: Context) {
            val job = JobInfo.Builder(1, ComponentName(context, Envoi::class.java))
                .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY)
                .build()
            // Un refus d'Android ne doit pas faire tomber la saisie : elle partira à la prochaine ouverture.
            runCatching { context.getSystemService(JobScheduler::class.java).schedule(job) }
        }
    }
}
