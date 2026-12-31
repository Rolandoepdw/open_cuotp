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
  `/devices/{id}/pairing-code|pause|resume|revoke`, `/sims/{id}`, `/logs`, `/logs/{id}`,
  `/metrics`, `/metrics/export.csv`, `/settings`, `/settings/password`, `POST /logout`.
- `New(cfg, st, svc, pm, secret)` parsea plantillas embebidas; `Handler()` envuelve con
  recuperación de pánicos, cabeceras de seguridad (CSP, X-Frame-Options, nosniff) y log.

## Invariants

- API pública: `apiAuth` exige `X-API-Key` válida y app activa (401/403 JSON); los
  errores de servicio se serializan con `error`, `message` y extras.
- `send`: 200 si `sent`, 202 si `pending`; `verify`: 200 si verificado; status JSON.
- Formularios admin: `requireAdmin` valida sesión; `requireCSRF` compara token en tiempo
  constante (403 si falla). El login limita a 8 fallos/10 min por IP.
- El pairing exige código vigente de un solo uso, rota el token, activa el dispositivo y
  cierra el socket anterior. La respuesta incluye `ws_url` derivada de `PUBLIC_URL`.
- El QR de emparejamiento contiene `{"v":1,"url":...,"code":...}` y el código en claro
  solo se muestra en la respuesta que lo genera; recargar la página no lo expone.
- Las páginas de teléfono muestran número de SIM completo (admin) y lista/dashboard lo
  enmascaran; nunca se muestran API keys completas tras crearlas/rotarlas.
- Las métricas usan el embudo: solicitudes/verificadas por `otp_requests.created_at`;
  enviados/entregados/fallos de entrega/gasto por `sms_jobs.sent_at`; fallos de despacho
  por `created_at`; rango máximo 92 días.
- La CSP solo permite scripts propios (`htmx.min.js`, `app.js`); no hay JS inline.

## Side Effects

Todas las mutaciones de admin, API y pairing persisten en SQLite; los envíos encolan
despachos en el pool. Pruebas E2E: `web/web_test.go` (httptest + worker WebSocket real).
