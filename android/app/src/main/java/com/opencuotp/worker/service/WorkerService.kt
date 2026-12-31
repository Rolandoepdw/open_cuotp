package com.opencuotp.worker.service

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.net.ConnectivityManager
import android.net.Network
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import com.opencuotp.worker.R
import com.opencuotp.worker.data.JobStore
import com.opencuotp.worker.data.LocalJob
import com.opencuotp.worker.data.Prefs
import com.opencuotp.worker.net.Wire
import com.opencuotp.worker.sms.SmsSender
import com.opencuotp.worker.ui.MainActivity
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import org.json.JSONObject
import java.util.concurrent.TimeUnit
import kotlin.random.Random

/**
 * Persistent foreground worker: maintains the WebSocket to the OpenCuOTP
 * server, executes SMS jobs through the requested SIM and reports outcomes.
 */
class WorkerService : Service() {

    companion object {
        private const val CHANNEL_ID = "opencuotp_worker"
        private const val NOTIF_ID = 4101
        private const val TAG = "OpenCuOTP"

        @Volatile
        private var instance: WorkerService? = null

        fun onLocalJobChanged(attemptId: String) {
            instance?.handleLocalJobChanged(attemptId)
        }

        /** Starts the foreground service if the phone is paired and the worker is enabled. */
        fun ensureRunning(context: Context) {
            val prefs = Prefs(context)
            if (!prefs.paired || !prefs.workerEnabled) return
            try {
                ContextCompat.startForegroundService(context, Intent(context, WorkerService::class.java))
            } catch (e: Exception) {
                WorkerLog.add("No se pudo iniciar el servicio: ${e.message}")
            }
        }
    }

    private lateinit var prefs: Prefs
    private lateinit var jobStore: JobStore
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    @Volatile
    private var socket: WebSocket? = null

    @Volatile
    private var connected = false

    @Volatile
    private var connecting = false

    private var reconnectJob: Job? = null
    private var heartbeatJob: Job? = null
    private var replayJob: Job? = null
    private var backoffMs = 1500L
    private var wakeLock: PowerManager.WakeLock? = null
    private var networkCallback: ConnectivityManager.NetworkCallback? = null

    private val httpClient: OkHttpClient by lazy {
        OkHttpClient.Builder()
            .connectTimeout(15, TimeUnit.SECONDS)
            .readTimeout(0, TimeUnit.MILLISECONDS)
            .writeTimeout(20, TimeUnit.SECONDS)
            .pingInterval(20, TimeUnit.SECONDS)
            .retryOnConnectionFailure(true)
            .build()
    }

    override fun onCreate() {
        super.onCreate()
        prefs = Prefs(this)
        jobStore = JobStore(this)
        createNotificationChannel()
        acquireWakeLock()
        WorkerLog.updateStatus("Iniciando")
        WorkerLog.add("Servicio iniciado")

        // Recover jobs that received a commit before the process died but had
        // not reached SmsManager yet. Safe: the server never reassigns past commit.
        scope.launch {
            try {
                jobStore.prune()
                recoverCommittedJobs()
            } catch (e: Exception) {
                WorkerLog.add("No se pudo recuperar la cola: ${e.message}")
            }
        }
        instance = this
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (!prefs.paired || !prefs.workerEnabled) {
            WorkerLog.updateStatus("Sin configurar")
            stopSelf()
            return START_NOT_STICKY
        }
        startForegroundCompat("Conectando con el servidorâ€¦")
        if (networkCallback == null) registerNetworkCallback()
        ensureConnection()
        return START_STICKY
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onDestroy() {
        WorkerLog.add("Servicio detenido")
        WorkerLog.updateStatus("Servicio detenido")
        if (instance === this) instance = null
        heartbeatJob?.cancel()
        reconnectJob?.cancel()
        replayJob?.cancel()
        try {
            socket?.close(1000, "service stopping")
        } catch (_: Exception) {
        }
        socket = null
        connected = false
        connecting = false
        unregisterNetworkCallback()
        try {
            wakeLock?.let { if (it.isHeld) it.release() }
        } catch (_: Exception) {
        }
        scope.cancel()
        jobStore.close()
        super.onDestroy()
    }

    // --- Foreground notification ---------------------------------------------

    private fun createNotificationChannel() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val nm = getSystemService(NotificationManager::class.java) ?: return
            if (nm.getNotificationChannel(CHANNEL_ID) != null) return
            val channel = NotificationChannel(
                CHANNEL_ID,
                getString(R.string.channel_name),
                NotificationManager.IMPORTANCE_LOW
            ).apply {
                description = getString(R.string.channel_desc)
                setShowBadge(false)
                lockscreenVisibility = Notification.VISIBILITY_PRIVATE
            }
            nm.createNotificationChannel(channel)
        }
    }

    private fun buildNotification(text: String): Notification {
        val contentIntent = PendingIntent.getActivity(
            this,
            0,
            Intent(this, MainActivity::class.java).apply {
                addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP)
            },
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )
        return NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_stat_otp)
            .setContentTitle(getString(R.string.notif_title))
            .setContentText(text)
            .setContentIntent(contentIntent)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setCategory(NotificationCompat.CATEGORY_SERVICE)
            .setPriority(NotificationCompat.PRIORITY_LOW)
            .build()
    }

    private fun startForegroundCompat(text: String) {
        val notification = buildNotification(text)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            startForeground(NOTIF_ID, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
        } else {
            startForeground(NOTIF_ID, notification)
        }
    }

    private fun updateNotification(text: String) {
        try {
            val nm = getSystemService(NotificationManager::class.java) ?: return
            nm.notify(NOTIF_ID, buildNotification(text))
        } catch (_: SecurityException) {
            // POST_NOTIFICATIONS may be denied; the foreground service still runs.
        }
    }

    private fun acquireWakeLock() {
        try {
            val pm = getSystemService(PowerManager::class.java) ?: return
            wakeLock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "$TAG:worker").apply {
                setReferenceCounted(false)
                acquire()
            }
        } catch (_: Exception) {
        }
    }

    private fun registerNetworkCallback() {
        try {
            val cm = getSystemService(ConnectivityManager::class.java) ?: return
            val cb = object : ConnectivityManager.NetworkCallback() {
                override fun onAvailable(network: Network) {
                    if (!connected && prefs.paired) {
                        backoffMs = 1500L
                        reconnectJob?.cancel()
                        ensureConnection()
                    }
                }
            }
            cm.registerDefaultNetworkCallback(cb)
            networkCallback = cb
        } catch (_: Exception) {
        }
    }

    private fun unregisterNetworkCallback() {
        try {
            val cm = getSystemService(ConnectivityManager::class.java)
            networkCallback?.let { cm?.unregisterNetworkCallback(it) }
        } catch (_: Exception) {
        }
        networkCallback = null
    }

    // --- Connection loop ------------------------------------------------------

    private fun ensureConnection() {
        if (!prefs.paired) return
        synchronized(this) {
            if (connected || connecting) return
            connecting = true
        }
        val url = prefs.wsUrl
        val token = prefs.deviceToken
        if (url.isEmpty() || token.isEmpty()) {
            connecting = false
            return
        }
        WorkerLog.updateStatus("Conectandoâ€¦")
        updateNotification("Conectando con el servidorâ€¦")
        try {
            val request = Request.Builder()
                .url(url)
                .header("Authorization", "Bearer $token")
                .build()
            socket = httpClient.newWebSocket(request, SocketListener())
        } catch (e: Exception) {
            connecting = false
            WorkerLog.add("URL de WebSocket invÃ¡lida: ${e.message}")
            scheduleReconnect("bad_url")
        }
    }

    private fun scheduleReconnect(reason: String) {
        synchronized(this) {
            connected = false
            connecting = false
        }
        heartbeatJob?.cancel()
        val waitMs = backoffMs + Random.nextLong(0, 500)
        backoffMs = (backoffMs * 2).coerceAtMost(30_000L)
        WorkerLog.updateStatus("Reconectando en ${waitMs / 1000.0} s")
        if (reason.isNotEmpty()) WorkerLog.add("ConexiÃ³n perdida ($reason); reintento en ${waitMs / 1000.0} s")
        updateNotification("Reconectandoâ€¦")
        reconnectJob?.cancel()
        reconnectJob = scope.launch {
            delay(waitMs)
            ensureConnection()
        }
    }

    private fun startHeartbeat() {
        heartbeatJob?.cancel()
        heartbeatJob = scope.launch {
            while (isActive && connected) {
                delay(prefs.heartbeatMs)
                if (!connected) break
                sendText(Wire.heartbeat(this@WorkerService))
            }
        }
    }

    private fun sendText(text: String): Boolean {
        val sock = socket ?: return false
        return try {
            sock.send(text)
        } catch (_: Exception) {
            false
        }
    }

    private fun handleSocketOpen(webSocket: WebSocket) {
        synchronized(this) {
            connected = true
            connecting = false
        }
        backoffMs = 1500L
        WorkerLog.updateStatus("Conectado")
        WorkerLog.add("Conectado al servidor")
        updateNotification("Conectado y escuchando")
        sendText(Wire.hello(this, appVersionName()))
        startHeartbeat()
        replayPending()
    }

    private fun handleSocketClosed(reason: String) {
        if (socket == null) return
        socket = null
        scheduleReconnect(reason)
    }

    private fun handleIncoming(text: String) {
        val obj = try {
            JSONObject(text)
        } catch (_: Exception) {
            return
        }
        when (obj.optString("type")) {
            "welcome" -> WorkerLog.add("Servidor listo (${obj.optString("device_id")})")
            "config" -> {
                val seconds = obj.optInt("heartbeat_interval_seconds", 15).coerceIn(5, 120)
                prefs.heartbeatMs = seconds * 1000L
                if (connected) startHeartbeat()
            }
            "job_offer" -> handleOffer(obj)
            "job_commit" -> handleCommit(obj)
            "heartbeat_ack" -> Unit
            else -> Unit
        }
    }

    private fun handleOffer(obj: JSONObject) {
        val jobId = obj.optString("job_id")
        val attemptId = obj.optString("attempt_id")
        val phone = obj.optString("phone")
        val body = obj.optString("body")
        val slot = obj.optInt("slot", -1)
        val expiresAt = obj.optLong("expires_at", 0L)
        if (jobId.isEmpty() || attemptId.isEmpty() || phone.isEmpty() || body.isEmpty() || slot !in 0..1) return
        val now = System.currentTimeMillis()
        if (expiresAt > 0 && now >= expiresAt - 200) {
            sendText(Wire.jobReject(jobId, attemptId, "expired"))
            return
        }
        val existing = jobStore.get(attemptId)
        if (existing == null) {
            jobStore.insertAccepted(jobId, attemptId, phone, body, slot, expiresAt)
            WorkerLog.add("Orden recibida Â· SIM ${slot + 1} Â· ${maskPhone(phone)}")
        }
        sendText(Wire.jobAccept(jobId, attemptId))
    }

    private fun handleCommit(obj: JSONObject) {
        val attemptId = obj.optString("attempt_id")
        if (attemptId.isEmpty()) return
        val job = jobStore.get(attemptId) ?: return
        if (job.expiresAt > 0 && System.currentTimeMillis() >= job.expiresAt) {
            if (jobStore.markFailed(attemptId, "expired")) {
                WorkerLog.add("Orden vencida antes de enviar")
                pushJobState(attemptId)
            }
            return
        }
        if (jobStore.transitionAcceptedToCommitted(attemptId)) {
            startSmsForJob(job)
        }
    }

    private fun startSmsForJob(job: LocalJob) {
        if (!jobStore.markSending(job.attemptId)) return
        sendText(Wire.jobStarted(job.jobId, job.attemptId))
        when (val result = SmsSender.send(this, job.attemptId, job.jobId, job.slot, job.phone, job.body)) {
            is SmsSender.StartResult.Started -> {
                WorkerLog.add("SMS en curso Â· SIM ${job.slot + 1} Â· ${maskPhone(job.phone)}")
            }
            is SmsSender.StartResult.Failed -> {
                if (jobStore.markFailed(job.attemptId, result.reason)) {
                    WorkerLog.add("No se pudo iniciar el SMS: ${result.reason}")
                    pushJobState(job.attemptId)
                }
            }
        }
    }

    /** Re-attempts jobs that were committed but not yet handed to SmsManager. */
    private fun recoverCommittedJobs() {
        val now = System.currentTimeMillis()
        for (job in jobStore.listCommitted()) {
            if (job.expiresAt > 0 && now >= job.expiresAt) {
                if (jobStore.markFailed(job.attemptId, "expired")) {
                    WorkerLog.add("Orden vencida antes de enviar")
                }
            } else {
                startSmsForJob(job)
            }
        }
    }

    private fun replayPending() {
        replayJob?.cancel()
        replayJob = scope.launch {
            try {
                val pending = jobStore.listUnsynced()
                for (job in pending) {
                    if (!connected) break
                    val events = Wire.jobEvents(job)
                    if (events.isEmpty()) {
                        jobStore.markSynced(job.attemptId)
                        continue
                    }
                    var allQueued = true
                    for (ev in events) {
                        if (!sendText(ev)) {
                            allQueued = false
                            break
                        }
                    }
                    if (allQueued) jobStore.markSynced(job.attemptId)
                }
                jobStore.prune()
            } catch (e: Exception) {
                WorkerLog.add("Error sincronizando cola: ${e.message}")
            }
        }
    }

    /** Called by SmsStatusReceiver (possibly on main thread) after persisting a state change. */
    fun handleLocalJobChanged(attemptId: String) {
        scope.launch {
            if (connected) pushJobState(attemptId)
            else {
                // Will be replayed from the DB on the next connection.
                val job = jobStore.get(attemptId) ?: return@launch
                WorkerLog.updateLastSend(lastSendLabel(job))
            }
        }
    }

    /** Sends the latest state (and its idempotent prefix) over the live socket. */
    private fun pushJobState(attemptId: String) {
        val job = jobStore.get(attemptId) ?: return
        WorkerLog.updateLastSend(lastSendLabel(job))
        if (!connected) return
        for (ev in Wire.jobEvents(job)) {
            if (!sendText(ev)) break
        }
    }

    private fun lastSendLabel(job: LocalJob): String = when (job.state) {
        "delivered" -> "Ãšltimo SMS: entregado"
        "sent" -> "Ãšltimo SMS: enviado"
        "failed" -> if (job.sentCode != null) "Ãšltimo SMS: fallÃ³ la entrega" else "Ãšltimo SMS: fallÃ³ el envÃ­o"
        else -> "Ãšltimo SMS: ${job.state}"
    }

    private fun appVersionName(): String {
        return try {
            val pm = packageManager
            val info = pm.getPackageInfo(packageName, 0)
            info.versionName ?: "1.0.0"
        } catch (_: PackageManager.NameNotFoundException) {
            "1.0.0"
        }
    }

    private fun maskPhone(phone: String): String {
        return if (phone.length > 4) "***${phone.takeLast(4)}" else phone
    }

    private inner class SocketListener : WebSocketListener() {
        override fun onOpen(webSocket: WebSocket, response: Response) {
            if (webSocket !== socket) return
            handleSocketOpen(webSocket)
        }

        override fun onMessage(webSocket: WebSocket, text: String) {
            if (webSocket !== socket) return
            try {
                handleIncoming(text)
            } catch (e: Exception) {
                WorkerLog.add("Mensaje del servidor invÃ¡lido: ${e.message}")
            }
        }

        override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
            try {
                webSocket.close(1000, null)
            } catch (_: Exception) {
            }
        }

        override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
            if (webSocket !== socket) return
            if (code == 4001) WorkerLog.add("Otra sesiÃ³n reemplazÃ³ esta conexiÃ³n")
            handleSocketClosed("cerrado $code")
        }

        override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
            if (webSocket !== socket) return
            val code = response?.code
            if (code == 401 || code == 403) {
                WorkerLog.add("Servidor rechazÃ³ el token ($code); vuelve a emparejar")
            } else {
                WorkerLog.add("Sin conexiÃ³n: ${t.message ?: t.javaClass.simpleName}")
            }
            handleSocketClosed("error ${code ?: ""}".trim())
        }
    }
}

