# Auditoría de seguridad OpenCuOTP — 2027-01-01

**Commit auditado:** `476c5df843054024b07f065dd8dbce0f9fca5069` (worker v1.0.4, versionCode 5; incluye los arreglos posteriores a la auditoría funcional del 2026-12-31).
**Fecha:** 1 de enero de 2027.
**Tipo:** auditoría adversarial de seguridad de solo lectura, con `ub-mode` y EGM (revisores Goldfish de contexto fresco + Elefante).
**Alcance:** autenticación/autorización, sesiones y cookies, CSRF, rate limiting/lockout, pairing y WebSocket del worker, criptografía y gestión de secretos, datos en reposo/PII/retención, cabeceras/CSP/XSS, validación de entrada y DoS, Android (manifest, almacenamiento local, TLS/cleartext, pairing/QR, firma y build), configuración/despliegue, cadena de suministro, dependencias e historial Git.
**Fuera de alcance:** revisión funcional/de negocio ya realizada el 2026-12-31 (salvo su impacto directo de seguridad).
**Restricciones respetadas:** sin cambios en el repositorio, sin commits, sin leer/imprimir `.env`, `.tmp/railway-info.json` ni keystores, sin mutaciones en producción ni dispositivos, sin SMS reales. Solo se consultó producción en lectura (`GET /login` y `GET /healthz` para cabeceras/estado).

## Resumen ejecutivo

> **BLUF:** No se encontró P0 ni bypass de autenticación, CSRF, XSS, IDOR entre apps, path traversal ni falsificación de sesión. Sí hay **1 hallazgo P1, 9 P2 y 13 P3**. Lo más relevante: el toolchain Go 1.26.3 tiene **22 vulnerabilidades alcanzables de librería estándar** (`govulncheck`), el secreto maestro OTP está en la **misma SQLite** que los cifrados/hashes, quedan **números de teléfono reales en el historial Git**, se acepta la **contraseña de ejemplo** de `.env.example`, el limitador de login colapsa tras el proxy de Railway (bloqueo anónimo del admin), `/login` parsea hasta 10 MB antes de limitar, el pairing público permite amplificación de escrituras en SQLite, el contenedor corre como root, y en Android el **token no está ligado al origen** (cambiar URL lo reenvía a otro host) y el release cae a **firma debug** sin keystore.

| Severidad | Cantidad | IDs |
|---|---|---|
| P0 bloqueante | 0 | — |
| P1 grave | 1 | SEC-01 |
| P2 moderado | 9 | SEC-02 … SEC-10 |
| P3 menor | 13 | SEC-11 … SEC-23 |
| **Total** | **23** | |

### Top riesgos

1. **SEC-01 (P1):** 22 vulnerabilidades alcanzables en la stdlib de Go 1.26.3 (DoS HTTP/2 y HTTP/1, desincronización de conexiones, contexto de `html/template`, `crypto/x509`, `mime/multipart`, etc.; corregidas hasta 1.26.12). CI y `go.mod` usan 1.26.3; Docker usa tag flotante `golang:1.26-alpine` sin digest.
2. **SEC-03 (P2):** PII real (teléfonos) sigue recuperable del historial Git en blobs antiguos de `docs/egm/*` y en el binario `.tmp/pool.test.exe` (18 MB); el HEAD actual está redactado, pero borrar en un commit posterior no limpia la historia.
3. **SEC-02 (P2):** `otp_secret` se guarda en la misma DB que `code_ciphertext`/`code_hash`; una copia de la DB descifra OTPs pendientes y reproduce HMACs.
4. **SEC-04 (P2):** `ADMIN_PASSWORD=change-me-now` de `.env.example` es aceptado por el bootstrap; mínimo de 8 caracteres sin política de fortaleza ni cambio obligatorio.
5. **SEC-05 / SEC-06 / SEC-07 (P2):** bloqueo anónimo del login por IP de proxy compartida; parseo de hasta 10 MB en `/login` antes del limitador; pairing público sin rate limit con escrituras SQLite serializadas.
6. **SEC-09 / SEC-10 (P2):** Android reenvía el token existente al cambiar la URL del servidor/acepta `ws_url` sin validar origen, y el release se firma con clave debug si falta el keystore (incluido CI).

## Metodología y evidencia

- Se cargaron `ub-mode` y `skill-router`; se aplicó la disciplina de `ub-mode` (reproducir con prueba/evidencia antes de afirmar, registro de acciones, sin tocar código) y EGM (cuatro revisores Goldfish de contexto fresco + Elefante + informe anotado + drift).
- **Revisores Goldfish:** `goldfish-web` (backend/auth/API/WS), `goldfish-data` (cripto/secretos/datos/infra/cadena de suministro/historial), `goldfish-android` (worker Android), `goldfish-probes` (verificación adversarial empírica). Informes completos en `evidence/reviews/`.
- **Copias temporales:** todas las sondas se ejecutaron en `C:\Users\Rolando\AppData\Local\Temp\opencode\sec-*` y copias del repo; el repo original no se modificó (`git status` solo muestra `?? docs/audits/2027-01-01/`).
- **Línea base:** `go test -count=1 ./...` y `go vet ./...` en verde antes de las sondas.
- **Escaneos:** `govulncheck@latest ./...` (22 vulnerabilidades alcanzables en stdlib; 10 en paquetes importados no invocadas y 1 en módulo requerido no invocada); `npm audit --omit=dev` → 0 vulnerabilidades; `go mod verify` → módulos verificados; escaneo seguro de historial Git (solo conteos, sin imprimir valores).
- **Producción (solo lectura):** `GET https://opencuotp-production.up.railway.app/login` → 200; cabeceras CSP/XFO/Referrer/Permissions/Cache-Control presentes, `Strict-Transport-Security` ausente; `GET /healthz` → 200 `online_devices: 2`. No se autenticó ni se modificó nada.
- Evidencia detallada e índices en `evidence/README.md`; salidas crudas en `evidence/`.

---

## Hallazgos P1

### SEC-01 — P1 — VERIFIED — Go 1.26.3 tiene 22 vulnerabilidades alcanzables de librería estándar (toolchain/CI sin parchear; imagen Docker flotante)

**Ubicación:** `go.mod:3` (`go 1.26.3`), `.github/workflows/ci.yml:20-23`
(`setup-go` con `go-version-file: go.mod`), `Dockerfile:3` (`golang:1.26-alpine`
sin digest), toolchain local `go1.26.3`.

**Impacto / escenario:** `govulncheck` reporta 22 vulnerabilidades **alcanzables**
desde el código en `net/http`, `mime/multipart`, `net/textproto`,
`html/template`, `crypto/tls`, `crypto/x509` y `encoding/asn1`, con fixes hasta
Go **1.26.12** (algunas desde 1.26.4/1.26.5/1.26.6/1.26.9/1.26.10/1.26.11).
Incluyen denegación de servicio/desincronización HTTP/2 y HTTP/1
(GO-2026-7052, 7039, 7037, 6859, 6617, 6613, 6612, 6611, 6609, 6608, 6603,
6089, 5972), problemas de seguimiento de contexto de `html/template`
(GO-2026-6600/6599/6091 — vector XSS según plantilla), confianza en
certificados intermedios (`crypto/x509` GO-2026-6809, 5037), TLS/ECH
(GO-2026-6607, 6090, 5856), `net/textproto` (GO-2026-5039) y `encoding/asn1`
(GO-2026-5972). Rutas de ejemplo encontradas por el escáner: `web/auth.go:38`
(`ParseForm`), `web/handlers_settings.go:55`, `web/server.go:235,342,362`,
`cmd/opencuotp/main.go:91,108`, `internal/pool/hub.go:84`,
`internal/pool/manager.go:137`. Localmente/CI se compila con 1.26.3; la imagen
Docker usa un tag flotante que podría resolver un parche más nuevo, pero no es
reproducible ni verificable por el repo.

**Evidencia / reproducción:** `evidence/govulncheck.txt` (salida completa;
resumen al final: «Your code is affected by 22 vulnerabilities from the Go
standard library»). `go version` → `go1.26.3 windows/amd64`
(`evidence/go-version.txt`). `go.mod` y CI citados arriba.

**Dirección recomendada (no aplicada):** subir `go.mod` a Go ≥1.26.12 (o la
última 1.26.x parcheada), actualizar el toolchain de desarrollo y CI
(`setup-go`), fijar la imagen `golang` por digest/versión parcheada y añadir
`govulncheck` como gate de CI.

---

## Hallazgos P2

### SEC-02 — P2 — VERIFIED — La clave maestra OTP (HMAC/AES) está en la misma SQLite que los cifrados y hashes

**Ubicación:** `internal/store/migrations/0001_init.sql:20-24` (`app_secrets.value BLOB`),
`internal/store/store.go:135-156` (`Secret` genera/lee `otp_secret` en DB),
`internal/otp/otp.go:69-81,97-139` (claves derivadas de ese secreto),
`internal/service/service.go:255-271` (se guardan `code_hash` y `code_ciphertext`),
`cmd/opencuotp/main.go:62-70` (secreto se carga solo desde DB; sin variable de entorno/KMS).

**Impacto / escenario:** una copia del archivo `/data/opencuotp.db` (backup
manual, snapshot del volumen, acceso SSH/filtración) contiene el secreto
`otp_secret` **y** los hashes/cifrados; con solo la DB se descifran OTPs
pendientes (`code_ciphertext` con AES-GCM) y se recalculan hashes HMAC de
cualquier solicitud (6 dígitos → 10^6 candidatos trivial), además de obtener
PII, hashes de admin/API keys/tokens y material de sesión/CSRF. El cifrado solo
protege columnas aisladas, no la DB/backup como conjunto; no hay fuente externa
de clave ni rotación/versionado.

**Evidencia / reproducción:** sonda `TestSecProbeAtRestAndRetention`
(`evidence/goldfish-data-probes.log`, fuente en `evidence/probes/`):
`db_copy_has_pending_and_secret=true`, `decrypt_from_db_copy_ok=true`,
`hash_matches_from_db_copy=true`. El brief de auditoría actual ya reconoce que
`otp_secret` vive en SQLite (`docs/egm/audit-brief.md:245-246`).

**Dirección recomendada (no aplicada):** inyectar la clave maestra desde
entorno/gestor de secretos (no en la misma DB), versionarla para rotación,
limpiar `code_hash` al terminar el OTP y restringir backups/acceso al volumen.

### SEC-03 — P2 — VERIFIED (presencia) / SUSPECTED (exposición pública) — Números de teléfono reales permanecen en el historial Git

**Ubicación:** blobs históricos de `docs/egm/audit-brief.md` y
`docs/egm/checklist.md` en commits `948f20d` y `fc36fc7` (redactados después en
`f48e30c`/HEAD); blob `.tmp/pool.test.exe` añadido en `7f7b2d3` y borrado del
índice en `92f8e18` (17.988.096 bytes, sigue en la base de objetos Git). El
propio `docs/audits/2026-12-31/JUDGE-RESOLUTION.md:129-134` admite que el
artefacto de 18 MB contenía «números reales» y que se sustituyeron los de
`audit-brief.md`/`checklist.md`; la limpieza se hizo en el árbol actual, no en
la historia.

**Impacto / escenario:** cualquiera con acceso de lectura al repositorio (o un
fork/caché) puede recuperar commits antiguos y extraer números personales
reales de SIM/destinatarios y el binario de test; riesgo de privacidad,
ingeniería social/SIM-swap y contradicción con la redacción declarada. No se
encontraron API keys, tokens, contraseñas ni claves privadas en la historia
accesible.

**Evidencia / reproducción:** `evidence/history-pii-scan.txt` (solo conteos,
sin valores): `948f20d`/`fc36fc7` cada doc con 6 tokens de teléfono y 6 no
ficticios; `f48e30c`/HEAD con 6 ficticios; `7f7b2d3:.tmp/pool.test.exe` 22
tokens (21 ficticios, 1 no ficticio). `git cat-file -s 7f7b2d3:.tmp/pool.test.exe`
→ 17988096; `git log --all --name-status -- .tmp` muestra A en `7f7b2d3` y D en
`92f8e18`. No se consultó la visibilidad pública de GitHub ni forks.

**Dirección recomendada (no aplicada):** tratar como incidente de PII: reescribir
historia (`git filter-repo`/equivalente) para excluir el binario y los blobs
antiguos, force-push coordinado y limpieza de forks/cachés; añadir escaneo
PII/secretos pre-commit/CI (incluyendo binarios) y no versionar artefactos.

### SEC-04 — P2 — VERIFIED — Se acepta la contraseña de ejemplo conocida de `.env.example`; política de contraseña débil

**Ubicación:** `.env.example:6` (`ADMIN_PASSWORD=change-me-now`),
`internal/store/admins.go:35,39-64,86-104` (solo `len >= 8`, nunca rechaza
valores de ejemplo; sin cambio obligatorio en primer login),
`web/auth.go:37-73` (login admin), `README.md:234-242` (pide editar`.

**Impacto / escenario:** si un operador copia `.env.example` a `.env`/variables
de despliegue y no cambia el valor, queda un admin público `admin` /
`change-me-now` en un panel expuesto a Internet que controla SMS, gasto, API
keys, teléfonos y verificación OTP. El mínimo de 8 caracteres no exige
complejidad ni comprueba filtraciones; no hay aviso/forzado de cambio. No se
leyó `.env`/producción para verificar credenciales reales; el valor de ejemplo
sí se verificó aceptado en bootstrap/autenticación.

**Evidencia / reproducción:** sonda `TestProbeDefaultAdminPasswordAccepted`
(`evidence/probes-output.txt`): bootstrap y login con `change-me-now`
satisfactorios. `go test`/code `EnsureBootstrapAdmin` solo rechaza `<8`.
Nota: `GenerateFromPassword` rechaza >72 bytes, pero el login
`CompareHashAndPassword` no tiene validación propia de longitud; sin impacto
directo más allá de la política débil.

**Dirección recomendada (no aplicada):** eliminar el valor utilizable de
`.env.example` (placeholder que falle o vacío con instrucción de generación),
rechazar valores por defecto/conocidos en bootstrap/cambio, subir el mínimo
(p. ej. ≥12 y passphrase), forzar cambio en primer login y no registrar la
contraseña.

### SEC-05 — P2 — VERIFIED (local) / SUSPECTED (topología proxy de producción) — Limitador de login por IP de peer TCP colapsa tras el proxy de Railway: bloqueo anónimo del admin

**Ubicación:** `web/auth.go:16-24` (`clientIP` usa solo `RemoteAddr`),
`web/auth.go:37-51` (`reserve` antes de comprobar credenciales),
`web/server.go:464-515` (8 fallos / 10 min por clave), `Dockerfile:11-20`
(Go escucha HTTP plano detrás del proxy TLS de Railway),
`README.md:248-259` (Railway).

**Impacto / escenario:** en Railway el TLS termina en el proxy; todas las
conexiones pueden llegar al proceso Go con la misma IP de peer
(`RemoteAddr`). Un atacante anónimo envía 8 `POST /login` fallidos cada 10 min:
la única cubeta se llena y el admin legítimo, incluso con la contraseña
correcta, recibe `429` durante 10 min (repitiendo, bloqueo indefinido de login;
las sesiones activas de 7 días siguen funcionando). Es un ataque de
disponibilidad trivial (8 peticiones/10 min) que impide al admin entrar tras
logout/expiración o en un dispositivo nuevo. No se pudo confirmar la IP de peer
real en producción sin inspeccionar el entorno; la topología documentada lo
hace muy probable.

**Evidencia / reproducción:** `TestSecProbeLoginLockoutSharedPeer`
(`evidence/goldfish-web-probes.log`) y
`TestSecProbeLoginLimiterIgnoresXFFAndLocksSharedProxy`
(`evidence/goldfish-probes-run.log`): 8 fallos desde peer compartido con
`X-Forwarded-For` rotado → login correcto desde otro XFF pero mismo peer =
`429`; desde peer distinto = `303` + cookie. Rotar XFF no evade el límite.

**Dirección recomendada (no aplicada):** resolver IP real solo cuando el peer
sea un proxy de confianza configurable (CIDRs/hops), mantener la protección
anti-XFF-spoofing, y usar backoff/progressive delay o límites que no permitan a
un tercero bloquear al único admin desde otra IP real.

### SEC-06 — P2 — VERIFIED — `/login` parsea hasta ~10 MiB antes del limitador y sin `MaxBytesReader` (amplificación DoS no autenticada)

**Ubicación:** `web/auth.go:37-51` (`r.ParseForm()` en línea 38 antes de
`s.login.reserve` en 47), `web/server.go:526-537` (solo API JSON y pair tienen
`MaxBytesReader`), `cmd/opencuotp/main.go:79-86` (timeouts pero sin límite de
cuerpo), `web/server.go:418-440` (`requireCSRF` también parsea formularios admin).

**Impacto / escenario:** `POST /login` es público y `ParseForm` lee el cuerpo
`application/x-www-form-urlencoded` completo hasta el tope interno de Go de
10 MiB + 1 **antes** de aplicar el limitador. Un 8 MB provocó ~24 MB de
asignaciones (~3×) y ~13.6 ms CPU en la sonda; peticiones concurrentes pueden
causar presión de GC/OOM/CPU en el contenedor. El path ya bloqueado `429`
también lee todo el cuerpo; los cuerpos >10 MiB devuelven 400 sin consumir
cupo del limitador y pueden repetirse. Se agrava con las vulnerabilidades de
`mime/multipart`/`net/http` de SEC-01.

**Evidencia / reproducción:** sonda propia `TestProbeLoginBodySizeLimit`
(`evidence/probes-output.txt`): `POST /login` de 2.097.186 bytes → `401` en
~57 ms (sin 413). Sonda `TestSecProbeLoginBodyAllocEvenWhenLocked` /
`TestSecProbeLoginParseBeforeLimiter` (`evidence/goldfish-probes-run.log`,
`evidence/goldfish-web-probes.log`): cuerpo 8 MB incluso con limitador lleno
`429`, `totalAllocDelta=24.3MB ratio=3.0x`; cuerpo >10 MiB leído hasta
10.485.761 bytes y sin consumir cupo.

**Dirección recomendada (no aplicada):** aplicar `http.MaxBytesReader` de
pocos KiB en `/login` y formularios antes de `ParseForm`, rechazar
`Content-Length` excesivo y comprobar el limitador antes de parsear si es
posible.

### SEC-07 — P2 — VERIFIED — `POST /api/worker/pair` público sin rate limit: cada intento inválido es una escritura SQLite serializada que degrada todo el servicio

**Ubicación:** `web/worker.go:44-80` (`handleWorkerPair` público; sin limiter),
`internal/store/devices.go:236-251` (`CompletePairing` ejecuta `UPDATE devices`
condicional por cada intento, incluso con código inválido),
`internal/store/store.go:64` (`SetMaxOpenConns(1)` serializa toda la DB),
`web/api.go:15-39` y `web/worker.go:82-106` (lookups DB sin throttle para API
key/device token inválidos), `internal/pool/hub.go`/`manager.go` (WS autenticado
sin límite de tasa de mensajes).

**Impacto / escenario:** un atacante anónimo puede inundar
`POST /api/worker/pair` con códigos basura; cada petición ejecuta un `UPDATE`
sobre la única conexión SQLite y compite con sesiones, dashboard, API OTP,
heartbeats y despacho. Sonda: 40 intentos secuenciales → 40×400 sin 429; flood
de 24 goroutines procesó 2.101 intentos inválidos en <1 s y la latencia de
`GET /apps` autenticado subió de p50 0,51 ms / p95 0,70 ms a p50 7,3 ms / p95
25,1 ms (~14×/~36×). El código de pairing es de 40 bits y TTL 15 min, por lo
que la fuerza bruta online es inviable, pero el endpoint es un vector de
agotamiento de recursos/DoS; mismo patrón (lecturas) en API keys y Bearer WS
inválidos. El WS autenticado tampoco limita tasa de heartbeats/eventos.

**Evidencia / reproducción:** `TestSecProbePairingNoRateLimitAndDBContention`
(`evidence/goldfish-probes-run.log`):
`pair flood: total=2101 status400=2101` y latencia `GET /apps` p50
`510.5µs→7.3055ms`, p95 `695.9µs→25.0942ms`; `TestSecProbePublicEndpointsNoRateLimit`
(`evidence/goldfish-web-probes.log`): 50 intentos inválidos → 50×400/401 sin
429.

**Dirección recomendada (no aplicada):** rate limiting por IP real y global
antes de tocar la DB en pairing y fallos de auth de API/WS (token buckets,
backoff, negative cache), limitar concurrencia de la ruta pública de escritura
y añadir tope de tasa por conexión WS.

### SEC-08 — P2 — VERIFIED — El contenedor final Docker corre como root con volumen `/data` escribible y sin endurecimiento de runtime

**Ubicación:** `Dockerfile:11-20` (etapa final `FROM alpine:3.22`, sin
`USER`/`--chown`; `ENTRYPOINT ["/app/opencuotp"]`),
`internal/store/store.go:45-51` (directorio DB `0o755`),
`.railway/railway.ts:8-18` (volumen `/data`, sin control de usuario).

**Impacto / escenario:** cualquier RCE/file-write en el servicio Go, driver
SQLite o stack web se ejecuta como UID 0 dentro del contenedor y puede
leer/escribir todo el sistema de archivos y `/data` (DB con PII, secreto OTP,
hashes, backups), instalar herramientas o intentar escapes de contenedor. La
DB/WAL creadas por root quedan root-owned, complicando luego un usuario no root.

**Evidencia / reproducción:** inspección estática de `Dockerfile` (sin línea
`USER`; Alpine por defecto root). No se construyó/ejecutó contenedor.

**Dirección recomendada (no aplicada):** crear usuario/grupo dedicado en la
etapa final, `COPY --chown`, `USER` no root, inicializar propiedad de `/data`,
y considerar rootfs de solo lectura/capability drops si Railway lo permite.

### SEC-09 — P2 — VERIFIED — El token de dispositivo Android no está ligado al origen: cambiar la URL lo reenvía a otro host y `ws_url` se confía literalmente

**Ubicación:** `android/.../ui/MainActivity.kt:312-362` (`pairWithServer`
acepta `ws_url` en 345-351), `:364-385` (`saveServerUrl` cambia
`serverUrl`/`wsUrl`, deja `deviceToken` intacto, limpia `authRejected`,
re-enable y reinicia), `data/Prefs.kt:57-67,102-114` (token y URL sin
asociación de origen), `service/WorkerService.kt:295-314` (envía
`Authorization: Bearer $token` a `prefs.wsUrl`).

**Impacto / escenario:** la pantalla de emparejado mantiene disponible el campo
URL y «Guardar URL»; al guardar una URL nueva solo se exige `https://`, se
conserva el token y el worker se conecta al nuevo host enviando el Bearer
token anterior. Si el usuario es engañado (dominio parecido/falso), comete un
error o migra de servidor, el nuevo host recibe un token válido para el
servidor original; con él puede conectarse a `/ws/worker` como el dispositivo,
recibir `job_offer` con teléfonos/cuerpos OTP y falsificar resultados, además
de poder ordenar SMS arbitrarios al teléfono si el host es malicioso. Además
`pairWithServer` guarda el `ws_url` devuelto sin verificar esquema/host/puerto
frente a la URL introducida; un servidor de pairing comprometido/mal
configurado puede redirigir el token a otro host HTTPS/WSS (el manifiesto
release sí bloquea cleartext).

**Evidencia / reproducción:** revisión de código/traza anterior; APK release
local verificado con `usesCleartextTraffic=false` y OkHttp 4.12 aplica la
política de cleartext. No se probó con dispositivo; el flujo es directo en
`MainActivity`.

**Dirección recomendada (no aplicada):** tratar cambio de origen como nuevo
emparejamiento (borrar token y exigir código nuevo), validar que `ws_url` sea
`wss://` y mismo host/puerto que la base (o confirmación explícita), asociar
token a origen y añadir confirmación de que se está re-pareando.

### SEC-10 — P2 — VERIFIED — El release Android cae silenciosamente a firma debug si falta el keystore (CI lo hace); lint no bloqueante

**Ubicación:** `android/app/build.gradle.kts:21-47` (release: si existe
`keystore.properties` usa firma release; si no, `signingConfig =
signingConfigs.getByName("debug")` en 43-45), `:54-56`
(`lint { abortOnError = false }`), `.github/workflows/ci.yml:64-69`
(`testDebugUnitTest`, `lintDebug`, `assembleRelease` sin keystore ni
verificación de firma).

**Impacto / escenario:** un checkout limpio (CI o máquina sin keystore)
produce `app-release.apk` firmado con la clave debug de AOSP/runner; CI queda
verde sin detectar la mala configuración. Un APK «release» con clave debug
pública no puede actualizar instalaciones legítimas y, si se distribuye,
expande una identidad de firma no confiable. `lint` no puede fallar el gate de
CI. El APK release local actual sí está firmado con el certificado release
`CN=OpenCuOTP Worker` (verificado por el revisor Android), por lo que el
defecto es la ruta de fallback/CI, no el artefacto local actual.

**Evidencia / reproducción:** inspección de `build.gradle.kts`/CI;
`android/keystore.properties` ausente en checkout limpio (ignorado);
`git check-ignore` confirma keystore/properties ignorados y no rastreados.
Revisor Android verificó APK local release no debuggable, cleartext false,
firma release; APK debug separado `com.opencuotp.worker.debug`.

**Dirección recomendada (no aplicada):** fallar `assembleRelease` si no hay
keystore release (o generar artefacto explícitamente no firmado que no parezca
instalable), inyectar keystore solo en job protegido, verificar certificado con
`apksigner` en CI y hacer lint bloqueante o baseline explícito.

---

## Hallazgos P3

### SEC-11 — P3 — VERIFIED — Código de pairing de 40 bits con SHA-256 sin sal; endpoint público sin throttle

**Ubicación:** `internal/otp/otp.go:23,361-373,386-389` (alfabeto 32, 8
caracteres = 40 bits; `HashPairingCode` = SHA-256 sin secreto),
`internal/store/devices.go:207-250` (hash+expiry; consume atómico),
`web/worker.go:44-80` (endpoint público sin rate limit).

**Impacto / escenario:** si se filtra una copia de la DB mientras existe un
código de pairing activo (TTL 15 min), su hash SHA-256 sin pepper es
brute-forceable offline en 2^40 (factible en minutos con GPU); recuperar el
código permite llamar al endpoint público antes de expirar y obtener un token
de dispositivo. Requiere lectura previa de DB + ventana activa. Online es
inviable (2^40) y el consumo de un solo uso/expiración/normalización están
bien. Tokens API/device/session son 256 bits y no son crackeables.

**Evidencia / reproducción:** cálculo estático de entropía 32^8 = 2^40; hash
sin HMAC; sonda de pairing confirma 40 bits y ausencia de 429; ver
`evidence/reviews/goldfish-data.md` y `goldfish-probes.md`.

**Dirección recomendada (no aplicada):** hashear códigos con HMAC usando un
secreto fuera de la DB (o aumentar entropía/token de pairing ≥128 bits),
rate-limit del endpoint y limpiar hashes expirados.

### SEC-12 — P3 — VERIFIED — La retención/borrado es solo lógico: PII/OTP borrados quedan en WAL/páginas libres de SQLite (`secure_delete=0`)

**Ubicación:** `internal/store/otp_jobs.go:709-741` (`DeleteOTPRequest`,
`PurgeOldOTPRequests`), `internal/store/store.go:58` (WAL,
`synchronous=NORMAL`, sin `secure_delete`), `internal/pool/manager.go:58,72-96,109,126-128`
(purga al arrancar y cada 6 h), `Dockerfile:18`/`README.md:130-131,244-245`
(retensión 90 días).

**Impacto / escenario:** la fila desaparece lógicamente (y hay cascade), pero
con `secure_delete=0` y WAL los bytes de teléfonos, referencias, hashes o
ciphertext pueden recuperarse del WAL y de páginas libres del archivo hasta
VACUUM/sobrescritura. Un atacante con copia de DB/WAL/backup puede recuperar
PII/OTP que la retención decía haber eliminado; es un gap de privacidad, no
un exploit remoto.

**Evidencia / reproducción:** `TestSecProbeAtRestAndRetention`
(`evidence/goldfish-data-probes.log`): marcador sintético
`RETENTION-PII-MARKER...`; `purged_rows=1`, `rows_after_purge=0`,
`pragma_secure_delete=0`, `marker_in_wal_after_purge_open=true`, y tras
`Close()` él sigue en el archivo principal (`size=192512 marker=true`).

**Dirección recomendada (no aplicada):** activar `PRAGMA secure_delete=ON` o
`VACUUM`/checkpoint controlado tras purgas, y proteger/expirar backups; no
prometer borrado físico si no se aplica.

### SEC-13 — P3 — VERIFIED (código/headers) — Cookie `Secure` fail-open sin `PUBLIC_URL` https, HSTS ausente y variables de seguridad no gestionadas por IaC

**Ubicación:** `internal/config/config.go:30-43` (`CookieSecure` false salvo
`PUBLIC_URL` https o `COOKIE_SECURE=true`), `web/server.go:307-316` (sin
`Strict-Transport-Security`), `web/server.go:442-460` (cookie),
`.env.example:7-8` (`PUBLIC_URL`/`COOKIE_SECURE` comentados),
`.railway/railway.ts:16-18` (`variables: { managed: false }`),
`web/worker.go:15-24` (`X-Forwarded-Proto` cuando falta `PUBLIC_URL`).

**Impacto / escenario:** un despliegue nuevo/recreado o una copia de
`.env.example` sin `PUBLIC_URL=https` ni `COOKIE_SECURE=true` emite la cookie
de sesión sin `Secure`; si el servicio es accesible por HTTP (p. ej. borde que
no redirige, LAN en `0.0.0.0`, ataque de downgrade), la sesión admin de 7 días
puede capturarse/reejugar. La producción documenta `COOKIE_SECURE=true`, pero
la IaC deja las variables sin gestionar y el header HSTS no está presente en
respuestas HTTPS; verificado en producción `GET /login` → sin
`Strict-Transport-Security` (sí CSP/XFO/Referrer/Permissions/Cache no-store).
`X-Forwarded-Proto` podía influir en `ws_url`/QR si faltara `PUBLIC_URL`
(producción lo define).

**Evidencia / reproducción:** `TestSecProbeConfigCookieSecureDefaults` y
`TestSecProbeHeadersStaticHealth` (`evidence/goldfish-probes-run.log` y
`goldfish-web-probes.log`); `evidence/prod-headers.txt` (producción, solo
lectura, HSTS vacío); `evidence/reviews/goldfish-data.md` SEC-DATA-06.

**Dirección recomendada (no aplicada):** fail-closed en producción (exigir
`COOKIE_SECURE=true`/`PUBLIC_URL` https o forzar `Secure`), añadir HSTS cuando
se sirva por HTTPS, declarar/validar variables obligatorias en despliegue y no
derivar URLs de pairing de headers no confiables sin `PUBLIC_URL`.

### SEC-14 — P3 — VERIFIED (código; POSIX inferido) — Permisos de SQLite (dir 0755 / archivo default umask) y backups manuales en texto plano

**Ubicación:** `internal/store/store.go:44-51` (`MkdirAll(dir, 0o755)`, sin
`chmod`), `internal/store/store.go:58-64` (WAL), `README.md:263-265` (backup
copiando `/data/opencuotp.db` con app detenida), `Dockerfile:11-20` (root).

**Impacto / escenario:** en host multiusuario/contenedor lateral/volumen
compartido, directorio 0755 y archivos 0644 típicos (umask 022) exponen la DB
completa (secreto OTP, PII, hashes, sesiones) a otros UIDs; los backups
manuales son copias completas en texto plano con los mismos secretos/PII, sin
procedimiento cifrado/restore probado. No es exploit remoto por sí solo.

**Evidencia / reproducción:** inspección estática; sonda de retención confirma
que `Store.Close` deja solo el `.db` (WAL checkpoint/eliminación); no se probó
umask POSIX en Windows.

**Dirección recomendada (no aplicada):** directorio `0700`/archivos `0600`,
usuario no root (SEC-08), backups cifrados con control de acceso/restauración
probada.

### SEC-15 — P3 — VERIFIED — Endurecimiento web menor: listado de directorio `/static/` y toasts de flash reflejados desde query (`ok`/`err`) con spoofing de contenido (sin XSS)

**Ubicación:** `web/server.go:140-144` (`http.FileServer` sobre `static/`),
`web/server.go:251-267` (`baseData`: `Flash`/`FlashErr` desde query),
`web/templates/layout.html:106-123` y `login.html:41` (render escapado).

**Impacto / escenario:**
1. `GET /static/` devuelve listado HTML de `css/ fonts/ img/ js/ vendor/`
   (solo assets públicos; probados `../`, `%2e%2e`, `..%2f`, `..\`, `..;` y
   doble slash → 307/404 sin fuga de plantillas/código). Información mínima.
2. Cualquier URL a `/login?ok=...` o página admin con `?err=...` muestra texto
   arbitrario del atacante como toast/banner de éxito/error de origen
   confiable; está escapado por `html/template` (no XSS), pero permite
   phishing/redress visual (p. ej. «sesión expirada, vuelve a entrar» falso).
   El log de peticiones no registra query strings.

**Evidencia / reproducción:** `TestSecProbeXSSHeadersCookiesRedirectsStatic`,
`TestSecProbeXSSEscaping` (`evidence/goldfish-probes-run.log`,
`evidence/goldfish-web-probes.log`): `/static/` 200 listando; `?ok=<img ...>`
se refleja escapado como `&lt;img...&gt;`.

**Dirección recomendada (no aplicada):** deshabilitar directory listing
(handler estático propio/index) y usar mensajes flash por códigos
server-side/allowlist en vez de texto arbitrario de query.

### SEC-16 — P3 — VERIFIED — El cambio de contraseña no tiene throttling: permite fuerza bruta de `current_password` con sesión válida aunque `/login` esté bloqueado

**Ubicación:** `web/handlers_settings.go:97-124`
(`AuthenticateAdmin` en línea 114 sin `loginLimiter`/backoff; ruta
`web/server.go:189` protegida por sesión+CSRF).

**Impacto / escenario:** un atacante con cookie de sesión válida (7 días) y
token CSRF puede probar ilimitadamente la contraseña actual admin vía
`POST /settings/password` al ~54 ms/intento (~18/s aquí); al acertar fija una
contraseña nueva y revoca todas las sesiones, bloqueando al admin legítimo.
El requisito de sesión existente lo limita a P3, pero anula el control de
lockout de credenciales.

**Evidencia / reproducción:** `TestSecProbePasswordChangeUnthrottled`
(`evidence/goldfish-probes-run.log`): con `/login` ya en 429, 12 intentos con
`current_password` incorrecta se procesaron en 648 ms (54 ms/intento), todos
con mensaje normal, sin 429.

**Dirección recomendada (no aplicada):** aplicar el mismo limitador/backoff a
fallos de contraseña actual en `/settings/password` (por sesión/admin/IP),
invalidar sesión tras N fallos y considerar re-autenticación para cambios.

### SEC-17 — P3 — VERIFIED — Android: token en SharedPreferences plano y OTP/teléfono en SQLite local hasta 7 días; filas ambiguas nunca se podan y DB CE antigua queda abandonada

**Ubicación:** `android/.../data/Prefs.kt:14-18,65-67,102-114`;
`data/JobStore.kt:24-37,43-64,98-113,284-294`;
`service/WorkerService.kt:607-620` (`sweepStaleSending` hace `touchSending`
indefinidamente); ausencia de limpieza de la DB CE previa a v1.0.1.

**Impacto / escenario:** `device_token` está en
`device_sharedpref/SharedPreferences` plano (almacenamiento protegido por
dispositivo, necesario para direct boot); `worker_jobs.db` guarda `phone` y
`body` renderizado (contiene el código OTP) en claro. Filas terminales duran
7 días (aunque replay solo usa 24 h); filas `accepted` 1 h; filas `committed`
y `sending` **nunca** se podan y `sweepStaleSending` refresca `updated_at`
indefinidamente, así que un recibo perdido deja teléfono/OTP para siempre y
crece la DB; la DB CE antigua (≤v1.0.0) se abandona sin borrar. En dispositivo
root/forense/debug o backup extraído se leen OTPs recientes y el token bearer
de larga vida (con el que se puede impersonar el worker y recibir OTPs
futuros). Mitigaciones: release no debuggable, `allowBackup=false`, sin
cleartext, FBE/DP; riesgo local/defense-in-depth. Nota: el token en DP y la
capacidad de enviar SMS antes del primer unlock son un riesgo aceptado del
diseño direct-boot.

**Evidencia / reproducción:** `python jobstore_retention_probe.py`
(`evidence/goldfish-android-jobstore-probe.log`):
`remaining after prune(now): ['comm', 'send', 'sent_new']`; revisión
`goldfish-android`/`goldfish-data`.

**Dirección recomendada (no aplicada):** minimizar retención (limpiar
`phone`/`body` al terminar o conservar solo IDs/estados/códigos necesarios),
podar `committed`/`sending` ambiguos tras expiración+grace con tombstone,
`secure_delete`, considerar Keystore/envoltura de token compatible con direct
boot, borrar DB CE antigua tras migración y limpiar al desvincular (SEC-19).

### SEC-18 — P3 — VERIFIED — El escaneo QR auto-empareja con un servidor arbitrario sin confirmación (QR malicioso = control de pasarela SMS)

**Ubicación:** `android/.../ui/MainActivity.kt:247-270` (`handleQrPayload`
fija URL/código y llama `startPairing()`), `:272-310` (`startPairing` solo
valida URL normalizada, https en release y código de 8 chars; POST, guarda
token/ws_url y arranca servicio), `res/layout/activity_main.xml:166-208`
(campos QR/código sin preview de destino).

**Impacto / escenario:** un QR malicioso (JSON `{url,code}` o URL con
`?code=`) se introduce y empareja automáticamente sin mostrar/confirmar el
origen ni avisar que concede control de SMS. Si el usuario escanea un QR
atacante con `https://` y código válido de su servidor, el teléfono queda
emparejado al atacante, que recibe token/telemetría y puede ordenar
`SmsManager.sendTextMessage` a números arbitrarios (SMS premium/internacional/
abuso con costo del dueño) y recibir resultados. Precondición: escanear un QR
del atacante y tener SEND_SMS; el release solo garantiza TLS, no que el host
sea el del dueño.

**Evidencia / reproducción:** traza de código `goldfish-android` SEC-AND-03;
sin prueba en dispositivo.

**Dirección recomendada (no aplicada):** tras escanear, mostrar origen
normalizado, código y advertencia («concede control de SMS a este servidor»)
con confirmación explícita; rechazar no-HTTPS y opcionalmente exigir confirmar
el código/URL manualmente en el primer emparejamiento.

### SEC-19 — P3 — VERIFIED — Desvincular/re-emparejar no limpia `JobStore`: jobs antiguos cruzan la frontera de pairing y `committed` viejos pueden enviarse

**Ubicación:** `android/.../ui/MainActivity.kt:387-403` (`confirmUnpair` solo
`stopService` + `prefs.clearPairing()`), `data/Prefs.kt:116-124` (no toca DB),
`service/WorkerService.kt:450-455` (`replayRecent` en cada conexión), `:534-553`
(`recoverCommittedJobs` tras welcome/config), `:623-660` (replay/recovery),
`:591-605` (`startSmsForJob` envía phone/body guardados).

**Impacto / escenario:** tras desvincular, la DB protegida por dispositivo
queda (terminales hasta 7 días, ambiguas indefinidamente). Al re-emparejar a
otro servidor, `replayRecent` envía metadatos de jobs del servidor anterior al
nuevo (job_id/attempt_id/resultados), y si había una fila `committed` antigua
(ventana estrecha de crash/DB exception antes de `markSending` o recuperación
no alcanzada antes de desvincular) que no expiró, `recoverCommittedJobs` la
envía al destinatario antiguo usando la hora del nuevo servidor y reporta
`job_started` al nuevo. También quedan teléfonos/cuerpos OTP del usuario
anterior en el dispositivo. La UI solo promete borrar el token.

**Evidencia / reproducción:** traza de código `goldfish-android` SEC-AND-06;
sin llamada a `JobStore`/`deleteDatabase` en unpair/clearPairing.

**Dirección recomendada (no aplicada):** asociar cada fila local a una
identidad de pairing/servidor y, al desvincular/cambiar origen, borrar la DB o
cuarentenar filas para que nunca se reproduzcan/se envíen a otro servidor;
`recoverCommittedJobs` solo para el pairing actual.

### SEC-20 — P3 — VERIFIED (config; impacto D2D depende del OEM) — `allowBackup=false` sin `dataExtractionRules` puede permitir transferencia D2D Android 12+ del token y DB OTP

**Ubicación:** `android/app/src/main/AndroidManifest.xml:20-27` (`allowBackup="false"`,
sin `android:dataExtractionRules` ni `fullBackupContent`); merged manifest
verificado sin `dataExtractionRules`; `Prefs.kt:14-18`, `JobStore.kt:31-37`.

**Impacto / escenario:** según la documentación Android, en API 31+ y algunos
fabricantes `allowBackup=false` desactiva backup/restore en la nube pero **no
necesariamente** la transferencia dispositivo-a-dispositivo (D2D); sin
`dataExtractionRules` que excluya `<device-transfer>`, una migración de
teléfono podría copiar `opencuotp_worker` (URL+token) y `worker_jobs.db`
(teléfonos/cuerpos OTP) al nuevo equipo, duplicando la credencial y datos
sensibles. No se probó en dispositivo/OEM.

**Evidencia / reproducción:** manifiesto actual y merged (revisor Android);
atributos `allowBackup=false`/`usesCleartextTraffic=false`; sin
`dataExtractionRules`.

**Dirección recomendada (no aplicada):** añadir `android:dataExtractionRules`
con `<cloud-backup>`/`<device-transfer>` excluyendo dominios root/file/database/
sharedpref y device_* o proteger el token en almacenamiento no transferible.

### SEC-21 — P3 — VERIFIED — `BootReceiver` exportado con acción no protegida `QUICKBOOT_POWERON`

**Ubicación:** `android/app/src/main/AndroidManifest.xml:62-73`
(`BootReceiver` `exported="true"` con `LOCKED_BOOT_COMPLETED`,
`BOOT_COMPLETED`, `QUICKBOOT_POWERON`, `MY_PACKAGE_REPLACED`),
`service/BootReceiver.kt:8-18`, `service/WorkerService.kt:66-74`
(`ensureRunning` solo si paired && workerEnabled && !authRejected).

**Impacto / escenario:** `BOOT_COMPLETED`/`LOCKED_BOOT_COMPLETED`/
`MY_PACKAGE_REPLACED` son protegidos, pero `QUICKBOOT_POWERON` (legacy de
fabricante) no está en la lista AOSP de broadcasts protegidos. Como el receiver
está exportado, una app de terceros puede enviar un broadcast explícito con esa
acción y forzar `ensureRunning` (si está emparejado, habilitado y no rechazado):
reinicia FGS, wake lock, callback de red y WebSocket cuando el sistema lo mató.
Impacto limitado a batería/CPU/conexión (no salta parada manual ni auth
rechazado).

**Evidencia / reproducción:** manifiesto/código; revisor Android SEC-AND-07.

**Dirección recomendada (no aplicada):** `android:exported="false"` en
`BootReceiver` (los broadcasts del sistema siguen llegando a receivers no
exportados en la práctica; verificar OEM) o eliminar la acción
`QUICKBOOT_POWERON`/protegerla con permiso.

### SEC-22 — P3 — VERIFIED — Tokens de revelación de secretos (`API key`/código pairing) viajan en query `?reveal=rv_...`

**Ubicación:** `web/server.go:39-84` (`revealStore`, token `rv_`+96 bits,
single-use, 15 min, admin/kind/target bound), `web/handlers_apps.go:93-94,115,187-188`,
`web/handlers_devices.go:170-171,192,340-341` (`Location: /...?reveal=rv_...`),
`web/server.go:345-357` (requestLog no registra query).

**Impacto / escenario:** el token de un solo uso que desbloquea la API key o
el código de pairing se coloca en la URL de redirección; aunque `requestLog`
no loguea query, la URL puede quedar en historial del navegador, logs del
proxy/borde (Railway) o herramientas de terceros antes de consumirse. Mitiga:
96 bits, single-use, 15 min, requiere sesión del mismo adminID/kind/target, se
consume en el primer GET y un segundo GET no re-muestra el secreto (verificado
con sonda propia: `bodyHasKey=true` primera vez, `false` después). El impacto
residual es bajo pero es una práctica indeseable para material sensible.

**Evidencia / reproducción:** sonda `TestProbeRevealTokenInURLQuery`
(`evidence/probes-output.txt`): `finalURL=http://.../apps/1?reveal=rv_<...>`,
segundo GET no re-expone la key; binding/expiry/single-use verificados por
`goldfish-probes` y tests existentes.

**Dirección recomendada (no aplicada):** entregar secretos mediante
flash/post-redirect server-side sin token en URL (cookie/session flash de un
solo uso o POST a endpoint con token en header/body) o al menos redirigir a
URL limpia tras consumir; no loguear URLs con tokens en el borde.

### SEC-23 — P3 — VERIFIED — Cadena de suministro/CI/build: acciones por tag mutable, wrapper Gradle sin checksum, tags Docker flotantes, sin SCA/secret scanning, dependencias Android antiguas y `.dockerignore` incompleto

**Ubicación:** `.github/workflows/ci.yml:8-9,20-21,47-48,33-38,64-69`
(permisos read-only y sin `pull_request_target`/secretos — bien — pero
`actions/checkout@v4`, `setup-go@v5`, `setup-java@v5` por tag mutable; sin
`govulncheck`/`npm audit`/SCA/Dependabot/secret scan),
`android/gradle/wrapper/gradle-wrapper.properties:3-5` (sin
`distributionSha256Sum`), `Dockerfile:3,11` (`golang:1.26-alpine`,
`alpine:3.22` por tag flotante), `go.mod:5-20` (todas las deps directas
marcadas `// indirect`), `android/app/build.gradle.kts:65-75` (okhttp 4.12.0,
zxing-android-embedded 4.3.0, material 1.12.0, appcompat 1.7.0, core-ktx 1.15.0;
tests JVM solo `UrlToolsTest`/`WireTest`; lint no bloqueante),
`.dockerignore` excluye `.env*`, `.tmp`, `android`, etc. pero no `*.db*`,
`*.jks`, `*.keystore`, `*.log` ni `docs/` (contexto de build incluye docs/
imágenes; el stage final solo copia el binario, sin secretos actuales).

**Impacto / escenario:** riesgo de integridad de build/cadena de suministro:
tags de Actions/Docker re-apuntables y distribución Gradle sin checksum
permiten inyección si se compromete upstream; falta de escaneo permite
dependencias vulnerables/secretos sin gate (SEC-01 es ejemplo real); deps
Android mayores/antiguas sin SCA ni verificación de dependencias; `lint`
fail-open (SEC-10); pocos tests JVM en lógica sensible de pairing/storage.
`npm audit --omit=dev` reportó 0 vulnerabilidades y `go mod verify` pasó; no
se encontraron scripts de instalación sospechosos en package-lock.

**Evidencia / reproducción:** `evidence/govulncheck.txt`,
`evidence/npm-audit.json`, `evidence/go-modules.txt`; inspección de workflow,
Gradle wrapper, Dockerfile y `.dockerignore` (revisores data/android/probes).
No se ejecutó CI ni contenedor.

**Dirección recomendada (no aplicada):** fijar Actions por SHA, añadir
`distributionSha256Sum`, fijar imágenes base por digest/versión, añadir
govulncheck/npm audit/SCA/secret-scanning/Dependabot/secret scanning, `go mod
tidy`, dependency verification/lockfiles Android, ampliar `.dockerignore`
(`*.db*`, `*.jks`, `*.keystore`, `*.log`, `docs/`), hacer lint bloqueante y
añadir tests JVM/Robolectric de pairing/URL/JobStore/Prefs.

---

## Cobertura verificada limpia (resumen)

- **Admin auth/sessions:** bootstrap falla cerrado sin password o <8; bcrypt
  DefaultCost; login genérico; `loginLimiter.reserve` atómico (40 concurrentes
  → 8 admitidos) y XFF no evade; sesiones 256 bits con hash SHA-256 en DB, 7
  días, expiración/limpieza server-side; cookie `HttpOnly`, `SameSite=Lax`,
  `Secure` condicional (ver SEC-13), `Path=/`, sin Domain; logout CSRF y borra
  sesión; cambio de contraseña verifica actual, bcrypt y borra todas las
  sesiones; sin open redirect; sin CSRF en `/login` aceptable para single-admin
  sin registro.
- **CSRF:** las 18 rutas POST admin exigen CSRF (403 sin/mal token; header
  `X-CSRF-Token` o `_csrf` form; query/multipart-only rechazados; estado sin
  cambios); 14 rutas GET admin exigen sesión y HTMX recibe 401 +
  `HX-Redirect`; GET sin mutaciones salvo consumo one-time reveal; token 192
  bits comparado en tiempo constante.
- **Autorización/IDOR:** todas las rutas admin con `requireAdmin`; API scoped
  por `app_id`; app B no puede verify/status/idempotencia de A (404 y sin
  colisión); API key 256 bits hash SHA-256, rotación invalida la anterior;
  pairing/WS scoped por token hash y ownership de attempt en
  `routeWaiter`/`handleUnrouted`/`applyDelivery`.
- **XSS/CSP/headers:** `html/template` autoescape; pruebas stored/reflected
  (app/device/template/reference/logs/q/login/flash) escapadas; sin
  `template.HTML/JS/CSS`; único `template.URL` es el QR data URI generado;
  `app.js` sin eval/document.write/`innerHTML` de datos; CSP `script-src
  'self'`, sin scripts inline, `frame-ancestors 'none'`, `form-action 'self'`,
  nosniff/XFO/Referrer/Permissions/Cache no-store; sin open redirect; sin
  traversal estático (solo listado público SEC-15).
- **API OTP / abuso:** verify con HMAC en tiempo constante, lock atómico a
  max_attempts (5), single-use, expiración, `verifyMu`; 20 intentos
  concurrentes no superan 5 ni aciertan; body JSON 64 KB, DisallowUnknownFields
  y EOF estricto; phone E.164, purpose slug, reference ≤140, idempotency ≤128;
  plantillas GSM-7/160.
- **Worker gateway:** WS exige Bearer antes de upgrade (401/403 JSON; token
  revocado rechazado), `CheckOrigin=true` no es CSWSH porque no hay auth por
  cookie/query solo header; read limit 64 KB (cierre 1009), JSON malformado
  ignorado sin romper heartbeat, tipos desconocidos ignorados; eventos de otro
  dispositivo ignorados; pairing JSON 8 KB, unknown/trailing rechazado,
  single-use atómico bajo concurrencia, expiración, normalización y errores
  uniformes; `DisconnectDevice` en re-pair/revoke; body >8 KB rechazado rápido.
- **Criptografía primitives:** OTP `crypto/rand` con rejection sampling;
  HMAC-SHA256 con separación de dominio y binding a requestID; AES-256-GCM
  nonce aleatorio 12 bytes, AAD=requestID, longitud comprobada; compare
  constante; tokens API/device/session 32 bytes; CSRF 24 bytes; IDs 96 bits;
  bcrypt; pairing code sin sesgo de módulo (32 potencia de 2); no se encontró
  reuso de nonce ni clave/Token hardcodeado.
- **Secretos/logs:** ningún `.env`, keystore, `.db` ni API key/private key en
  árbol actual/historial (solo PII histórica SEC-03); `.env`, `.tmp`,
  keystore/properties ignorados y nunca rastreados; logs Go solo
  método/path/status/ms (sin query strings), sin headers/body/tokens/passwords/
  OTP; Android `WorkerLog` en memoria 120 líneas, sin token/cuerpo/código,
  teléfonos enmascarados a últimos 4; notificación genérica sin OTP.
- **Datos/retención lógica:** SQL parametrizado en todo el código (sin
  interpolación de valores; WHERE dinámicos con columnas/estados whitelisted);
  FK/WAL/busy_timeout; purge 90 días respeta pending/queued, cascade; borrado
  manual rechaza pending/queued; retención no deja filas SQL (aunque sí bytes
  físicos SEC-12); backups documentados con app detenida y WAL checkpoint al
  cerrar.
- **Android runtime/release:** manifest release `usesCleartextTraffic=false`,
  `allowBackup=false`, release no debuggable; debug separado
  `com.opencuotp.worker.debug` (cleartext solo debug); sin TrustManager/
  HostnameVerifier custom, TLS/hostname checking estándar OkHttp; headers
  Authorization solo; `SmsStatusReceiver` no exportado, PendingIntent explícito
  a componente no exportado con `FLAG_MUTABLE` solo donde SmsManager lo exige
  (API31+), request codes distintos, notificación `FLAG_IMMUTABLE`; permisos
  mínimos (sin READ_SMS/RECEIVE_SMS/ubicación/contactos/almacenamiento);
  `Prefs` migración CE→DP replica tipos y `commit` antes de borrar;
  `JobStore` SQL parametrizado y transiciones atómicas de envío único; APK
  release local firmado con certificado release (no debug), versión 1.0.4
  code 5, minSdk 26 targetSdk 36; sin componentes exported peligrosos salvo
  BootReceiver SEC-21; QR scanner sin exported peligroso; `go mod verify` OK;
  npm audit 0.
- **Revisión de drift/seguridad de docs:** ver `2027-01-01_DRIFT_REPORT.md`.

## Limitaciones

- **Producción:** no se inspeccionaron `.env`, Railway CLI, variables reales
  (`PUBLIC_URL`, `COOKIE_SECURE`, `ADMIN_PASSWORD`, `RETENTION_DAYS`), volumen
  ni DB; solo `GET /login` y `GET /healthz` de lectura. El bloqueo por proxy
  SEC-05 es verificado localmente y SUSPECTED en topología real; SEC-04 es
  aceptado por código pero se desconoce si producción usa el valor de ejemplo.
- **Android:** sin dispositivo/emulador ni prueba D2D/backup/QR física; los
  puntos Android son revisión de código/manifests/APK local estático y
  simulaciones; SEC-20 depende del OEM.
- **Historial Git:** no se consultó visibilidad pública de GitHub, forks ni
  cachés remotas; la presencia de PII en objetos locales está verificada.
- **Cadena de suministro:** no se ejecutó CI ni build Docker; `govulncheck`
  cubre Go, `npm audit` cubre npm; no se ejecutó SCA Android ni análisis de
  CVEs de Gradle offline.
- **EGM:** todos los revisores Goldfish trabajaron en copias temporales sin
  modificar el repositorio; no se aplicó ningún arreglo (fuera de alcance).
