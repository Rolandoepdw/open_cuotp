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
import com.opencuotp.worker.net.UrlTools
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
        private const val REPLAY_WINDOW_MS = 24L * 60 * 60 * 1000
        private const val STALE_SENDING_MS = 120_000L
        private const val REPLAY_LIMIT = 500
        private const val HANDSHAKE_TIMEOUT_MS = 15_000L

        @Volatile
        private var instance: WorkerService? = null

        fun onLocalJobChanged(attemptId: String) {
            instance?.handleLocalJobChanged(attemptId)
        }

        /** Starts the foreground service if the phone is paired and the worker is enabled. */
        fun ensureRunning(context: Context) {
            val prefs = Prefs(context)
            if (!prefs.paired || !prefs.workerEnabled || prefs.authRejected) return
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

    /** Monotonic id of the active connection attempt; stale callbacks are ignored. */
    private var activeAttempt = 0L
    private var attemptSeq = 0L

    /** Identifies the current opened connection so committed-job recovery runs once per welcome/config. */
    private var connectionGen = 0L
    private var recoveryDoneGen = 0L

    /** server_time - phone clock, so expiry checks do not trust the phone clock. */
    @Volatile
    private var serverOffsetMs = 0L
    @Volatile
    private var serverOffsetKnown = false

    private var reconnectJob: Job? = null
    private var heartbeatJob: Job? = null
    private var replayJob: Job? = null
    private var handshakeJob: Job? = null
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

        // Resolve leftovers from a previous process: stale sends stay ambiguous
        // (a late SENT/DELIVERED receipt can still resolve them) and old rows
        // are pruned. Committed jobs are recovered only after server time is
        // known from welcome/config on the live connection.
        scope.launch {
            try {
                sweepStaleSending()
                jobStore.prune()
            } catch (e: Exception) {
                WorkerLog.add("No se pudo recuperar la cola: ${e.message}")
            }
        }
        instance = this
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (!prefs.paired || !prefs.workerEnabled || prefs.authRejected) {
            WorkerLog.updateStatus(if (prefs.authRejected) "Token rechazado" else "Sin configurar")
            stopSelf()
            return START_NOT_STICKY
        }
        startForegroundCompat(if (connected) "Conectado y escuchando" else "Conectando con el servidor…")
        if (networkCallback == null) registerNetworkCallback()
        ensureConnection()
        if (connected) updateNotification("Conectado y escuchando")
        return START_STICKY
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onDestroy() {
        WorkerLog.add("Servicio detenido")
        if (WorkerLog.status != "Token rechazado") {
            WorkerLog.updateStatus("Servicio detenido")
        }
        if (instance === this) instance = null
        heartbeatJob?.cancel()
        reconnectJob?.cancel()
        replayJob?.cancel()
        val closingSocket = synchronized(this) {
            activeAttempt = 0
            handshakeJob?.cancel()
            handshakeJob = null
            connected = false
            connecting = false
            socket.also { socket = null }
        }
        try {
            closingSocket?.close(1000, "service stopping")
        } catch (_: Exception) {
        }
        unregisterNetworkCallback()
        try {
            wakeLock?.let { if (it.isHeld) it.release() }
        } catch (_: Exception) {
        }
        scope.cancel()
        try {
            jobStore.close()
        } catch (_: Exception) {
        }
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
                    if (!connected && prefs.paired && prefs.workerEnabled && !prefs.authRejected) {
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

    private fun serverNowMs(): Long = System.currentTimeMillis() + serverOffsetMs

    private fun ensureConnection() {
        if (!prefs.paired || !prefs.workerEnabled || prefs.authRejected) return
        val url = prefs.wsUrl
        val token = prefs.deviceToken
        if (url.isEmpty() || token.isEmpty()) return
        if (!UrlTools.isValidPairingWsUrl(prefs.serverUrl, url)) {
            WorkerLog.add("Configuración del servidor inconsistente; desvincula y empareja de nuevo")
            WorkerLog.updateStatus("Configuración inválida")
            heartbeatJob?.cancel()
            reconnectJob?.cancel()
            stopSelf()
            return
        }
        val attemptId: Long
        synchronized(this) {
            if (connected || connecting || prefs.authRejected) return
            connecting = true
            attemptId = ++attemptSeq
            activeAttempt = attemptId
        }
        WorkerLog.updateStatus("Conectando…")
        updateNotification("Conectando con el servidor…")
        startHandshakeWatchdog(attemptId)
        val request = try {
            Request.Builder()
                .url(url)
                .header("Authorization", "Bearer $token")
                .build()
        } catch (e: Exception) {
            failConnectionAttempt(attemptId, "bad_url", "URL de WebSocket inválida: ${e.message}")
            return
        }
        try {
            val webSocket = httpClient.newWebSocket(request, SocketListener(attemptId))
            val stale = synchronized(this) {
                if (activeAttempt != attemptId) {
                    true
                } else {
                    socket = webSocket
                    false
                }
            }
            if (stale) {
                try {
                    webSocket.close(1000, "stale attempt")
                } catch (_: Exception) {
                }
            }
        } catch (e: Exception) {
            failConnectionAttempt(attemptId, "connect_error", "No se pudo iniciar la conexión: ${e.message}")
        }
    }

    /** Bounds the TCP/TLS/HTTP-upgrade phase; cleared as soon as the socket opens. */
    private fun startHandshakeWatchdog(attemptId: Long) {
        val job = scope.launch {
            delay(HANDSHAKE_TIMEOUT_MS)
            onHandshakeTimeout(attemptId)
        }
        synchronized(this) {
            if (activeAttempt == attemptId) {
                handshakeJob?.cancel()
                handshakeJob = job
            } else {
                job.cancel()
            }
        }
    }

    private fun onHandshakeTimeout(attemptId: Long) {
        val pendingSocket: WebSocket?
        synchronized(this) {
            if (activeAttempt != attemptId || connected) return
            activeAttempt = 0
            connecting = false
            handshakeJob = null
            pendingSocket = socket
            socket = null
        }
        try {
            pendingSocket?.cancel()
        } catch (_: Exception) {
        }
        WorkerLog.add("Tiempo de espera agotado al conectar")
        scheduleReconnect("handshake_timeout")
    }

    private fun failConnectionAttempt(attemptId: Long, reason: String, logMessage: String) {
        synchronized(this) {
            if (activeAttempt != attemptId) return
            activeAttempt = 0
            connecting = false
            connected = false
            handshakeJob?.cancel()
            handshakeJob = null
        }
        WorkerLog.add(logMessage)
        scheduleReconnect(reason)
    }

    private fun scheduleReconnect(reason: String) {
        if (!prefs.workerEnabled || prefs.authRejected) return
        heartbeatJob?.cancel()
        val waitMs = backoffMs + Random.nextLong(0, 500)
        backoffMs = (backoffMs * 2).coerceAtMost(30_000L)
        WorkerLog.updateStatus("Reconectando en ${waitMs / 1000.0} s")
        if (reason.isNotEmpty()) WorkerLog.add("Conexión perdida ($reason); reintento en ${waitMs / 1000.0} s")
        updateNotification("Reconectando…")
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
                try {
                    sweepStaleSending()
                    jobStore.prune()
                } catch (_: Exception) {
                }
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

    private fun handleSocketOpen(attemptId: Long, webSocket: WebSocket) {
        val opened = synchronized(this) {
            if (activeAttempt != attemptId) {
                false
            } else {
                socket = webSocket
                connected = true
                connecting = false
                connectionGen += 1
                handshakeJob?.cancel()
                handshakeJob = null
                true
            }
        }
        if (!opened) {
            try {
                webSocket.close(1000, "stale attempt")
            } catch (_: Exception) {
            }
            return
        }
        if (prefs.authRejected) prefs.authRejected = false
        backoffMs = 1500L
        WorkerLog.updateStatus("Conectado")
        WorkerLog.add("Conectado al servidor")
        updateNotification("Conectado y escuchando")
        sendText(Wire.hello(this, appVersionName()))
        startHeartbeat()
        replayRecent()
    }

    private fun isCurrentAttempt(attemptId: Long, webSocket: WebSocket): Boolean = synchronized(this) {
        activeAttempt == attemptId && (socket == null || socket === webSocket)
    }

    private fun handleSocketClosed(attemptId: Long, webSocket: WebSocket?, reason: String) {
        synchronized(this) {
            if (activeAttempt != attemptId) return
            if (socket != null && webSocket != null && socket !== webSocket) return
            socket = null
            connected = false
            connecting = false
            activeAttempt = 0
            handshakeJob?.cancel()
            handshakeJob = null
        }
        scheduleReconnect(reason)
    }

    /** 401/403 means the device token is no longer valid; stop retrying forever. */
    private fun handleAuthRejected(code: Int) {
        WorkerLog.add("Servidor rechazó el token ($code); vuelve a emparejar")
        WorkerLog.updateStatus("Token rechazado")
        prefs.markAuthRejected()
        val rejectedSocket: WebSocket?
        synchronized(this) {
            connected = false
            connecting = false
            activeAttempt = 0
            handshakeJob?.cancel()
            handshakeJob = null
            rejectedSocket = socket
            socket = null
        }
        heartbeatJob?.cancel()
        reconnectJob?.cancel()
        try {
            rejectedSocket?.close(1000, "auth rejected")
        } catch (_: Exception) {
        }
        stopSelf()
    }

    private fun handleIncoming(text: String) {
        val obj = try {
            JSONObject(text)
        } catch (_: Exception) {
            return
        }
        when (obj.optString("type")) {
            "welcome" -> {
                applyServerTime(obj)
                WorkerLog.add("Servidor listo (${obj.optString("device_id")})")
                scheduleRecoverCommittedJobs()
            }
            "config" -> {
                applyServerTime(obj)
                val seconds = obj.optInt("heartbeat_interval_seconds", 15).coerceIn(5, 120)
                prefs.heartbeatMs = seconds * 1000L
                if (connected) startHeartbeat()
                scheduleRecoverCommittedJobs()
            }
            "job_offer" -> handleOffer(obj)
            "job_commit" -> handleCommit(obj)
            "heartbeat_ack" -> applyServerTime(obj)
            else -> Unit
        }
    }

    private fun applyServerTime(obj: JSONObject) {
        val serverTime = obj.optLong("server_time", 0L)
        if (serverTime > 0) {
            serverOffsetMs = serverTime - System.currentTimeMillis()
            serverOffsetKnown = true
        }
    }

    /** Runs committed-job recovery once per connection after welcome/config sets server time. */
    private fun scheduleRecoverCommittedJobs() {
        if (!connected || !serverOffsetKnown) return
        val shouldRun = synchronized(this) {
            if (connectionGen == 0L || recoveryDoneGen == connectionGen) {
                false
            } else {
                recoveryDoneGen = connectionGen
                true
            }
        }
        if (!shouldRun) return
        scope.launch {
            try {
                recoverCommittedJobs()
            } catch (e: Exception) {
                WorkerLog.add("No se pudo recuperar la cola: ${e.message}")
            }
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
        if (expiresAt > 0 && serverNowMs() >= expiresAt - 200) {
            sendText(Wire.jobReject(jobId, attemptId, "expired"))
            return
        }
        val existing = jobStore.get(attemptId)
        if (existing == null) {
            jobStore.insertAccepted(jobId, attemptId, phone, body, slot, expiresAt)
            WorkerLog.add("Orden recibida · SIM ${slot + 1} · ${maskPhone(phone)}")
        }
        sendText(Wire.jobAccept(jobId, attemptId))
    }

    private fun handleCommit(obj: JSONObject) {
        val attemptId = obj.optString("attempt_id")
        if (attemptId.isEmpty()) return
        val job = jobStore.get(attemptId) ?: return
        if (job.expiresAt > 0 && serverNowMs() >= job.expiresAt) {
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
                WorkerLog.add("SMS en curso · SIM ${job.slot + 1} · ${maskPhone(job.phone)}")
            }
            is SmsSender.StartResult.Failed -> {
                if (jobStore.markFailed(job.attemptId, result.reason)) {
                    WorkerLog.add("No se pudo iniciar el SMS: ${result.reason}")
                    pushJobState(job.attemptId)
                }
            }
        }
    }

    /**
     * Stale `sending` rows are ambiguous: the SMS may already have left the
     * phone even if the SENT broadcast was delayed or lost. Keep them
     * non-terminal (late SENT/DELIVERED receipts still resolve them) and only
     * refresh updated_at so later sweeps do not log the same row every tick.
     * JobStore.prune ages ambiguous rows by created_at, so this refresh cannot
     * keep them past the 24h bound.
     */
    private fun sweepStaleSending() {
        val stale = jobStore.listStaleSending(System.currentTimeMillis() - STALE_SENDING_MS)
        for (job in stale) {
            if (jobStore.touchSending(job.attemptId)) {
                WorkerLog.add("Envío sin confirmación local; estado ambiguo")
            }
        }
    }

    /** Re-attempts jobs that were committed but not yet handed to SmsManager. */
    private fun recoverCommittedJobs() {
        val now = serverNowMs()
        for (job in jobStore.listCommitted()) {
            if (job.expiresAt > 0 && now >= job.expiresAt) {
                if (jobStore.markFailed(job.attemptId, "expired")) {
                    WorkerLog.add("Orden vencida antes de enviar")
                    pushJobState(job.attemptId)
                }
            } else {
                startSmsForJob(job)
            }
        }
    }

    /**
     * Replays every terminal job from the last 24 h on each reconnect. The
     * server is idempotent per attempt_id and OkHttp's send() only means
     * "queued", so replaying without a synced flag is what guarantees a frame
     * is never lost when the socket drops right after enqueueing.
     */
    private fun replayRecent() {
        replayJob?.cancel()
        replayJob = scope.launch {
            try {
                val since = System.currentTimeMillis() - REPLAY_WINDOW_MS
                val recent = jobStore.listReplayable(since, REPLAY_LIMIT)
                for (job in recent) {
                    if (!connected) break
                    for (ev in Wire.jobEvents(job)) {
                        if (!sendText(ev)) return@launch
                    }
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
            try {
                if (connected) {
                    pushJobState(attemptId)
                } else {
                    val job = jobStore.get(attemptId) ?: return@launch
                    WorkerLog.updateLastSend(lastSendLabel(job))
                }
            } catch (_: Exception) {
                // Service is shutting down or the DB was already closed.
            }
        }
    }

    /** Sends the latest state (and its idempotent prefix) over the live socket. */
    private fun pushJobState(attemptId: String) {
        if (!::jobStore.isInitialized) return
        val job = jobStore.get(attemptId) ?: return
        WorkerLog.updateLastSend(lastSendLabel(job))
        if (!connected) return
        for (ev in Wire.jobEvents(job)) {
            if (!sendText(ev)) break
        }
    }

    private fun lastSendLabel(job: LocalJob): String = when (job.state) {
        "delivered" -> "Último SMS: entregado"
        "sent" -> "Último SMS: enviado"
        "failed" -> if (job.deliveryCode != null) "Último SMS: falló la entrega" else "Último SMS: falló el envío"
        else -> "Último SMS: ${job.state}"
    }

    private fun appVersionName(): String {
        return try {
            val info = packageManager.getPackageInfo(packageName, 0)
            info.versionName ?: "1.0.0"
        } catch (_: PackageManager.NameNotFoundException) {
            "1.0.0"
        }
    }

    private fun maskPhone(phone: String): String {
        return if (phone.length > 4) "***${phone.takeLast(4)}" else phone
    }

    private inner class SocketListener(private val attemptId: Long) : WebSocketListener() {
        override fun onOpen(webSocket: WebSocket, response: Response) {
            if (!isCurrentAttempt(attemptId, webSocket)) {
                try {
                    webSocket.close(1000, "stale attempt")
                } catch (_: Exception) {
                }
                return
            }
            handleSocketOpen(attemptId, webSocket)
        }

        override fun onMessage(webSocket: WebSocket, text: String) {
            if (!isCurrentAttempt(attemptId, webSocket)) return
            try {
                handleIncoming(text)
            } catch (e: Exception) {
                WorkerLog.add("Mensaje del servidor inválido: ${e.message}")
            }
        }

        override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
            try {
                webSocket.close(1000, null)
            } catch (_: Exception) {
            }
        }

        override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
            if (!isCurrentAttempt(attemptId, webSocket)) return
            if (code == 4001) WorkerLog.add("Otra sesión reemplazó esta conexión")
            handleSocketClosed(attemptId, webSocket, "cerrado $code")
        }

        override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
            if (!isCurrentAttempt(attemptId, webSocket)) return
            val code = response?.code
            if (code == 401 || code == 403) {
                handleAuthRejected(code)
                return
            }
            WorkerLog.add("Sin conexión: ${t.message ?: t.javaClass.simpleName}")
            handleSocketClosed(attemptId, webSocket, "error ${code ?: ""}".trim())
        }
    }
}
