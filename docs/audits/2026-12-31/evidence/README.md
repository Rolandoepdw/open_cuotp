# Evidencia de la auditoría — 2026-12-31

Esta carpeta guarda la evidencia bruta de la auditoría de OpenCuOTP. Nada de
esto modifica el código de la aplicación; las copias de pruebas se ejecutaron
en directorios temporales fuera del repositorio

## Archivos

- `context.txt` — commit auditado (`a38a039...`), estado de Git antes de cerrar
  la auditoría, últimos commits y salida de `GET /healthz` de producción
  (solo lectura; `online_devices: 2`).
- `go-test-baseline.txt` — `go test -count=1 ./...` en el repo (exit 0).
- `go-vet.txt` — `go vet ./...` en el repo (exit 0, sin salida).
- `probes-output.txt` — ejecución de las sondas propias de la auditoría en la
  copia temporal `audit-main` (servicio, store, pool, web). Todas las sondas
  pasan porque reproducen el comportamiento defectuoso.
- `probe-dst-metrics.txt` — sonda DST que falla la expectativa correcta:
  `/metrics?from=2026-03-08&to=2026-03-08` muestra `07 mar → 07 mar`.
- `goldfish-core-probes.log`, `goldfish-web-probes.log`,
  `goldfish-pool-probes.log`, `goldfish-android-jobstore-sim.log` — salidas de
  las sondas/simulaciones de los revisores Goldfish.
- `static-checks.txt` — búsquedas estáticas (p. ej. ausencia de `DELETE FROM`
  para `otp_requests`/`sms_jobs`/`sms_attempts`).
- `probes/*.go.txt` — fuentes de las sondas Go conservadas como `.txt` para que
  `go test ./...` del repositorio no las tome como paquetes Go. Para
  reproducirlas, copiarlas a la copia temporal del paquete correspondiente con
  extensión `.go`. Las sondas de `goldfish-pool` requieren en su copia temporal
  el hook de instrumentación descrito en `reviews/goldfish-pool.md`.
- `probes/WsHandshakeHangTest.java`, `WssHandshakeHangTest.java`,
  `WsRejectTest.java`, `probes/sim_jobstore.py` — arneses Java/Python usados
  por el revisor Android (OkHttp 4.12.0 y simulación SQLite de `JobStore`).
- `reviews/goldfish-core.md`, `reviews/goldfish-pool.md`,
  `reviews/goldfish-web.md`, `reviews/goldfish-android.md` — informes completos
  de los revisores Goldfish de contexto fresco (EGM).

## Notas

- Las pruebas usan bases SQLite temporales, números ficticios `+535555xxxx` y
  claves generadas dentro de los tests; no contienen secretos de producción ni
  datos reales de dispositivos.
- Los revisores no modificaron el repositorio; trabajaron sobre copias en
  `C:\Users\Rolando\AppData\Local\Temp\opencode\goldfish-*`.
