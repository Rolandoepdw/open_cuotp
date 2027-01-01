# web — contrato (EGM)

HTTP API pública, endpoints del worker y dashboard server-rendered embebido
(`templates/*.html`, `static/`).

## Interface (rutas)

- Públicas: `GET /healthz`, `GET|POST /login`, `POST /api/worker/pair`,
  `GET /ws/worker` (Bearer), `POST /v1/otp/send`, `POST /v1/otp/verify`,
  `GET /v1/otp/requests/{id}` (X-API-Key).
- Admin (cookie `ocu_session`, POST con CSRF `_csrf` o `X-CSRF-Token`): `/`, `/partials/overview`,
  `/apps`, `/apps/{id}`, `/apps/{id}/rotate-key`, `/apps/{id}/delete`,
  `/apps/{id}/templates`, `/templates/{id}`, `/templates/{id}/delete`, `/devices`,
  `/partials/devices`, `/devices/{id}`, `/partials/devices/{id}`,
  `/partials/devices/{id}/sims`,
  `/devices/{id}/pairing-code|pause|resume|revoke`, `/sims/{id}`, `/logs`, `/logs/{id}`,
  `/metrics`, `/metrics/export.csv`, `/settings`, `/settings/password`, `POST /logout`.
- `New(cfg, st, svc, pm, secret)` parsea plantillas embebidas; `Handler()` envuelve con
  recuperación de pánicos, cabeceras de seguridad (CSP, X-Frame-Options, nosniff, HSTS
  en HTTPS) y log. `/static/` sirve solo archivos (sin listado de directorios).
- Público: `/login`, `/api/worker/pair`, API (`X-API-Key`) y WS (`Bearer`) tienen límites
  de tasa por IP real y globales; los fallos de autenticación se cortan antes de tocar
  SQLite cuando se supera el cupo. `TRUSTED_PROXY_HOPS=N` (Railway = 1) resuelve la IP
  real desde el extremo derecho de `X-Forwarded-For`; con 0 (default) se ignora XFF.

## Invariants

- API pública: `apiAuth` exige `X-API-Key` válida y app activa (401/403 JSON); los
  errores de servicio se serializan con `error`, `message` y extras.
- `send`: 200 si `sent`, 202 si `pending`; `verify`: 200 si verificado; status JSON.
- Formularios admin: `requireAdmin` valida sesión; `requireCSRF` compara token en tiempo
  constante (403 si falla) y limita formularios a 1 MiB. El login limita a 8 fallos/10 min
  por IP real, comprueba el limitador antes de leer el cuerpo y limita el cuerpo a 8 KiB
  (413 si excede); el cambio de contraseña comparte el mismo límite de 8 fallos/10 min.
  Si falta la sesión en una petición HTMX (`HX-Request: true`) se responde `401` +
  `HX-Redirect: /login` (no se inyecta el HTML de login en el parcial); sin HTMX se
  mantiene `303 /login`.
- Los POST que crean apps/teléfonos o rotan/generan secretos usan PRG (303): el secreto
  (API key o código de emparejamiento) vive en un `revealStore` de un solo uso (15 min)
  y viaja en una cookie `HttpOnly` de un solo uso (nunca en la URL); se muestra una única
  vez en el GET de destino y recargar el GET no vuelve a exponerlo. Los avisos flash usan
  tokens opacos de un solo uso en servidor, por lo que `?ok=`/`?err=` arbitrarios se
  ignoran (sin spoofing de toasts).
- Formularios de dinero (Ajustes, presupuesto de app, overrides de SIM) renderizan el
  valor con hasta 4 decimales (`TF.MoneyInput`) y conservan la precisión al reenviar;
  los textos de visualización siguen a 2 decimales.
- El pairing exige código vigente de un solo uso, rota el token, activa el dispositivo y
  cierra el socket anterior. El hash del código es HMAC-SHA256 con la clave maestra
  (`OTP_SECRET`), no SHA-256 desnudo; los hashes vencidos se limpian. La respuesta incluye
  `ws_url` derivada de `PUBLIC_URL` y el worker valida que coincida en esquema/host/puerto.
- Cookie de sesión: `HttpOnly`, `SameSite=Lax`, `Secure` por defecto (solo se desactiva con
  `PUBLIC_URL=http://...` o `COOKIE_SECURE=false` explícitos) y HSTS en HTTPS.
- SQLite: `secure_delete=ON`, checkpoint/truncado de WAL tras borrado/purga, directorio
  0700 y archivo 0600; los hashes OTP y múltiplos de pairing terminales se limpian.
- El QR de emparejamiento contiene `{"v":1,"url":...,"code":...}` y el código en claro
  solo se muestra una vez tras el POST que lo genera.
- Las páginas de teléfono muestran número de SIM completo (admin) y lista/dashboard lo
  enmascaran; nunca se muestran API keys completas tras crearlas/rotarlas.
- Parciales HTMX: `#overview-live`, `#devices-live`, `#device-live` y `#sims-live`
  refrescan cada 5 s e incluyen OOB (`chrome_oob`) para reloj, pill «En vivo» y contador
  del sidebar. El parcial de SIMs se pausa si el formulario tiene foco o cambios sin
  guardar (`canRefreshSims`). `#live-dot` es el indicador de petición HTMX.
- Logs: fechas invertidas se intercambian también en los inputs/URL y avisan con
  `inline_notice` (no como error); página fuera de rango se ajusta a la última; `app`
  inexistente devuelve el 404 estilizado; avisos no fatales usan `Notice`.
- Las métricas usan el embudo: solicitudes/verificadas por `otp_requests.created_at`;
  enviados/entregados/fallos de entrega/gasto por `sms_jobs.sent_at`; fallos de despacho
  por `created_at`; rango máximo 92 días calendario (con `DayBoundsForDate` para DST y
  sin desfase de etiquetas); tasa de verificación = `verificados / enviados`; desglose
  por app, SIM y teléfono (`MetricsByDevice`). `app` inexistente devuelve 404 (también
  en CSV) en lugar de datos vacíos.
- La CSP solo permite scripts propios (`htmx.min.js`, `app.js`); no hay JS inline.
- Los IDs/recursos inexistentes en rutas admin devuelven la página 404 estilizada
  (`s.notFound`), no el `404 page not found` de texto plano.

## Side Effects

Todas las mutaciones de admin, API y pairing persisten en SQLite; los envíos encolan
despachos en el pool. Pruebas E2E: `web/web_test.go` (httptest + worker WebSocket real).
