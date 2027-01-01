# Changelog

Todas las fechas son UTC. El proyecto sigue versionado semántico para el backend
y el worker Android; el contrato HTTP/WebSocket se versiona por compatibilidad.

## [1.0.6] - 2027-01-01

### Android

- `compileSdk` actualizado a 37 manteniendo `minSdk 26` y `targetSdk 36` para
  conservar compatibilidad con teléfonos antiguos (verificado en Redmi 8 / Android 10).
- Sin cambios de dependencias de ejecución respecto a 1.0.5.

## [1.0.5] - 2027-01-01

### Security

- Backend/Web: `OTP_SECRET` externo obligatorio en HTTPS (borra el secreto legado
  de SQLite), hashes de pairing con HMAC, `secure_delete` + checkpoint WAL,
  límites de cuerpo/rate limits por IP real y globales en login/pairing/API/WS,
  cookie `Secure` fail-closed, HSTS, sin listado en `/static/`, flash y reveal
  server-side (cookie `HttpOnly`), contraseña ≥12/≤72 bytes sin placeholders,
  throttle en cambio de contraseña, contenedor no-root y permisos 0700/0600.
- Android: token ligado al origen del servidor (`ws_url` validado), cambio de
  servidor requiere re-emparejar, confirmación explícita al escanear QR,
  limpieza de payloads/DB local y retención acotada, `dataExtractionRules`,
  `BootReceiver` no exportado, sin fallback a firma debug y lint bloqueante.
- CI/cadena de suministro: Go 1.26.12, imágenes Docker por digest, `govulncheck`,
  `npm audit`, `docker build`, escaneo de higiene, verificación de firma release,
  Actions por SHA, checksum del wrapper Gradle y Dependabot agrupado.

## [1.0.4] - 2027-01-01

- Icono adaptativo sin borde blanco en el launcher.
- `UrlTools` rechaza esquemas desconocidos; tests JVM de `UrlTools`/`Wire`.

## [1.0.3] - 2026-12-31

- Correcciones de la auditoría funcional 2026-12-31: watchdog de handshake,
  persistencia de `authRejected`, replay de los 500 terminales más recientes,
  reservas de intentos persistentes, expiración/reconciliación, PRG de secretos,
  métricas y plantillas, precisión de dinero y DST.

## [1.0.2] - 2026-12-31

- Soporte de edge-to-edge/IME en Android 15+ y safe area del dashboard móvil.

## [1.0.1] - 2026-12-30

- Arranque directo (`directBootAware`), almacenamiento protegido por dispositivo,
  autostart MIUI/HyperOS, reconciliación de entregas tardías y migración de
  emparejamiento.

## [1.0.0] - 2026-12-29

- Versión inicial: backend Go/SQLite, dashboard HTMX, API OTP con idempotencia,
  pool de workers Android dual-SIM por WebSocket y despliegue Railway.
