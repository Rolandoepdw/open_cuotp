# 2027-01-01 — Drift Report (seguridad) — OpenCuOTP

## docs/design/opencuotp-v1.md

- **Cifrado del OTP en reposo (`:140-142`):** el diseño describe el código como
  HMAC + cifrado AES-GCM mientras está pendiente con un secreto «per-install»;
  la implementación guarda ese secreto maestro en la misma SQLite
  (`app_secrets`) que `code_ciphertext`/`code_hash`, por lo que una copia de la
  DB descifra OTPs pendientes y reproduce hashes (SEC-02). El cifrado solo
  protege columnas aisladas, no el conjunto DB/backup como sugiere el diseño.
- **Retención (`:174`):** «Terminal OTP history is purged after
  `RETENTION_DAYS`» describe un borrado lógico SQL; con `secure_delete=0` y WAL
  los bytes de PII/OTP borrados permanecen en WAL/páginas libres del archivo
  (SEC-12).
- **WSS en release (`:200`):** «Release build points to WSS» no se cumple como
  validación de aplicación para el `ws_url` devuelto por el servidor de pairing
  (se acepta literalmente sin comprobar esquema/host/puerto y se puede cambiar
  la URL conservando el token; el bloqueo de cleartext depende del manifiesto y
  OkHttp) (SEC-09).

## README.md

- **Firma release (`:224,228-229`):** «`assembleRelease` # firmado con
  `android/keystore.properties` si existe» / «La firma release usa ...» omite
  que si el keystore no existe el build **no falla**, sino que firma el release
  con la clave debug (incluido el checkout limpio de CI) (SEC-10).
- **Retención (`:130-131`):** «La retención por defecto purga solicitudes
  terminales ...» describe el `DELETE` lógico; no advierte que los bytes pueden
  quedar en WAL/páginas libres de SQLite (SEC-12).
- **Backups (`:263-265`):** la instrucción de copiar `/data/opencuotp.db` con la
  app detenida produce un backup completo en texto plano que incluye
  `otp_secret`, hashes, PII y sesiones; no documenta cifrado, permisos
  restrictivos ni restauración segura (SEC-02, SEC-14).
- **Variables de seguridad de producción (`:254-255`):** la documentación exige
  `PUBLIC_URL=https://...` y `COOKIE_SECURE=true`, pero `.railway/railway.ts`
  declara `variables: { managed: false }` y no las verifica; un entorno
  recreado puede omitirlas y activar el default fail-open de `CookieSecure`
  (SEC-13).

## web/README.md

- **Rate limit de login (`:26-29`):** «El login limita a 8 fallos/10 min por IP»
  no coincide con el comportamiento real detrás del proxy de Railway: la
  implementación usa solo la IP de peer TCP (`RemoteAddr`), por lo que todos los
  clientes comparten cubeta y un anónimo puede bloquear el login del admin
  (SEC-05).

## android/README.md

- **WSS/cleartext (`:4`):** «APK debug permiten `ws://`; release exige `wss://`»
  no se aplica al `ws_url` que devuelve el endpoint de pairing: la app lo guarda
  sin validar origen/esquema y «Guardar URL» reutiliza el token con un host
  nuevo (el release bloquea cleartext por manifiesto/OkHttp, pero no valida
  origen) (SEC-09).
- **Almacenamiento local (`:27-32,48-50`):** describe `Prefs`/`JobStore` en
  almacenamiento protegido por dispositivo, pero no documenta que el token y
  los cuerpos OTP/teléfonos se guardan en claro, que filas `committed`/
  `sending` ambiguas nunca se podan ni que la DB CE antigua se abandona sin
  limpiar (SEC-17).

## docs/audits/2026-12-31/JUDGE-RESOLUTION.md

- **«Limpieza pública» (`:129-134`):** afirma que `.tmp/pool.test.exe`
  (artefacto de 18 MB con números reales) fue eliminado del índice de Git y que
  los números personales de `docs/egm/audit-brief.md`/`checklist.md` se
  sustituyeron por ficticios; eso es cierto en el árbol/HEAD actual, pero los
  blobs antiguos siguen recuperables en el historial (`948f20d`, `fc36fc7`,
  `7f7b2d3`) (SEC-03).

## docs/egm/audit-brief.md

- **Backup Android (`:202`):** «Backup Android desactivado (`allowBackup=false`)»
  se presenta como control suficiente; en Android 12+ el manifiesto no incluye
  `dataExtractionRules`, por lo que algunos OEM pueden permitir transferencia
  D2D del token/DB aun con `allowBackup=false` (SEC-20).
- **Rate limit de login (`:251-252`):** da por resuelto el limitador atómico
  «sin confiar en X-Forwarded-For»; el arreglo evita spoofing XFF, pero al usar
  la IP de peer TCP queda el bloqueo anónimo por proxy compartido (SEC-05) y el
  parseo de hasta 10 MB antes del limitador (SEC-06).
