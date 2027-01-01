package com.opencuotp.worker.ui

import android.Manifest
import android.content.Intent
import android.content.pm.ApplicationInfo
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.PowerManager
import android.provider.Settings
import android.view.View
import android.widget.ProgressBar
import android.widget.TextView
import androidx.activity.result.contract.ActivityResultContracts
import androidx.appcompat.app.AlertDialog
import androidx.appcompat.app.AppCompatActivity
import androidx.core.content.ContextCompat
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.updatePadding
import com.google.android.material.button.MaterialButton
import com.google.android.material.textfield.TextInputEditText
import com.journeyapps.barcodescanner.ScanContract
import com.journeyapps.barcodescanner.ScanOptions
import com.opencuotp.worker.R
import com.opencuotp.worker.data.JobStore
import com.opencuotp.worker.data.Prefs
import com.opencuotp.worker.net.QrPayload
import com.opencuotp.worker.net.UrlTools
import com.opencuotp.worker.service.WorkerLog
import com.opencuotp.worker.service.WorkerService
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import org.json.JSONObject
import java.io.IOException
import java.util.concurrent.TimeUnit

class MainActivity : AppCompatActivity() {

    private lateinit var prefs: Prefs
    private val uiScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private val handler = Handler(Looper.getMainLooper())
    private var resumed = false
    private var pendingScan = false
    private var busy = false

    private lateinit var tvStatusDot: TextView
    private lateinit var tvConnState: TextView
    private lateinit var tvConnDetail: TextView
    private lateinit var tvLastSend: TextView
    private lateinit var etServerUrl: TextInputEditText
    private lateinit var etCode: TextInputEditText
    private lateinit var groupPairing: View
    private lateinit var groupPaired: View
    private lateinit var tvPairedInfo: TextView
    private lateinit var btnScan: MaterialButton
    private lateinit var btnPair: MaterialButton
    private lateinit var btnSaveUrl: MaterialButton
    private lateinit var btnUnpair: MaterialButton
    private lateinit var pairProgress: ProgressBar
    private lateinit var tvPairMessage: TextView
    private lateinit var tvPermSms: TextView
    private lateinit var tvPermPhone: TextView
    private lateinit var tvPermNotif: TextView
    private lateinit var tvPermBattery: TextView
    private lateinit var btnPermissions: MaterialButton
    private lateinit var btnBattery: MaterialButton
    private lateinit var btnAppSettings: MaterialButton
    private lateinit var tvServiceState: TextView
    private lateinit var btnServiceToggle: MaterialButton
    private lateinit var tvLogs: TextView
    private lateinit var tvVersion: TextView

    private val httpClient: OkHttpClient by lazy {
        OkHttpClient.Builder()
            .connectTimeout(20, TimeUnit.SECONDS)
            .readTimeout(25, TimeUnit.SECONDS)
            .writeTimeout(20, TimeUnit.SECONDS)
            .build()
    }

    private val permissionLauncher = registerForActivityResult(
        ActivityResultContracts.RequestMultiplePermissions()
    ) {
        if (pendingScan) {
            pendingScan = false
            if (granted(Manifest.permission.CAMERA)) launchScan()
        }
        refreshUi()
    }

    private val batteryLauncher = registerForActivityResult(
        ActivityResultContracts.StartActivityForResult()
    ) { refreshUi() }

    private val scanLauncher = registerForActivityResult(ScanContract()) { result ->
        val contents = result.contents
        if (!contents.isNullOrBlank()) handleQrPayload(contents)
    }

    private val ticker = object : Runnable {
        override fun run() {
            if (!resumed) return
            refreshUi()
            handler.postDelayed(this, 1000L)
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_main)
        applyEdgeToEdgeInsets()
        prefs = Prefs(this)
        bindViews()
        setupListeners()
        etServerUrl.setText(prefs.serverUrl)
        tvVersion.text = "OpenCuOTP Worker ${versionName()} · ${if (isDebuggable()) "debug" else "release"}"
        refreshUi()
    }

    /**
     * Android 15+ (API 35) enforces edge-to-edge windows: content draws behind
     * the status/navigation bars and display cutout. Pad the root ScrollView by
     * the system-bar, cutout and IME insets so the layout keeps its safe area on
     * newer devices. Older Android versions already fit the window via decor.
     */
    private fun applyEdgeToEdgeInsets() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.VANILLA_ICE_CREAM) return
        val root = findViewById<View>(R.id.root)
        WindowCompat.setDecorFitsSystemWindows(window, false)
        WindowCompat.getInsetsController(window, root).apply {
            isAppearanceLightStatusBars = true
            isAppearanceLightNavigationBars = true
        }
        ViewCompat.setOnApplyWindowInsetsListener(root) { view, insets ->
            val bars = insets.getInsets(
                WindowInsetsCompat.Type.systemBars() or WindowInsetsCompat.Type.displayCutout()
            )
            val ime = insets.getInsets(WindowInsetsCompat.Type.ime())
            view.updatePadding(
                left = bars.left,
                right = bars.right,
                top = bars.top,
                bottom = maxOf(bars.bottom, ime.bottom),
            )
            WindowInsetsCompat.CONSUMED
        }
        ViewCompat.requestApplyInsets(root)
    }

    override fun onResume() {
        super.onResume()
        resumed = true
        if (prefs.paired && prefs.workerEnabled && !prefs.authRejected) WorkerService.ensureRunning(this)
        refreshUi()
        handler.removeCallbacks(ticker)
        handler.post(ticker)
    }

    override fun onPause() {
        super.onPause()
        resumed = false
        handler.removeCallbacks(ticker)
    }

    override fun onDestroy() {
        uiScope.cancel()
        super.onDestroy()
    }

    private fun bindViews() {
        tvStatusDot = findViewById(R.id.tvStatusDot)
        tvConnState = findViewById(R.id.tvConnState)
        tvConnDetail = findViewById(R.id.tvConnDetail)
        tvLastSend = findViewById(R.id.tvLastSend)
        etServerUrl = findViewById(R.id.etServerUrl)
        etCode = findViewById(R.id.etCode)
        groupPairing = findViewById(R.id.groupPairing)
        groupPaired = findViewById(R.id.groupPaired)
        tvPairedInfo = findViewById(R.id.tvPairedInfo)
        btnScan = findViewById(R.id.btnScan)
        btnPair = findViewById(R.id.btnPair)
        btnSaveUrl = findViewById(R.id.btnSaveUrl)
        btnUnpair = findViewById(R.id.btnUnpair)
        pairProgress = findViewById(R.id.pairProgress)
        tvPairMessage = findViewById(R.id.tvPairMessage)
        tvPermSms = findViewById(R.id.tvPermSms)
        tvPermPhone = findViewById(R.id.tvPermPhone)
        tvPermNotif = findViewById(R.id.tvPermNotif)
        tvPermBattery = findViewById(R.id.tvPermBattery)
        btnPermissions = findViewById(R.id.btnPermissions)
        btnBattery = findViewById(R.id.btnBattery)
        btnAppSettings = findViewById(R.id.btnAppSettings)
        tvServiceState = findViewById(R.id.tvServiceState)
        btnServiceToggle = findViewById(R.id.btnServiceToggle)
        tvLogs = findViewById(R.id.tvLogs)
        tvVersion = findViewById(R.id.tvVersion)
    }

    private fun setupListeners() {
        btnPair.setOnClickListener { startPairing() }
        btnScan.setOnClickListener { startScan() }
        btnSaveUrl.setOnClickListener { saveServerUrl() }
        btnUnpair.setOnClickListener { confirmUnpair() }
        btnPermissions.setOnClickListener { requestMissingPermissions() }
        btnBattery.setOnClickListener { openBatterySettings() }
        btnAppSettings.setOnClickListener { openAppSettings() }
        btnServiceToggle.setOnClickListener { toggleService() }
    }

    // --- Pairing --------------------------------------------------------------

    private fun startScan() {
        if (!granted(Manifest.permission.CAMERA)) {
            pendingScan = true
            permissionLauncher.launch(arrayOf(Manifest.permission.CAMERA))
            return
        }
        launchScan()
    }

    private fun launchScan() {
        val options = ScanOptions().apply {
            setDesiredBarcodeFormats(ScanOptions.QR_CODE)
            setPrompt("Escanea el QR del panel de OpenCuOTP")
            setBeepEnabled(false)
            setOrientationLocked(true)
            setBarcodeImageEnabled(false)
        }
        try {
            scanLauncher.launch(options)
        } catch (e: Exception) {
            showMessage("No se pudo abrir la cámara: ${e.message}", true)
        }
    }

    private fun handleQrPayload(contents: String) {
        val parsed = QrPayload.parse(contents)
        if (parsed == null) {
            showMessage("QR no reconocido. Usa el código manual del panel.", true)
            return
        }
        etServerUrl.setText(parsed.url)
        etCode.setText(parsed.code)
        val origin = UrlTools.origin(parsed.url).ifEmpty { parsed.url }
        AlertDialog.Builder(this)
            .setTitle("¿Emparejar con este servidor?")
            .setMessage(
                "Servidor: $origin\nCódigo: ${parsed.code}\n\n" +
                    "Al emparejar, este servidor podrá controlar el envío de SMS desde este teléfono, " +
                    "incluidos números arbitrarios. Verifica que es tu servidor OpenCuOTP antes de continuar."
            )
            .setPositiveButton("Emparejar") { _, _ -> startPairing() }
            .setNegativeButton("Cancelar", null)
            .show()
    }

    private fun startPairing() {
        if (busy) return
        hideMessage()
        val base = UrlTools.normalizeBaseUrl(etServerUrl.text?.toString().orEmpty())
        if (base.isEmpty()) {
            showMessage("URL inválida. Ejemplo: https://tu-servicio.up.railway.app", true)
            return
        }
        if (!UrlTools.isValidBaseUrl(base)) {
            showMessage("URL inválida. Usa solo el origen, sin ruta ni parámetros.", true)
            return
        }
        if (!isDebuggable() && base.startsWith("http://")) {
            showMessage("El APK de producción exige https:// (o wss://).", true)
            return
        }
        val code = QrPayload.formatCode(etCode.text?.toString().orEmpty())
        if (code.replace("-", "").length != 8) {
            showMessage("El código tiene 8 caracteres, formato XXXX-XXXX.", true)
            return
        }
        etCode.setText(code)
        setBusy(true)
        uiScope.launch {
            val outcome = withContext(Dispatchers.IO) { pairWithServer(base, code) }
            setBusy(false)
            outcome.fold(
                onSuccess = { data ->
                    stopService(Intent(this@MainActivity, WorkerService::class.java))
                    clearLocalJobs()
                    prefs.savePairing(base, data.wsUrl, data.token, data.deviceId, data.deviceName, data.heartbeatMs)
                    etCode.setText("")
                    WorkerLog.add("Emparejado con ${data.deviceName}")
                    WorkerLog.updateStatus("Conectando…")
                    showMessage("Vinculado. El servicio se está iniciando…", false)
                    WorkerService.ensureRunning(this@MainActivity)
                    refreshUi()
                },
                onFailure = { error ->
                    showMessage(error.message ?: "No se pudo vincular el teléfono.", true)
                    refreshUi()
                }
            )
        }
    }

    private fun clearLocalJobs() {
        try {
            val store = JobStore(this)
            try {
                store.clearAll()
            } finally {
                store.close()
            }
        } catch (e: Exception) {
            WorkerLog.add("No se pudo limpiar la cola local: ${e.message}")
        }
    }

    private data class PairData(
        val wsUrl: String,
        val token: String,
        val deviceId: Long,
        val deviceName: String,
        val heartbeatMs: Long,
    )

    private fun pairWithServer(base: String, code: String): Result<PairData> {
        return try {
            val payload = JSONObject()
                .put("code", code)
                .put("model", Build.MODEL ?: "Android")
                .put("android_version", Build.VERSION.RELEASE ?: "")
                .put("app_version", versionName())
                .toString()
            val request = Request.Builder()
                .url(UrlTools.pairEndpoint(base))
                .post(payload.toRequestBody("application/json; charset=utf-8".toMediaType()))
                .build()
            httpClient.newCall(request).execute().use { response ->
                val raw = response.body?.string().orEmpty()
                val json = try {
                    JSONObject(raw)
                } catch (_: Exception) {
                    JSONObject()
                }
                if (!response.isSuccessful) {
                    val message = json.optString("message").ifEmpty { "HTTP ${response.code}" }
                    return Result.failure(IOException(message))
                }
                val token = json.optString("device_token")
                if (token.isEmpty()) return Result.failure(IOException("El servidor no devolvió un token."))
                var wsUrl = json.optString("ws_url")
                if (wsUrl.isEmpty()) wsUrl = UrlTools.wsUrlFromBase(base)
                if (!UrlTools.isValidPairingWsUrl(base, wsUrl)) {
                    return Result.failure(
                        IOException("El servidor devolvió una URL de WebSocket no válida para este servidor.")
                    )
                }
                val name = json.optString("device_name").ifEmpty { "Teléfono" }
                val seconds = json.optInt("heartbeat_interval_seconds", 15).coerceIn(5, 120)
                Result.success(
                    PairData(
                        wsUrl = wsUrl,
                        token = token,
                        deviceId = json.optLong("device_id", 0L),
                        deviceName = name,
                        heartbeatMs = seconds * 1000L,
                    )
                )
            }
        } catch (e: Exception) {
            Result.failure(IOException(e.message ?: "Error de red"))
        }
    }

    private fun saveServerUrl() {
        if (!prefs.paired) return
        val base = UrlTools.normalizeBaseUrl(etServerUrl.text?.toString().orEmpty())
        if (base.isEmpty()) {
            showMessage("URL inválida.", true)
            return
        }
        if (!UrlTools.isValidBaseUrl(base)) {
            showMessage("URL inválida. Usa solo el origen, sin ruta ni parámetros.", true)
            return
        }
        if (!isDebuggable() && base.startsWith("http://")) {
            showMessage("El APK de producción exige https:// (o wss://).", true)
            return
        }
        val storedServer = prefs.serverUrl
        val storedWs = prefs.wsUrl
        val sameServerOrigin = storedServer.isEmpty() || UrlTools.sameOrigin(base, storedServer)
        val sameWsOrigin = storedWs.isEmpty() || UrlTools.sameOrigin(base, storedWs)
        if (!sameServerOrigin || !sameWsOrigin) {
            showMessage("Cambiar de servidor requiere desvincular y emparejar de nuevo.", true)
            return
        }
        prefs.serverUrl = base
        prefs.wsUrl = UrlTools.wsUrlFromBase(base)
        prefs.authRejected = false
        prefs.workerEnabled = true
        stopService(Intent(this, WorkerService::class.java))
        WorkerLog.add("URL actualizada: $base")
        WorkerLog.updateStatus("Conectando…")
        showMessage("URL guardada. Reconectando…", false)
        WorkerService.ensureRunning(this)
        refreshUi()
    }

    private fun confirmUnpair() {
        AlertDialog.Builder(this)
            .setTitle("¿Desvincular este teléfono?")
            .setMessage("Se borrará el token local, la cola de trabajos y se detendrá el servicio. El teléfono seguirá apareciendo en el panel; revócalo allí si ya no lo usarás.")
            .setPositiveButton("Desvincular") { _, _ ->
                stopService(Intent(this, WorkerService::class.java))
                prefs.clearPairing()
                clearLocalJobs()
                WorkerLog.add("Teléfono desvinculado")
                WorkerLog.updateStatus("Sin configurar")
                etCode.setText("")
                etServerUrl.setText(prefs.serverUrl)
                hideMessage()
                refreshUi()
            }
            .setNegativeButton("Cancelar", null)
            .show()
    }

    // --- Permissions & battery ------------------------------------------------

    private fun requestMissingPermissions() {
        val wanted = ArrayList<String>()
        if (!granted(Manifest.permission.SEND_SMS)) wanted += Manifest.permission.SEND_SMS
        if (!granted(Manifest.permission.READ_PHONE_STATE)) wanted += Manifest.permission.READ_PHONE_STATE
        if (!granted(Manifest.permission.CAMERA)) wanted += Manifest.permission.CAMERA
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU && !granted(Manifest.permission.POST_NOTIFICATIONS)) {
            wanted += Manifest.permission.POST_NOTIFICATIONS
        }
        if (wanted.isEmpty()) {
            showMessage("Permisos concedidos. Revisa también batería y autostart.", false)
            refreshUi()
            return
        }
        permissionLauncher.launch(wanted.toTypedArray())
    }

    private fun openBatterySettings() {
        if (!isIgnoringBattery()) {
            try {
                val intent = Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, Uri.parse("package:$packageName"))
                batteryLauncher.launch(intent)
                return
            } catch (_: Exception) {
                // fall through to app details
            }
        }
        openAppSettings()
    }

    private fun openAppSettings() {
        try {
            startActivity(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:$packageName")))
        } catch (e: Exception) {
            showMessage("No se pudo abrir los ajustes: ${e.message}", true)
        }
    }

    private fun toggleService() {
        if (!prefs.paired) return
        if (prefs.authRejected) {
            showMessage("El token fue rechazado. Desvincula el teléfono y vuelve a emparejarlo.", true)
            refreshUi()
            return
        }
        if (prefs.workerEnabled) {
            prefs.workerEnabled = false
            stopService(Intent(this, WorkerService::class.java))
            WorkerLog.add("Servicio detenido manualmente")
            WorkerLog.updateStatus("Detenido manualmente")
            showMessage("Servicio detenido. No se enviarán SMS hasta que lo inicies otra vez.", false)
        } else {
            prefs.workerEnabled = true
            WorkerLog.add("Servicio iniciado manualmente")
            WorkerLog.updateStatus("Iniciando")
            WorkerService.ensureRunning(this)
            showMessage("Servicio iniciado.", false)
        }
        refreshUi()
    }

    // --- UI refresh -----------------------------------------------------------

    private fun refreshUi() {
        val paired = prefs.paired
        groupPairing.visibility = if (paired) View.GONE else View.VISIBLE
        groupPaired.visibility = if (paired) View.VISIBLE else View.GONE

        val desiredUrl = prefs.serverUrl
        if (!etServerUrl.hasFocus() && etServerUrl.text?.toString() != desiredUrl && paired) {
            etServerUrl.setText(desiredUrl)
        }

        if (paired) {
            tvPairedInfo.text = "${prefs.deviceName} · ID ${prefs.deviceId}\n${prefs.wsUrl}"
        }

        val status = WorkerLog.status
        val tokenRejected = paired && (prefs.authRejected || status == "Token rechazado")
        val connected = paired && prefs.workerEnabled && !tokenRejected && status == "Conectado"
        tvConnState.text = when {
            !paired -> "Sin configurar"
            tokenRejected -> "Token rechazado"
            !prefs.workerEnabled -> "Servicio detenido"
            else -> status.ifEmpty { "Inactivo" }
        }
        tvConnDetail.text = when {
            !paired -> "Empareja este teléfono para empezar."
            tokenRejected -> "Desvincula el teléfono y vuelve a emparejarlo con un código nuevo del panel."
            else -> "${prefs.deviceName} · ${prefs.wsUrl}"
        }
        tvStatusDot.setTextColor(
            ContextCompat.getColor(
                this,
                when {
                    tokenRejected -> R.color.bad
                    connected -> R.color.teal_bright
                    paired && (status.contains("Conect") || status.contains("Reconect") || status.contains("Iniciando")) -> R.color.gold
                    paired -> R.color.orange
                    else -> R.color.gold
                }
            )
        )
        tvLastSend.text = WorkerLog.lastSend.ifEmpty { "Aún no has enviado SMS." }

        val smsOk = granted(Manifest.permission.SEND_SMS)
        val phoneOk = granted(Manifest.permission.READ_PHONE_STATE)
        val notifOk = Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU || granted(Manifest.permission.POST_NOTIFICATIONS)
        val batteryOk = isIgnoringBattery()
        setPermRow(tvPermSms, "SMS para enviar códigos", smsOk)
        setPermRow(tvPermPhone, "Teléfono (SIM y señal)", phoneOk)
        setPermRow(tvPermNotif, "Notificaciones del servicio", notifOk)
        setPermRow(tvPermBattery, "Batería sin restricciones", batteryOk)
        btnBattery.text = if (batteryOk) "Ajustes de la app" else "Batería sin límites"

        btnServiceToggle.isEnabled = paired && !busy && !tokenRejected
        btnServiceToggle.text = when {
            tokenRejected -> "Token rechazado"
            prefs.workerEnabled -> "Detener servicio"
            else -> "Iniciar servicio"
        }
        tvServiceState.text = when {
            !paired -> "Empareja el teléfono para activar el servicio."
            tokenRejected -> "El servidor rechazó el token. Desvincula y empareja de nuevo, o genera otro código en el panel."
            !prefs.workerEnabled -> "Servicio detenido manualmente. No se enviarán SMS."
            else -> "Activo: mantiene la conexión y envía SMS aunque cierres la app."
        }

        val logs = WorkerLog.snapshot().takeLast(9)
        tvLogs.text = if (logs.isEmpty()) "Sin actividad todavía." else logs.joinToString("\n")
    }

    private fun setPermRow(view: TextView, label: String, ok: Boolean) {
        view.text = if (ok) "✓  $label: concedido" else "•  $label: pendiente"
        view.setTextColor(ContextCompat.getColor(this, if (ok) R.color.teal else R.color.bad))
    }

    private fun setBusy(value: Boolean) {
        busy = value
        pairProgress.visibility = if (value) View.VISIBLE else View.GONE
        btnPair.isEnabled = !value
        btnScan.isEnabled = !value
        etCode.isEnabled = !value
        btnServiceToggle.isEnabled = !value && prefs.paired && !prefs.authRejected
    }

    private fun showMessage(text: String, error: Boolean) {
        tvPairMessage.visibility = View.VISIBLE
        tvPairMessage.text = text
        tvPairMessage.setTextColor(ContextCompat.getColor(this, if (error) R.color.bad else R.color.teal))
    }

    private fun hideMessage() {
        tvPairMessage.visibility = View.GONE
        tvPairMessage.text = ""
    }

    private fun granted(permission: String): Boolean =
        ContextCompat.checkSelfPermission(this, permission) == PackageManager.PERMISSION_GRANTED

    private fun isIgnoringBattery(): Boolean {
        return try {
            val pm = getSystemService(PowerManager::class.java)
            pm?.isIgnoringBatteryOptimizations(packageName) ?: false
        } catch (_: Exception) {
            false
        }
    }

    private fun isDebuggable(): Boolean =
        (applicationInfo.flags and ApplicationInfo.FLAG_DEBUGGABLE) != 0

    private fun versionName(): String {
        return try {
            packageManager.getPackageInfo(packageName, 0).versionName ?: "1.0.0"
        } catch (_: Exception) {
            "1.0.0"
        }
    }
}

