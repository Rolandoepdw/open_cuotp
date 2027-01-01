# Resolución del juez — Auditoría de seguridad 2027-01-01

**Auditoría evaluada:** `docs/audits/2027-01-01/` (informe original contra el commit
`476c5df`, hoy reescrito por el incidente de PII a `8d8d893`).
**Código corregido:** commits `20814ca` (backend/web/cripto/rate limits), `cb7a470`
(Android v1.0.5), `64bbfa6` (CI/Docker/cadena de suministro), `9cd12a9` (evidencia de
auditoría y contratos de diseño) más esta resolución.
**Fecha de resolución:** 1 de enero de 2027.
**Método:** `ub-mode` (reproducir → arreglo de causa raíz → prueba) + EGM (juez sobre
evidencia, revisión de contexto fresco para Android y verificación adversarial en local
y producción). La auditoría de contexto fresco fue correcta en los 23 puntos; **se
admiten los 23 hallazgos** (1 P1, 9 P2, 13 P3; 0 rechazados). Las decisiones de
producto/operación y los límites aceptados se detallan al final.

## Veredicto por hallazgo

| ID | Veredicto | Resolución aplicada | Evidencia |
|---|---|---|---|
| SEC-01 (P1) | Admitido | `go.mod` y CI en **Go 1.26.12**; imágenes base fijadas por digest (`golang:1.26.12-alpine@sha256:4d2c…`, `alpine:3.22@sha256:4934…`); `govulncheck@v1.1.4` en CI. | `govulncheck` local y CI: **No vulnerabilities found**; `go version go1.26.12`; CI run `53174797789`. |
| SEC-02 (P2) | Admitido | Clave maestra desde `OTP_SECRET` (32 bytes base64) en entorno; los despliegues HTTPS fallan cerrado sin ella; al usarla se borra la fila `otp_secret` legada de SQLite; `code_hash` se limpia al pasar a estado terminal; `code_ciphertext` ya se limpiaba. | `cmd/opencuotp/main_test.go` (`resolveOTPSecret`), `TestHardeningTerminalRequestsClearCodeHash`, `TestHardeningSecretDelete`; variable `OTP_SECRET` fijada en Railway (valor no impreso). |
| SEC-03 (P2) | Admitido (PII verificada en historia; exposición pública no confirmada) | Reescritura de historia con `git filter-repo`: eliminado `.tmp/pool.test.exe` de todos los commits y sustituidos los teléfonos no ficticios por `+5355550000` en blobs históricos; force-push con lease; escaneo de higiene en CI. | `git rev-list --objects --all` sin `pool.test.exe`; `git cat-file -e 476c5df…` falla; escaneo de todos los blobs: **0** teléfonos no ficticios; `scripts/check_hygiene.py` en CI. |
| SEC-04 (P2) | Admitido | `.env.example` sin contraseña usable; política mínima **12 caracteres / máximo 72 bytes**, rechazo de placeholders/valores conocidos y del usuario; login >72 bytes falla limpio; cambio de contraseña usa la misma política. | `TestHardeningAdminPasswordPolicy`, petición de bootstrap con `change-me-now` rechazada. Decisión: no se fuerza cambio de la contraseña existente de producción (ver decisiones). |
| SEC-05 (P2) | Admitido | `TRUSTED_PROXY_HOPS` configurable; `clientIP` usa el extremo derecho confiable de `X-Forwarded-For` solo cuando hay proxies de confianza y lo ignora con 0 (anti-spoofing); Railway fijado a `1`; límites por IP real. | `TestHardeningLoginLimiterTrustedProxyAndXSpoofing`: atacante bloquea su cubeta sin bloquear al admin desde otra IP real; XFF rotado no evade con hops=0. |
| SEC-06 (P2) | Admitido | `/login` comprueba el limitador **antes** de leer el cuerpo, rechaza `Content-Length` > 8 KiB y aplica `MaxBytesReader` de 8 KiB antes de `ParseForm`; formularios admin limitados a 1 MiB. | `TestHardeningLoginBodyLimitAndLimiterBeforeParse`: 2 MB → 413; chunked grande → 413; bloqueado con cuerpo grande → 429. |
| SEC-07 (P2) | Admitido | Rate limit de pairing por IP (20/min) y global (120/min) antes de la DB; pre-chequeo de solo lectura en `CompletePairing`; límite de fallos de autenticación API/WS (60/min por IP, 300/min global) antes de lookups; WebSocket autenticado limitado a 200 mensajes/10 s. | `TestHardeningPairingAndAuthRateLimits` (429 tras cupo); `internal/pool/hub.go` límite por conexión. |
| SEC-08 (P2) | Admitido | Imagen final con usuario/grupo `opencuotp` (UID/GID 10001), `su-exec`, entrypoint que corrige dueño/permisos de `/data` y hace `exec` sin root; `COPY --chown`; rootfs sin procesos root. | `Dockerfile`, `docker-entrypoint.sh`; `docker build` en CI OK; producción desplegada con health `online_devices: 2`. |
| SEC-09 (P2) | Admitido | Android v1.0.5: `UrlTools.isValidPairingWsUrl`/`sameOrigin` exige esquema `https→wss`/`http→ws`, mismo host/puerto y path `/ws/worker`; `saveServerUrl` rechaza cambio de origen sin desvincular; `WorkerService` no envía el Bearer si `wsUrl` no coincide con `serverUrl`. | 13 tests `UrlToolsTest`; 24 tests JVM Android verdes; `lintDebug`/`assembleRelease` OK. |
| SEC-10 (P2) | Admitido | Eliminado el fallback de firma debug del release (sin keystore queda **unsigned**, no debug); `lint.abortOnError=true`; CI verifica que el APK release no esté firmado con `CN=Android Debug`. APK local sigue firmado con el certificado release. | `app/build.gradle.kts`; `apksigner` local: `CN=OpenCuOTP Worker` SHA-256 `6cb156e1…28c9`, `versionCode=6`, `versionName=1.0.5`; paso CI verde. |
| SEC-11 (P3) | Admitido | Verificador de código de pairing con **HMAC-SHA256** y la clave maestra (`HashPairingCodeWithSecret`); se conserva formato 8 caracteres por compatibilidad con workers instalados; hashes vencidos se limpian; rate limit de SEC-07. | `otp_test.go` (dependencia del secreto), `TestHardeningPairingHashRequiresSecretAndExpiredCodeCleared`, `store_test.go`. |
| SEC-12 (P3) | Admitido | `PRAGMA secure_delete=ON` y `wal_checkpoint(TRUNCATE)` tras borrado manual y purga; documentado que un backup completo sigue siendo sensible. | `TestHardeningSecureDeleteAndPhysicalPurge`: marcador ausente en `.db`, `-wal` y `-shm` tras purga/borrado. |
| SEC-13 (P3) | Admitido | `CookieSecure` fail-closed por defecto (solo `http://` explícito o `COOKIE_SECURE=false` lo desactiva); `Dockerfile` fija `COOKIE_SECURE=true`; HSTS en respuestas HTTPS; `X-Forwarded-Proto` solo se confía con `TRUSTED_PROXY_HOPS>0`; variables `OTP_SECRET`, `TRUSTED_PROXY_HOPS=1`, `COOKIE_SECURE=true`, `RETENTION_DAYS=90` fijadas en Railway. Se mantiene `variables.managed=false` en IaC a propósito para no tocar secretos existentes (decisión). | `config_test.go`; `TestHardeningStaticListingFlashSpoofAndHSTS`; producción: `Strict-Transport-Security: max-age=31536000; includeSubDomains`, cookie `HttpOnly; Secure; SameSite=Lax`. |
| SEC-14 (P3) | Admitido | Directorio de DB 0700 y archivo 0600 (`store.Open`), `umask 0077` en entrypoint, chown/chmod de `/data`; documentado que los backups manuales son copias completas que deben cifrarse y restringirse. | `TestHardeningDatabasePermissions` (POSIX; ejecutado en CI Linux); `docker-entrypoint.sh`; diseño actualizado. |
| SEC-15 (P3) | Admitido | `/static/` ya no lista directorios (solo archivos válidos); los toasts usan tokens opacos de un solo uso en servidor (`flashStore`), por lo que `?ok=`/`?err=` arbitrarios se ignoran; se mantiene el escapado de plantillas. | `TestHardeningStaticListingFlashSpoofAndHSTS`; producción `/static/` → 404 y `?ok=SPOOFED` no se refleja. |
| SEC-16 (P3) | Admitido | Cambio de contraseña limitado a 8 fallos/10 min por admin+IP real; la contraseña actual no se puede probar indefinidamente aunque `/login` esté bloqueado. | `TestHardeningPasswordChangeIsThrottled` (9.º intento con contraseña actual correcta rechazado). |
| SEC-17 (P3) | Admitido parcialmente / riesgo aceptado documentado | `JobStore`: limpia `phone`/`body` en estados terminales (migración v2), poda ambiguas `committed`/`sending` >24 h por `created_at`, terminales >48 h, `secure_delete=ON`, borra la DB CE legada y se limpia al desvincular/re-emparejar. **Decisión aceptada:** el token sigue en SharedPreferences de almacenamiento protegido por dispositivo (requisito de direct boot antes del primer desbloqueo); sin backup/D2D, app no debuggable en release y token fuera de logs; envolverlo con Keystore añadiría riesgo de no arrancar antes del unlock. | `JobStore.kt`, `Test` JVM/build; manifiesto con `dataExtractionRules`; documentado en `android/README.md`. |
| SEC-18 (P3) | Admitido | Escanear QR ya no empareja automáticamente: muestra diálogo con origen normalizado, código y advertencia de control de SMS; solo confirma el usuario. Parser QR extraído a lógica pura. | `QrPayload.kt` + 5 tests `QrPayloadTest`; `MainActivity.kt`; build/lint OK. |
| SEC-19 (P3) | Admitido | `JobStore.clearAll()` en desvincular y antes de guardar un nuevo emparejamiento; cambio de origen bloqueado (SEC-09); los jobs antiguos no cruzan la frontera de pairing. | `MainActivity.kt`, `JobStore.kt`; build/lint OK; prueba en dispositivo pendiente (sin ADB en esta sesión). |
| SEC-20 (P3) | Admitido | `data_extraction_rules.xml` excluye todos los dominios (`root/file/database/sharedpref/external/device_*`) en `<cloud-backup>` y `<device-transfer>`; `fullBackupContent=false` y `allowBackup=false`. | Manifiesto fusionado verificado: `dataExtractionRules` y `fullBackupContent=false` presentes; build OK. |
| SEC-21 (P3) | Admitido | `BootReceiver` con `android:exported="false"`; conserva `directBootAware` y las acciones de arranque del sistema. | Manifiesto fusionado: `BootReceiver exported=false`; build OK. No se reiniciaron los teléfonos para re-probar arranque (restricción operativa). |
| SEC-22 (P3) | Admitido | El token de reveal ya no va en la URL: se guarda en `revealStore` y se entrega en cookie `HttpOnly`, `SameSite=Lax`, `Secure` en producción, de un solo uso; la URL queda limpia y el GET consume/borra la cookie. | `TestHardeningRevealCookieNotURL` (Location sin `reveal=`, cookie HttpOnly, segundo GET no re-expone ni acepta `?reveal=`); `TestAuditPRGOneTimeSecrets`. |
| SEC-23 (P3) | Admitido | Actions fijadas por SHA de commit; checksum SHA-256 del wrapper Gradle; imágenes Docker por digest; `govulncheck` fijado a `v1.1.4`, `npm audit`, `check_hygiene.py`, `docker build` y verificación de firma en CI; Dependabot para gomod/npm/gradle/actions/docker; `.dockerignore` ampliado; `go mod tidy` (deps directas ya no figuran `indirect`); docenas de tests nuevos. **Residual aceptado:** sin `verification-metadata.xml` de Gradle ni SCA Android dedicado; Dependabot cubre avisos y no hay CVE conocido en las versiones actuales. | CI run `53174797789` verde en Go (higiene, vet, tests, vuln, build, npm audit, Docker) y Android (24 tests, lint bloqueante, release, firma no debug). |

## Decisiones de producto y límites aceptados

- **SEC-02 — rotación de `OTP_SECRET`:** al pasar de la clave legada en SQLite a la variable
  externa se invalidan OTPs pendientes de ese instante (TTL máximo 1 h). Producción no
  tenía OTPs pendientes al desplegar; documentado en diseño.
- **SEC-04 — contraseña existente:** la política fuerte aplica a nuevos bootstrap y
  cambios de contraseña. No se fuerza el cambio de la contraseña actual de producción
  para no bloquear el único admin sin coordinarlo; se recomienda rotarla a una frase de
  ≥12 caracteres desde Ajustes.
- **SEC-13 — IaC de variables:** se mantiene `variables.managed=false` para no borrar
  secretos existentes de Railway al aplicar IaC; los valores obligatorios quedaron
  fijados en Railway y los defaults del código/Docker son fail-closed. Lista mínima:
  `ADMIN_PASSWORD`, `PUBLIC_URL`, `COOKIE_SECURE=true`, `OTP_SECRET`,
  `TRUSTED_PROXY_HOPS=1`, `RETENTION_DAYS=90`.
- **SEC-17 — token Android en SharedPreferences:** riesgo residual aceptado por el
  requisito de direct boot; mitigado con almacenamiento protegido por dispositivo,
  `dataExtractionRules`, ausencia de backup/D2D, release no debuggable y limpieza de
  payloads/DB.
- **SEC-03 — historia Git:** reescrita localmente y forzada en `origin/main` con
  `--force-with-lease`; el commit auditado `476c5df` pasó a `8d8d893` y el árbol actual
  no contiene el binario ni teléfonos reales en ningún blob. GitHub puede conservar
  objetos antiguos en cachés internas hasta su recolección; si el repo se hace público,
  conviene confirmar con soporte de GitHub que no queden referencias antiguas (no hay
  forks ni tags antiguos).
- **SEC-21 — arranque:** no se reiniciaron los teléfonos (el Redmi 15 da hotspot y el
  Redmi 8 tiene PIN de SIM/teléfono); la entrega de `BOOT_COMPLETED` a un receiver no
  exportado es el comportamiento estándar de Android y queda pendiente de confirmación
  en el próximo reinicio coordinado.

## Verificación global

- `go test -count=1 ./...` → **todos los paquetes `ok`** (config, otp, pool, service,
  store, web; incluye nuevos tests de seguridad).
- `go vet ./...`, `gofmt -l cmd internal web` → limpios.
- `go run golang.org/x/vuln/cmd/govulncheck@v1.1.4 ./...` → **No vulnerabilities found**.
- Android: `testDebugUnitTest` (24 tests), `lintDebug` bloqueante y `assembleRelease`
  (`BUILD SUCCESSFUL`); APK v1.0.5 firmado con el certificado release de siempre.
- CI (GitHub Actions, run `53174797789` sobre `9cd12a9`): **verde** en ambos jobs
  (Go: higiene, gofmt, vet, tests, govulncheck, build, npm audit, Docker build;
  Android: tests, lint, release, firma no debug).
- Escaneo de higiene: `hygiene OK: 184 tracked files checked`; historia sin teléfonos no
  ficticios ni `.tmp/pool.test.exe`.
- Producción (`https://opencuotp-production.up.railway.app`): redeploy OK con imagen
  no-root; `/healthz` → `{"online_devices":2,"status":"ok"}`; `GET /login` con HSTS,
  CSP y cabeceras; login responde `Set-Cookie` `HttpOnly; Secure; SameSite=Lax`;
  `/static/` → 404; `?ok=SPOOFED-PROD` no se refleja; `OTP_SECRET`,
  `TRUSTED_PROXY_HOPS=1`, `COOKIE_SECURE=true`, `RETENTION_DAYS=90` presentes en Railway.
- Integración KHouse y README raíz: fuera de esta resolución; el README raíz sigue
  siendo propiedad del agente de presentación (ver drift pendiente abajo).

## Drift documental pendiente / notas

- `README.md` raíz **no se tocó** por instrucción del dueño (lo reescribe otro agente).
  Debe reflejar: `OTP_SECRET` obligatorio en HTTPS, contraseña ≥12, `TRUSTED_PROXY_HOPS=1`
  en Railway, HSTS/cookie Secure, retención física con `secure_delete`, backups
  cifrados, versión Android 1.0.5, y que el release sin keystore queda sin firmar (no
  debug). El resto de drift (`web/README.md`, `docs/design/opencuotp-v1.md`,
  `android/README.md`, `.env.example`) quedó actualizado.
- `docs/egm/audit-brief.md` se conserva como brief histórico de la auditoría anterior;
  sus líneas de rate limit/backup describen el estado previo a esta resolución.
- APK v1.0.5 compilado y firmado; **pendiente de instalar** en los teléfonos cuando
  estén conectados por ADB (en esta sesión no había dispositivos conectados). El
  emparejamiento y los tokens actuales siguen siendo válidos.
- Dependabot quedó activo y abrió PRs de actualización (golang/alpine/Gradle y
  dependencias Android); no se fusionaron para no introducir cambios no auditados.

## Preparación para repositorio público (1 ene 2027)

- **Licencia:** decisión del dueño **MIT**; añadido `LICENSE` (2026-2027). Añadidos
  `SECURITY.md` (reporte privado vía GitHub Security Advisories), `CONTRIBUTING.md`,
  `CHANGELOG.md`, `.gitattributes` (LF, binarios), plantillas de issue/PR y
  `package.json` marcado `private`/MIT.
- **CI:** añadido `go test -race`, `go mod verify`, `sh -n docker-entrypoint.sh`,
  build `CGO_ENABLED=0`, `assembleDebug` + `assembleRelease`, verificación de APK no
  debuggable y no firmado con clave debug, `timeout-minutes`, `workflow_dispatch`.
  Añadidos workflows condicionados a repo público (`if: !github.event.repository.private`):
  CodeQL (Go) y dependency-review en PRs; en privado se marcan skipped sin fallar.
  Dependabot pasó a actualizaciones **mensuales agrupadas** (minor/patch) con límites;
  los 7 PRs individuales iniciales se cerraron y ramas eliminadas. Dependabot abrió después los PRs #8/#9; ambos fallaron CI porque
  okhttp-android 5.5.1 y androidx.core 1.20.0 exigen compileSdk 37, así que se cerraron
  y se eliminaron sus ramas. La migración a compileSdk 37 queda diferida para después de
  instalar el APK v1.0.5 (no se cambian dependencias del build actual).
- **Metadatos GitHub:** topics añadidos (`android`, `cuba`, `golang`, `htmx`, `kotlin`,
  `otp`, `railway`, `self-hosted`, `sms`, `sms-gateway`, `sqlite`),
  `delete_branch_on_merge=true`; workflow permissions por defecto `read`.
  Tras hacer público el repo hay que activar (requieren repo público):
  `gh repo edit --enable-secret-scanning --enable-secret-scanning-push-protection`,
  `gh api -X PUT repos/Rolandoepdw/open_cuotp/private-vulnerability-reporting` y
  `gh api -X PUT repos/Rolandoepdw/open_cuotp/automated-security-fixes`.
- **Privacidad/higiene:** segunda pasada de reescritura de historia para anonimizar
  seriales ADB y rutas locales (`C:\Users\<user>`, `C:\<local>`) además de la PII de
  teléfonos/binario ya eliminada; escaneo de todos los blobs: 0 coincidencias de
  teléfonos no ficticios, seriales o rutas locales. `check_hygiene.py` ampliado
  (`*.apk`, `*.aab`, `*.p12`, `*.pem`, `*.key`, `.env.*` salvo `.env.example`).
  `python scripts/check_hygiene.py` → `hygiene OK: 194 tracked files checked`.
- **Verificación:** CI runs `53181614482` y `53182386582` verdes (Go con race detector, govulncheck, npm
  audit, Docker, higiene; Android 24 tests, lint, debug/release, firma no debug).
  Producción sin cambios funcionales en este pulido; sigue `online_devices: 2`.
- **Pendientes / decisiones:** README raíz sigue sin tocar (lo reescribe el otro
  agente; debe enlazar LICENSE y actualizar versión/seguridad); hacer público el repo
  y ejecutar los comandos de ajustes anteriores; migrar a compileSdk 37/dependencias tras instalar v1.0.5; rotar
  la contraseña admin de producción a ≥12 caracteres si no se hizo; instalar APK
  v1.0.5 en los teléfonos.
## Actualización Android v1.0.6 / compileSdk 37 (1 ene 2027)

- **Decisión del dueño:** avanzar con `compileSdk 37` solo si funciona en el Redmi 8
  (Android 10 / API 29), manteniendo prioridad de compatibilidad con teléfonos
  antiguos. Resultado: **funciona**.
- `android/app/build.gradle.kts`: `compileSdk = 37`, `minSdk = 26` y `targetSdk = 36`
  sin cambios; `versionCode = 7`, `versionName = "1.0.6"`. No se actualizaron
  dependencias de ejecución (AGP 9.3.1, Kotlin 2.4.20, OkHttp 4.12.0 y AndroidX
  actuales) para no introducir riesgos de compatibilidad; los PRs agrupados de
  Dependabot que exigían SDK 37 quedan diferidos para una revisión dedicada.
- Verificación local: `testDebugUnitTest` (24 tests), `lintDebug` bloqueante y
  `assembleRelease` OK; APK v1.0.6 firmado con el certificado release
  (`apksigner`, `versionCode=7`, `versionName=1.0.6`, `compileSdkVersion=37`,
  `minSdkVersion=26`, `targetSdkVersion=36`, no debuggable).
- **Redmi 8:** `adb install -r` `Success`; `versionCode=7`, `versionName=1.0.6`;
  `WorkerService` en foreground y `/healthz` con `online_devices: 2` (Redmi 8 +
  Redmi 15). El emparejamiento y las preferencias se conservaron. Redmi 15 queda
  pendiente de instalar v1.0.6 por el dueño.
- CI actualizado para instalar `platforms;android-37.0`, `platforms;android-37.2` y
  `build-tools;37.0.0`; el job Android sigue verificando APK no debuggable y no
  firmado con clave debug. CI run `53189995001` verde (Go + Android con compileSdk 37).
- **Ajustes GitHub (aplicados):** con autorización del dueño el repositorio pasó a
  **PUBLIC**; activados secret scanning + push protection, Dependabot alerts y
  automated security fixes, private vulnerability reporting (`enabled: true`) y CodeQL
  (Go, run `53192727453` verde; 0 alertas en code scanning y secret scanning).
  Dependency-review se ejecuta en PRs públicos. El PR agrupado #10 de Dependabot
  (Android minor/patch) quedó abierto y con CI verde para decidir tras instalar v1.0.6
  en el Redmi 15.