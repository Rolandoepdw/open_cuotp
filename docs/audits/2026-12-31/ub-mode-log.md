# ub-mode — Registro de acciones de la auditoría (2026-12-31)

> **BLUF:** Auditoría de solo lectura sobre el commit `a38a039` de OpenCuOTP. Se
> ejecutaron pruebas base y sondas adversariales en copias temporales; el código de
> la aplicación no se modificó y no se hizo ningún commit. Los hallazgos se
> documentan en `docs/audits/2026-12-31/`.

## Alcance y reglas aplicadas

- **Enfoque:** lógica de negocio, funcionamiento, casos extremos, estados,
  concurrencia, fechas/zonas horarias, costos, cuotas, métricas, UI/UX funcional y
  fiabilidad del worker Android.
- **Fuera de alcance:** seguridad (autenticación/autorización, sesiones como
  propiedad de seguridad, CSRF/XSS, cabeceras, secretos, cadena de suministro);
  queda para revisiones dedicadas.
- **Restricciones respetadas:** sin commits, sin cambios en código fuente, sin
  tocar producción (solo `GET /healthz`), sin SMS reales, sin modificar
  dispositivos ni bases de datos de producción.

## Secuencia de trabajo (qué hice y por qué)

1. **Carga de skills y contexto.** Cargué `ub-mode` y `skill-router`; leí
   `docs/egm/audit-brief.md`, `docs/egm/checklist.md`,
   `docs/egm/review-goldfish.md`, `docs/design/opencuotp-v1.md` y `README.md`.
   *Motivo:* el brief de auditoría fija el estado real, las prohibiciones y el
   entregable esperado; ub-mode exige verificar antes de afirmar y mantener un
   registro de acciones.
2. **Línea base del repositorio.** Confirmé `HEAD = a38a039` y árbol limpio
   (`git status --short` vacío salvo la carpeta nueva de auditoría). Ejecuté
   `go test -count=1 ./...` y `go vet ./...`: todos los paquetes `ok` y vet
   limpio. *Motivo:* separar defectos existentes de fallos del entorno y dejar
   evidencia reproducible.
3. **Revisión Goldfish con contexto fresco (EGM).** Lancé cuatro subagentes
   Goldfish independientes, en paralelo y con contexto cero, cada uno con un
   dominio y las instrucciones de solo lectura/copias temporales:
   - núcleo OTP/servicio/store/reglas de negocio y límites;
   - pool/protocolo WebSocket/failover/API pública;
   - dashboard web/plantillas/JS/métricas/CSV/UX;
   - worker Android Kotlin y compatibilidad con el protocolo.
   *Motivo:* EGM exige revisores adversariales en ventanas de contexto aisladas;
   ub-mode recomienda delegar el volumen para proteger el contexto principal.
   Los informes completos de cada revisor quedan en `evidence/reviews/`.
4. **Revisión independiente del Elefante.** Leí directamente el código Go y
   Kotlin, las migraciones, plantillas y READMEs para verificar/contradecir los
   hallazgos de los revisores y detectar cruces entre dominios (por ejemplo,
   selección/expiración en pool contra invariantes de store y del README).
5. **Sondas empíricas (TDD de auditoría).** Copié el repositorio a
   `C:\Users\Rolando\AppData\Local\Temp\opencode\audit-main` (fuera del repo) y
   escribí pruebas de sonda para reproducir los casos sospechosos:
   - redondeo silencioso de dinero en formularios (settings/app/SIM);
   - plantilla que se invalida al subir dígitos/TTL;
   - 503 que consumen cooldown/cuota diaria de destinatario;
   - Idempotency-Key atascada tras 503;
   - VerifyRate incluyendo solicitudes fallidas de despacho;
   - `ExpireStale` con intento committed/started y SENT tardío;
   - reserva de SIM liberada tras resultado ambiguo y sobrepaso de `daily_limit`;
   - `job_failed` post-commit provoca failover a otra SIM;
   - DST de La Habana (DayBounds y etiqueta de métricas);
   - filtros de logs con fechas invertidas y tope de 92 días con DST.
   Ejecuté las sondas con `go test -count=1 -run TestProbe -v` en la copia;
   la salida está en `evidence/probes-output.txt` y
   `evidence/probe-dst-metrics.txt`. Las pruebas y los repositorios temporales no
   forman parte del código de la app; las fuentes de las sondas se conservan como
   `.txt` en `evidence/probes/` para que `go test ./...` del repo siga limpio.
6. **Comprobación de producción (solo lectura).** `GET /healthz` devolvió HTTP 200
   con `{"online_devices":2,"status":"ok",...}` el 2026-12-31. No se autenticó
   contra el panel ni se modificó nada en producción. *Motivo:* confirmar
   disponibilidad actual sin violar las prohibiciones del brief.
7. **Síntesis y documentación EGM.** Consolidé duplicados entre revisores y
   sondas, asigné IDs `AUD-xx` y severidades P0–P3, y redacté:
   - `audit-report.md` (entregable del brief de auditoría),
   - `goldfish_review_report.md` (formato anotado de `egm-resolve`),
   - `2026-12-31_DRIFT_REPORT.md` (formato de `egm-drift-report`),
   - este registro ub-mode.
8. **Verificación de higiene final.** Comprobé que no hay cambios en código
   fuente, que `go test -count=1 ./...` y `go vet ./...` siguen en verde y que no
   se creó ningún commit.

## Comandos de verificación ejecutados

| Comando | Resultado | Evidencia |
|---|---|---|
| `git rev-parse HEAD` | `a38a039cb5fd57c10d286acb1dcdc6eb702f3f6f` | `evidence/context.txt` |
| `git status --porcelain` | Solo `?? docs/audits/` (carpeta nueva de auditoría) | `evidence/context.txt` |
| `go vet ./...` | exit 0, sin salida | `evidence/go-vet.txt` |
| `go test -count=1 ./...` | exit 0; `otp`, `pool`, `service`, `store`, `web` → `ok` | `evidence/go-test-baseline.txt` |
| `go test -count=1 -run TestProbe -v ./internal/service ./internal/store ./internal/pool ./web` (copia temporal) | exit 0; sondas reproducen los comportamientos | `evidence/probes-output.txt` |
| `go test -count=1 -run TestProbe -v ./web` (copia temporal `goldfish-web`) | exit 0; sondas web | `evidence/goldfish-web-probes.log` |
| `go test -count=1 -run TestProbe -v ./internal/pool ./internal/service ./web` (copia temporal `goldfish-pool`) | exit 0; sondas pool/servicio/web | `evidence/goldfish-pool-probes.log` |
| `java ... WsHandshakeHangTest` / `WssHandshakeHangTest` con OkHttp 4.12.0 (copia temporal `goldfish-android`) | handshake colgado >26 s sin `onOpen`/`onFailure` | `evidence/reviews/goldfish-android.md`, `evidence/probes/WsHandshakeHangTest.java` |
| `python sim_jobstore.py` (simulación JobStore/Wire) | exit 0; reproduce F3/F5 | `evidence/goldfish-android-jobstore-sim.log` |
| `GET /healthz` (producción, solo lectura) | HTTP 200, `online_devices: 2` | `evidence/context.txt` |
| Sonda DST de métricas (copia temporal) | Falla la expectativa correcta: `RangeLabel="07 mar → 07 mar"` para 2026-03-08 | `evidence/probe-dst-metrics.txt` |

## Regla de cierre ub-mode

- **First Make it Work / Make it Right:** no aplica implementación porque el
  encargo es exclusivamente de auditoría; se aplicó la disciplina de reproducir
  con tests antes de documentar como verificado.
- **Cada afirmación con evidencia:** los hallazgos marcados VERIFIED tienen
  sonda, prueba, salida de comando o referencia exacta archivo:línea.
- **Sin arreglos:** no se tocó código fuente ni documentación existente; las
  direcciones recomendadas son parte del informe EGM, no cambios aplicados.
- **Trabajo sin commits:** no se ejecutó `git commit`, `git push` ni operaciones
  de Railway/Gradle/ADB con mutaciones.
