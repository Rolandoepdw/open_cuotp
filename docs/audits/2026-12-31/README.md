# Auditoría OpenCuOTP — 2026-12-31

> **BLUF:** Auditoría de solo lectura del commit `a38a039` (worker v1.0.2) usando
> `ub-mode` y EGM (revisores Goldfish de contexto fresco + informe anotado +
> drift report). Resultado: **0 P0, 2 P1, 12 P2 y 19 P3**; la suite existente y
> `go vet` pasan, pero hay defectos reales en precisión de tarifas, handshake
> WebSocket del worker, expiración/estado de jobs, reservas de SIM, contadores
> de destinatario, plantillas y UX del dashboard. **No se aplicó ningún arreglo
> ni se hizo ningún commit.**

- **Fecha de auditoría:** 2026-12-31.
- **Commit auditado:** `a38a039cb5fd57c10d286acb1dcdc6eb702f3f6f` (base de código
  `77c6e79` + commits de documentación/UI).
- **Alcance:** lógica de negocio, funcionamiento, casos extremos, estados,
  concurrencia, fechas/zonas horarias, costos/cuotas, métricas, UI/UX funcional
  y fiabilidad del worker Android.
- **Fuera de alcance:** seguridad (authn/authz, sesiones/cookies, CSRF/XSS,
  cabeceras, secretos, cadena de suministro); queda para revisiones dedicadas.
- **Restricciones respetadas:** sin commits, sin editar código fuente, sin tocar
  producción (solo `GET /healthz`), sin SMS reales ni cambios en teléfonos.

## Documentos de esta auditoría

| Archivo | Contenido |
|---|---|
| [`audit-report.md`](audit-report.md) | Entregable completo: 33 hallazgos con ID, severidad, VERIFIED/SUSPECTED, archivo:línea, impacto, reproducción/evidencia y dirección recomendada. |
| [`goldfish_review_report.md`](goldfish_review_report.md) | Informe Goldfish anotado en formato EGM (`Prioritized Findings & AI Suggestions`, categorías `PROPOSE FIX`/`ESCALATE`, issue por issue). |
| [`2026-12-31_DRIFT_REPORT.md`](2026-12-31_DRIFT_REPORT.md) | Drift documental EGM: diseño/READMEs vs código. |
| [`ub-mode-log.md`](ub-mode-log.md) | Registro ub-mode de acciones, motivos, comandos y verificación de higiene. |
| [`evidence/README.md`](evidence/README.md) | Índice de evidencia bruta (salidas de tests, sondas, informes de revisores). |
| [`evidence/reviews/`](evidence/reviews/) | Informes completos de los 4 revisores Goldfish (contexto fresco). |

## Resumen de hallazgos

| Severidad | Cantidad | IDs |
|---|---|---|
| P0 bloqueante | 0 | — |
| P1 grave | 2 | AUD-01, AUD-29 |
| P2 moderado | 12 | AUD-02 … AUD-12, AUD-17 |
| P3 menor | 19 | AUD-13 … AUD-16, AUD-18 … AUD-28, AUD-30 … AUD-33 |
| **Total** | **33** | |

### Top 6 riesgos

1. **AUD-29 (P1) — Handshake WebSocket sin timeout** (`WorkerService.kt`): un
   stall TCP/TLS deja `connecting=true` para siempre; ni cambio de red ni abrir
   la app recuperan. Reproducido con OkHttp 4.12.0 (`WsHandshakeHangTest`).
2. **AUD-01 (P1) — Dinero truncado a 2 decimales en formularios**: guardar
   Ajustes/App/SIM convierte silenciosamente `5.5556` en `5.56` (costo 11.11 →
   11.12 CUP/SMS en producción).
3. **AUD-02 (P2) — Reserva de SIM liberada tras resultado ambiguo**: el
   siguiente envío puede reutilizar la SIM y superar `daily_limit` y
   `max_inflight` (verificado: 2 SMS con límite 1).
4. **AUD-03 (P2) — `ExpireStale` falla jobs `committed`/`started`/verificados**:
   se descartan SENT/DELIVERED tardíos, se pierde costo y la API puede responder
   200 `sent` con job/OTP `failed`.
5. **AUD-04/AUD-05 (P2) — Fallos de despacho envenenan límites e idempotencia**:
   los 503 consumen cooldown/cuota diaria del destinatario y dejan la
   `Idempotency-Key` atascada sin indicar usar una nueva.
6. **AUD-07/AUD-08/AUD-09/AUD-10 (P2) — Plantillas y protocolo**: templates que
   rompen todos los envíos tras cambiar TTL/dígitos, carrera de eventos
   `routeWaiter`, `sweepStaleSending` que falla OTPs posiblemente entregados, y
   failover post-commit contradiciendo la invariante documentada.

## Metodología (ub-mode + EGM)

1. **Carga de skills/contexto:** `ub-mode`, `skill-router`, brief de auditoría,
   checklist, design doc y READMEs.
2. **Cuatro revisores Goldfish independientes** (contexto fresco, solo lectura
   sobre copias temporales): core OTP/servicio/store, pool/protocolo/API,
   web/dashboard y worker Android.
3. **Revisión del Elefante** y sondas empíricas propias en copia temporal
   (`C:\Users\Rolando\AppData\Local\Temp\opencode\audit-main`) para verificar
   cada sospecha antes de marcarla VERIFIED.
4. **Verificación base:** `go test -count=1 ./...` (todos `ok`),
   `go vet ./...` (limpio), `GET /healthz` de producción HTTP 200 con
   `online_devices: 2` (solo lectura). Evidencia en `evidence/`.
5. **Higiene:** solo se creó esta carpeta; el código fuente no cambió; no se
   ejecutaron commits ni mutaciones de producción/dispositivos.

## Limitaciones

- Las conclusiones Android dependen de revisión estática, trazas de código y
  simulaciones JVM/SQLite (no se usó dispositivo/emulador ni SMS reales); los
  puntos no reproducidos directamente se marcan SUSPECTED.
- Las métricas de producción citadas (5 solicitudes/3 verificadas, etc.) vienen
  de `docs/egm/audit-brief.md`; no se autenticó el panel de producción.
- No se auditó seguridad por instrucción expresa.
