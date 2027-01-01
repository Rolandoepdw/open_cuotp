# Goldfish Annotated Review Report — Auditoría de seguridad

**Target:** `C:/Rolando/AProjects/open_cuotp` — commit `476c5df` (auditoría de
seguridad; lógica funcional revisada aparte el 2026-12-31).
**Fecha:** 2027-01-01.
**Status:** open — auditoría de solo lectura; **ningún hallazgo fue corregido ni
se aplicó ningún edit** al código.

**Revisores Goldfish (contexto fresco):** `goldfish-web` (auth/sesiones/CSRF/
API/WS), `goldfish-data` (cripto/secretos/datos/infra/cadena de suministro/
historial), `goldfish-android` (worker Kotlin/APK), `goldfish-probes`
(verificación adversarial empírica). Consolidación: Elefante (`ub-mode`).
Detalle y evidencia completos en `security-audit-report.md` y `evidence/`.

**Leyenda:** P0 = Bloqueante, P1 = Grave, P2 = Moderado, P3 = Menor;
`PROPOSE FIX` = defecto válido; `ESCALATE` = requiere decisión/acción del dueño.

## Prioritized Findings & AI Suggestions

### [Issue 1] [`elephant` / `goldfish-data`] - Severity: Major (P1 grave)
* **Affected Scope:** `SEC-01` — `go.mod:3`, `.github/workflows/ci.yml:20-23`, `Dockerfile:3`; salida `govulncheck`.
* **Discrepancy Description:** Go 1.26.3 tiene 22 vulnerabilidades alcanzables de librería estándar (net/http, mime/multipart, net/textproto, html/template, crypto/tls, crypto/x509, encoding/asn1); fixes hasta Go 1.26.12.
* **Rationale:** Toolchain declarado/local y CI usan 1.26.3; imagen Docker usa tag flotante sin digest; hay rutas alcanzables desde handlers HTTP/plantillas/WS.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `evidence/govulncheck.txt`: «Your code is affected by 22 vulnerabilities from the Go standard library»; `go version` 1.26.3.
* ***Proposed Edit:*** No aplicado. Dirección: Go ≥1.26.12 en `go.mod`/CI/local, pin de imagen por digest/versión y `govulncheck` en CI.

### [Issue 2] [`goldfish-data`] - Severity: Major (P2 moderado)
* **Affected Scope:** `SEC-02` — `internal/store/store.go:135-156`, `internal/otp/otp.go:69-139`, `internal/store/migrations/0001_init.sql:20-24`.
* **Discrepancy Description:** El secreto maestro OTP se guarda en `app_secrets` de la misma SQLite que `code_ciphertext`/`code_hash`.
* **Rationale:** Una copia de la DB descifra OTPs pendientes y reproduce HMACs; el cifrado no protege el conjunto DB/backup; no hay clave externa ni rotación.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestSecProbeAtRestAndRetention`: `decrypt_from_db_copy_ok=true`, `hash_matches_from_db_copy=true` (`evidence/goldfish-data-probes.log`).
* ***Proposed Edit:*** No aplicado. Dirección: clave maestra desde env/KMS, versionado/rotación, limpiar `code_hash` terminal y proteger backups.

### [Issue 3] [`goldfish-data`] - Severity: Major (P2 moderado)
* **Affected Scope:** `SEC-03` — commits `948f20d`, `fc36fc7` (docs/egm) y blob `7f7b2d3:.tmp/pool.test.exe`; `docs/audits/2026-12-31/JUDGE-RESOLUTION.md:129-134`.
* **Discrepancy Description:** PII real (números de teléfono) sigue en blobs históricos de Git y en el binario de test de 18 MB; el árbol actual está redactado pero la historia no.
* **Rationale:** Cualquier lector/fork del repo puede recuperar los commits viejos; riesgo de privacidad/ingeniería social; borrar en un commit posterior no elimina blobs.
* ***AI Suggestion:*** ESCALATE
* ***Justification:*** `evidence/history-pii-scan.txt` (solo conteos): 6 teléfonos no ficticios por doc en `948f20d`/`fc36fc7`, 0 en HEAD; binario con 22 tokens/1 no ficticio; `git cat-file -s 7f7b2d3:.tmp/pool.test.exe` = 17988096.
* ***Proposed Edit:*** No aplicado. Dirección: incidente de PII — reescribir historia/force-push coordinado, limpiar forks/cachés, escaneo PII/secretos en pre-commit/CI y no versionar artefactos.

### [Issue 4] [`goldfish-data`] - Severity: Major (P2 moderado)
* **Affected Scope:** `SEC-04` — `.env.example:6`, `internal/store/admins.go:35,39-64,86-104`.
* **Discrepancy Description:** La contraseña de ejemplo `change-me-now` es aceptada por bootstrap/login; solo se exige longitud ≥8, sin rechazo de defaults ni cambio obligatorio.
* **Rationale:** Un despliegue que copie `.env.example` sin editar queda con credencial admin pública `admin`/`change-me-now` en un panel expuesto que controla SMS/gasto/API keys.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** Sonda `TestProbeDefaultAdminPasswordAccepted` (`evidence/probes-output.txt`): bootstrap y login con el valor de ejemplo exitosos.
* ***Proposed Edit:*** No aplicado. Dirección: placeholder no utilizable, rechazar defaults/conocidos, política de fortaleza, forzar cambio en primer login.

### [Issue 5] [`goldfish-web` / `goldfish-probes`] - Severity: Major (P2 moderado)
* **Affected Scope:** `SEC-05` — `web/auth.go:16-24,37-51`, `web/server.go:464-515`.
* **Discrepancy Description:** El limitador de login usa solo la IP de peer TCP; detrás del proxy L7 de Railway todos comparten cubeta → 8 fallos anónimos bloquean el login del admin (incluida contraseña correcta) 10 min.
* **Rationale:** Bloqueo de disponibilidad trivial (8 req/10 min) del único admin; sesiones activas siguen, pero tras logout/expiración no puede entrar. Topología de producción SUSPECTED; verificado localmente con peer compartido.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestSecProbeLoginLockoutSharedPeer` (`evidence/goldfish-web-probes.log`) y `TestSecProbeLoginLimiterIgnoresXFFAndLocksSharedProxy` (`goldfish-probes-run.log`): XFF rotado no evade; login correcto mismo peer=429, otro peer=303.
* ***Proposed Edit:*** No aplicado. Dirección: IP real solo desde proxies de confianza configurables, mantener anti-XFF-spoofing y usar backoff/progressive delay/límites que no permitan bloquear al admin desde otra IP.

### [Issue 6] [`goldfish-probes` / `goldfish-web`] - Severity: Major (P2 moderado)
* **Affected Scope:** `SEC-06` — `web/auth.go:37-51`, `web/server.go:526-537`.
* **Discrepancy Description:** `POST /login` público llama `ParseForm` (hasta 10 MiB + 1) antes del limitador y sin `MaxBytesReader`; incluso en 429 lee todo el cuerpo.
* **Rationale:** Amplificación DoS no autenticada (~3× asignaciones, 8 MB → 24 MB); cuerpos >10 MiB no consumen cupo; se agrava con SEC-01.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** Sonda propia `TestProbeLoginBodySizeLimit`: 2.097.186 bytes → 401 (no 413); `TestSecProbeLoginBodyAllocEvenWhenLocked`: 8 MB locked → 429, `totalAllocDelta=24.3MB` (`evidence/goldfish-probes-run.log`, `probes-output.txt`).
* ***Proposed Edit:*** No aplicado. Dirección: `MaxBytesReader` pequeño antes de `ParseForm`, rechazar `Content-Length` grande y comprobar limiter temprano.

### [Issue 7] [`goldfish-probes` / `goldfish-web`] - Severity: Major (P2 moderado)
* **Affected Scope:** `SEC-07` — `web/worker.go:44-80`, `internal/store/devices.go:236-251`, `internal/store/store.go:64`, `web/api.go:15-39`.
* **Discrepancy Description:** `POST /api/worker/pair` público sin rate limit; cada intento inválido ejecuta un UPDATE serializado en SQLite (MaxOpenConns=1); también sin throttle en API key/Bearer WS inválidos ni tasa por mensaje WS.
* **Rationale:** Flood de 2.101 intentos inválidos en <1 s subió latencia de `GET /apps` de p50 0,51 ms/p95 0,70 ms a p50 7,3 ms/p95 25,1 ms (~14×/~36×); fuerza bruta online de 40 bits sigue inviable.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestSecProbePairingNoRateLimitAndDBContention` (`evidence/goldfish-probes-run.log`): `pair flood total=2101 status400=2101`, latencias citadas.
* ***Proposed Edit:*** No aplicado. Dirección: rate limit por IP real/global antes de DB, negative cache/backoff, límite de concurrencia de escritura pública y tasa por conexión WS.

### [Issue 8] [`goldfish-data`] - Severity: Major (P2 moderado)
* **Affected Scope:** `SEC-08` — `Dockerfile:11-20`, `internal/store/store.go:45-51`, `.railway/railway.ts:8-18`.
* **Discrepancy Description:** Imagen final Alpine sin `USER` (root) y volumen `/data` escribible; directorio DB 0755.
* **Rationale:** Cualquier RCE/file-write corre como root y accede a toda la DB/volumen (PII, secreto OTP); los archivos DB quedan root-owned.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `Dockerfile` sin línea `USER`; Alpine UID 0 por defecto.
* ***Proposed Edit:*** No aplicado. Dirección: usuario/grupo no root, `COPY --chown`, `USER`, ownership de `/data`, rootfs read-only/capability drops si es posible.

### [Issue 9] [`goldfish-android`] - Severity: Major (P2 moderado)
* **Affected Scope:** `SEC-09` — `MainActivity.kt:312-362,364-385`, `Prefs.kt:57-67,102-114`, `WorkerService.kt:295-314`.
* **Discrepancy Description:** Cambiar la URL del servidor conserva `device_token` y lo envía como Bearer al nuevo host; el `ws_url` de la respuesta de pairing se guarda sin validar origen/esquema/host.
* **Rationale:** Host malicioso/phishing o error recibe token válido del servidor original (permite conectarse como worker, recibir OTPs/cuerpos y falsificar estados) y puede ordenar SMS al teléfono; cleartext bloqueado por manifest/OkHttp en release.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** Traza de código `goldfish-android` SEC-AND-01; `MainActivity.kt:375-378` cambia URLs sin tocar `deviceToken`; `Prefs` guarda token/URL independientes.
* ***Proposed Edit:*** No aplicado. Dirección: cambio de origen = nuevo pairing (borrar token), validar `ws_url` `wss://` + mismo host/puerto, asociar token a origen y confirmar.

### [Issue 10] [`goldfish-android` / `goldfish-data`] - Severity: Major (P2 moderado)
* **Affected Scope:** `SEC-10` — `android/app/build.gradle.kts:21-47,54-56`, `.github/workflows/ci.yml:64-69`.
* **Discrepancy Description:** `assembleRelease` cae silenciosamente a `signingConfigs.debug` si falta `keystore.properties` (CI limpio lo hace); sin verificación de firma; `lint { abortOnError=false }`.
* **Rationale:** APK «release» firmado con clave debug pública no puede actualizar instalaciones legítimas y normaliza una identidad no confiable; CI verde oculta la mala configuración. APK release local actual sí usa certificado release.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** Código `build.gradle.kts:43-45`; CI no crea keystore; revisor Android verificó APK local release firmado con `CN=OpenCuOTP Worker`.
* ***Proposed Edit:*** No aplicado. Dirección: fallar release sin keystore (o artefacto explícitamente no firmado), keystore solo en job protegido, `apksigner verify` en CI y lint bloqueante.

### [Issue 11] [`goldfish-data`] - Severity: Nit (P3 menor)
* **Affected Scope:** `SEC-11` — `internal/otp/otp.go:23,361-373,386-389`, `internal/store/devices.go:207-250`.
* **Discrepancy Description:** Código de pairing 40 bits (8×32) con SHA-256 sin sal; endpoint público sin throttle.
* **Rationale:** Con copia de DB + código activo (TTL 15 min) el hash es brute-forceable offline en 2^40; recuperar código permite pairing antes de expirar; online inviable; tokens 256-bit correctos.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** Cálculo de entropía y `HashPairingCode=HashToken(normalized)` sin secreto; revisores data/probes.
* ***Proposed Edit:*** No aplicado. Dirección: HMAC con secreto fuera de DB (o ≥128 bits), rate limit y limpieza de hashes expirados.

### [Issue 12] [`goldfish-data`] - Severity: Nit (P3 menor)
* **Affected Scope:** `SEC-12` — `internal/store/otp_jobs.go:709-741`, `internal/store/store.go:58`, `internal/pool/manager.go:72-128`.
* **Discrepancy Description:** Retención/borrado lógico en SQLite con `secure_delete=0` y WAL: bytes de PII/OTP borrados permanecen en WAL/páginas libres.
* **Rationale:** Copia de DB/WAL/backup puede recuperar datos que la retención de 90 días decía eliminar; gap de privacidad, no exploit remoto.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestSecProbeAtRestAndRetention`: `purged_rows=1 rows_after_purge=0`, `secure_delete=0`, `marker_in_wal_after_purge_open=true`, tras Close `marker=true` en `.db`.
* ***Proposed Edit:*** No aplicado. Dirección: `PRAGMA secure_delete=ON`/VACUUM/checkpoint tras purgas, backups cifrados/protegidos y documentar alcance lógico vs físico.

### [Issue 13] [`goldfish-data` / `goldfish-web` / `goldfish-probes`] - Severity: Nit (P3 menor)
* **Affected Scope:** `SEC-13` — `internal/config/config.go:30-43`, `web/server.go:307-316,442-460`, `.railway/railway.ts:16-18`.
* **Discrepancy Description:** `CookieSecure` es false por defecto salvo `PUBLIC_URL` https/`COOKIE_SECURE=true`; sin HSTS (también ausente en producción `GET /login`); variables de seguridad no gestionadas por IaC.
* **Rationale:** Despliegue recreado/copiado sin variables emite cookie sin Secure; sin HSTS riesgo de downgrade/primera visita HTTP; sesión de 7 días. Producción documenta variables correctas pero IaC no las garantiza.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestSecProbeConfigCookieSecureDefaults`, `TestSecProbeHeadersStaticHealth`; `evidence/prod-headers.txt` HSTS vacío; `config_test.go` afirma false sin https.
* ***Proposed Edit:*** No aplicado. Dirección: fail-closed en producción, HSTS en HTTPS, declarar/validar variables obligatorias y no derivar URLs de headers no confiables sin PUBLIC_URL.

### [Issue 14] [`goldfish-data`] - Severity: Nit (P3 menor)
* **Affected Scope:** `SEC-14` — `internal/store/store.go:44-51,58-64`, `README.md:263-265`.
* **Discrepancy Description:** Directorio SQLite 0755 y archivos con umask típico 0644; backups manuales copian la DB completa en texto plano (incluye `otp_secret` y PII).
* **Rationale:** Exposición a otros UIDs en host/volumen compartido y a cualquiera con acceso al backup; sin backup cifrado/restore probado.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `MkdirAll(...,0o755)`, sin `chmod`; README backup manual; root en Dockerfile.
* ***Proposed Edit:*** No aplicado. Dirección: 0700/0600, usuario no root, backups cifrados con control de acceso y restauración probada.

### [Issue 15] [`goldfish-probes` / `goldfish-web`] - Severity: Nit (P3 menor)
* **Affected Scope:** `SEC-15` — `web/server.go:140-144,251-267`, `web/templates/layout.html:106-123`, `login.html:41`.
* **Discrepancy Description:** `/static/` devuelve listado de directorios de assets públicos; `ok`/`err` de query se renderizan como toasts arbitrarios (escapados, sin XSS) → content spoofing.
* **Rationale:** Listado solo expone assets públicos (sin traversal); flash reflejado permite que un enlace muestre mensajes falsos de éxito/error de origen confiable.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestSecProbeXSSHeadersCookiesRedirectsStatic`: `/static/` 200 lista; `?ok=<img...>` escapado; pruebas traversal 307/404.
* ***Proposed Edit:*** No aplicado. Dirección: deshabilitar directory listing y usar códigos/mensajes flash server-side allowlisted en vez de texto arbitrario de query.

### [Issue 16] [`goldfish-probes`] - Severity: Nit (P3 menor)
* **Affected Scope:** `SEC-16` — `web/handlers_settings.go:97-124`.
* **Discrepancy Description:** `/settings/password` verifica `current_password` sin limiter/backoff; con sesión+CSRF se pueden hacer intentos ilimitados aunque `/login` esté bloqueado.
* **Rationale:** Sesión robada permite fuerza bruta de contraseña actual (~54 ms/intento) y al acertar fijar nueva y revocar sesiones; requisito de sesión lo limita a P3.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `TestSecProbePasswordChangeUnthrottled`: 12 intentos incorrectos procesados en 648 ms con `/login` en 429.
* ***Proposed Edit:*** No aplicado. Dirección: limitador/backoff compartido por sesión/admin/IP, invalidar sesión tras fallos y re-autenticación para cambio.

### [Issue 17] [`goldfish-android` / `goldfish-data`] - Severity: Nit (P3 menor)
* **Affected Scope:** `SEC-17` — `Prefs.kt:14-18,65-67`, `JobStore.kt:24-37,43-64,98-113,284-294`, `WorkerService.kt:607-620`.
* **Discrepancy Description:** Token en SharedPreferences plano; `worker_jobs.db` guarda teléfono y cuerpo OTP en claro hasta 7 días; filas `committed`/`sending` nunca se podan (`touchSending` refresca `updated_at`); DB CE antigua abandonada.
* **Rationale:** Dispositivo root/forense/debug o backup extraído lee token bearer de larga vida y OTPs recientes; crecimiento ilimitado por ambiguos; DB CE residual. Mitigado por release no debuggable/allowBackup=false/FBE; direct boot es riesgo aceptado.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `goldfish-android-jobstore-probe.log`: `remaining after prune(now): ['comm','send','sent_new']`; código citado.
* ***Proposed Edit:*** No aplicado. Dirección: minimizar retención (limpiar body/phone al terminar), podar ambiguos con tombstone, secure_delete, Keystore compatible direct boot, borrar DB CE antigua y limpiar al desvincular.

### [Issue 18] [`goldfish-android`] - Severity: Nit (P3 menor)
* **Affected Scope:** `SEC-18` — `MainActivity.kt:247-270,272-310`, `activity_main.xml:166-208`.
* **Discrepancy Description:** El QR se procesa y auto-empareja con cualquier servidor HTTPS sin confirmación del origen ni aviso de concesión de SMS.
* **Rationale:** QR malicioso puede emparejar el teléfono con servidor atacante y usarlo para enviar SMS arbitrarios/premium con costo del dueño; precondición escanear QR atacante + SEND_SMS.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** Traza `handleQrPayload`→`startPairing` directa; solo valida https/código 8 chars; sin diálogo.
* ***Proposed Edit:*** No aplicado. Dirección: mostrar origen/código + advertencia y confirmar antes de POST; rechazar no-HTTPS; opcional confirmar código manual en primer pairing.

### [Issue 19] [`goldfish-android`] - Severity: Nit (P3 menor)
* **Affected Scope:** `SEC-19` — `MainActivity.kt:387-403`, `Prefs.kt:116-124`, `WorkerService.kt:450-455,534-553,591-605,623-660`.
* **Discrepancy Description:** Desvincular no limpia JobStore; al re-emparejar se reproducen metadatos del servidor anterior y filas `committed` viejas pueden enviarse al destinatario antiguo.
* **Rationale:** Frontera de pairing no aislada; fuga de metadatos/posible SMS residual en ventana estrecha de crash + re-pair dentro de TTL; datos de usuario anterior persisten.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `confirmUnpair` solo llama `prefs.clearPairing`; `recoverCommittedJobs` recorre todo `listCommitted` sin filtro de pairing.
* ***Proposed Edit:*** No aplicado. Dirección: asociar filas a identidad de pairing/origen; al desvincular/cambiar origen borrar DB o cuarentenar; recovery solo del pairing actual.

### [Issue 20] [`goldfish-android`] - Severity: Nit (P3 menor)
* **Affected Scope:** `SEC-20` — `AndroidManifest.xml:20-27`; `Prefs.kt:14-18`, `JobStore.kt:31-37`.
* **Discrepancy Description:** `allowBackup=false` sin `dataExtractionRules`; en Android 12+ algunos OEM pueden permitir transferencia D2D de token/DB OTP.
* **Rationale:** Migración de teléfono podría copiar credencial y PII/OTP al nuevo equipo; impacto depende del OEM; no probado en dispositivo.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** merged manifest verificado sin `dataExtractionRules`; `allowBackup=false` y `usesCleartextTraffic=false` presentes.
* ***Proposed Edit:*** No aplicado. Dirección: `android:dataExtractionRules` excluyendo cloud-backup y device-transfer de dominios root/file/database/sharedpref/device_*, o almacenamiento no transferible.

### [Issue 21] [`goldfish-android`] - Severity: Nit (P3 menor)
* **Affected Scope:** `SEC-21` — `AndroidManifest.xml:62-73`, `BootReceiver.kt:8-18`, `WorkerService.kt:66-74`.
* **Discrepancy Description:** `BootReceiver` `exported=true` con acción no protegida `QUICKBOOT_POWERON`.
* **Rationale:** App de terceros puede enviar broadcast explícito y forzar `ensureRunning` (solo si paired && workerEnabled && !authRejected); impacto limitado a batería/CPU/conexión.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** Manifiesto/código; acciones sistema protegidas salvo QUICKBOOT_POWERON.
* ***Proposed Edit:*** No aplicado. Dirección: `exported=false` o quitar QUICKBOOT_POWERON/proteger con permiso; verificar boot OEM.

### [Issue 22] [`elephant`] - Severity: Nit (P3 menor)
* **Affected Scope:** `SEC-22` — `web/server.go:39-84,345-357`, `web/handlers_apps.go:93-94,115,187-188`, `web/handlers_devices.go:170-171,192,340-341`.
* **Discrepancy Description:** Token one-time de revelación de API key/pairing viaja como `?reveal=rv_...` en la URL de redirección.
* **Rationale:** Puede quedar en historial del navegador/logs de borde/proxy; mitigado por 96 bits, single-use, 15 min, binding admin/kind/target, sesión requerida y consumo único (segundo GET no re-expone). Bajo riesgo residual.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** Sonda propia `TestProbeRevealTokenInURLQuery` (`evidence/probes-output.txt`): URL final contiene `reveal=rv_...`, segundo GET `exposes key:false`.
* ***Proposed Edit:*** No aplicado. Dirección: flash server-side sin token en URL (o POST con header/body), redirigir a URL limpia tras consumir y no loguear tokens en borde.

### [Issue 23] [`goldfish-data` / `goldfish-android` / `goldfish-probes`] - Severity: Nit (P3 menor)
* **Affected Scope:** `SEC-23` — `.github/workflows/ci.yml:8-9,20-21,47-48,33-38,64-69`, `android/gradle/wrapper/gradle-wrapper.properties:3-5`, `Dockerfile:3,11`, `go.mod:5-20`, `android/app/build.gradle.kts:65-75`, `.dockerignore`.
* **Discrepancy Description:** Acciones GitHub por tag mutable, wrapper Gradle sin `distributionSha256Sum`, tags Docker flotantes, sin govulncheck/npm audit/SCA/Dependabot/secret scanning en CI, deps Go directas marcadas indirect, libs Android antiguas sin lock/verificación, tests JVM limitados, `.dockerignore` sin patrones genéricos db/keystore/log/docs.
* **Rationale:** Riesgo de integridad de cadena de suministro/build y de que vulnerabilidades/secretos pasen sin gate (SEC-01 es ejemplo); CI tiene permisos read-only y sin secretos/pull_request_target (bien); npm audit 0 y go mod verify OK.
* ***AI Suggestion:*** PROPOSE FIX
* ***Justification:*** `evidence/govulncheck.txt`, `npm-audit.json`, `go-modules.txt`; inspección workflow/wrapper/Dockerfile/.dockerignore.
* ***Proposed Edit:*** No aplicado. Dirección: pin SHA de Actions, checksums/digests, SCA/secret scanning/Dependabot, `go mod tidy`, verificación de deps Android, `.dockerignore` ampliado, lint bloqueante y más tests JVM/Robolectric.
