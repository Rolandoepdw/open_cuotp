# ub-mode — Registro de acciones de la auditoría de seguridad (2027-01-01)

> **BLUF:** Auditoría de seguridad de solo lectura sobre el commit `476c5df`
> (worker v1.0.4; incluye los arreglos posteriores a la auditoría funcional del
> 2026-12-31). Se usaron las skills `ub-mode` y EGM (4 revisores Goldfish de
> contexto fresco + Elefante + informe anotado + drift). **23 hallazgos: 1 P1,
> 9 P2, 13 P3; 0 P0.** No se modificó código ni se creó ningún commit.

## Alcance y reglas

- **Enfoque:** seguridad de la aplicación completa: authn/authz admin, sesiones
  y cookies, CSRF, rate limiting/lockout, pairing y WebSocket del worker, API
  pública/IDOR, criptografía y secretos, datos en reposo/PII/retención,
  cabeceras/CSP/XSS, DoS/validación, Android (manifest, almacenamiento local,
  TLS/cleartext, QR/pairing, firma/build), configuración/despliegue, cadena de
  suministro, dependencias e historial Git.
- **Fuera de alcance:** lógica funcional/de negocio ya auditada el 2026-12-31.
- **Restricciones respetadas:** sin commits, sin cambios en el repo, sin leer
  `.env`, `.tmp/railway-info.json` ni keystores, sin tocar producción (solo
  `GET /login` y `GET /healthz` de lectura) ni dispositivos, sin SMS reales.

## Secuencia de trabajo (qué hice y por qué)

1. **Contexto y estado real.** Leí `README.md`, `docs/design/opencuotp-v1.md`,
   `docs/egm/audit-brief.md`, `web/README.md`, `android/README.md`, `Dockerfile`,
   `.gitignore`, `.dockerignore`, `.env.example`, workflow CI, Gradle/build,
   `go.mod`, `.railway/railway.ts`. Detecté que el repo avanzó desde la
   auditoría anterior (`a38a039` → `476c5df`: arreglos funcionales, retención,
   PRG, CI, Android v1.0.4, redacción de docs), así que la auditoría de
   seguridad se hizo contra el árbol actual.
2. **Línea base.** `go test -count=1 ./...` → todos los paquetes `ok` (con el
   aviso conocido de Windows/Defender `unlinkat` tras los `ok`);
   `go vet ./...` → exit 0; `npm audit --omit=dev` → 0 vulnerabilidades;
   `go mod verify` (vía revisor data) → módulos verificados.
3. **Revisores Goldfish (EGM, contexto fresco).** Lancé 4 subagentes
   independientes con instrucciones de solo lectura/copias temporales y sin
   imprimir secretos:
   - `goldfish-web`: backend/auth/API/WS;
   - `goldfish-data`: cripto/secretos/datos/infra/cadena de suministro/historial;
   - `goldfish-android`: worker Kotlin/APK/manifiesto/almacenamiento;
   - `goldfish-probes`: sondas adversariales empíricas web/API/WS.
   Sus informes completos están en `evidence/reviews/`.
4. **Revisión del Elefante y sondas propias.** Copié el repo a
   `C:\Users\Rolando\AppData\Local\Temp\opencode\sec-main` y escribí sondas
   para: cabeceras/HSTS de `/login` y `/healthz`, cuerpo de ~2 MB en `/login`,
   token `reveal` en URL de redirección, y aceptación de la contraseña de
   ejemplo `.env.example` en bootstrap/login. También ejecuté `govulncheck`
   sobre el repo y un escaneo seguro del historial Git (solo conteos, sin
   valores) para confirmar la PII histórica.
5. **Verificación de producción (solo lectura).** `GET /login` y
   `GET /healthz` a la URL documentada: 200; cabeceras de seguridad presentes
   salvo `Strict-Transport-Security`; `online_devices: 2`. No se autenticó ni se
   envió ningún dato/mutación.
6. **Síntesis EGM.** Consolidé duplicados entre revisores y sondas, asigné IDs
   `SEC-01..SEC-23` y severidades P0–P3, y redacté:
   - `security-audit-report.md` (entregable detallado),
   - `goldfish_review_report.md` (formato anotado EGM),
   - `2027-01-01_DRIFT_REPORT.md` (drift documental de seguridad),
   - este registro.
7. **Higiene final.** Verifiqué que solo existe la carpeta nueva
   `docs/audits/2027-01-01/` como cambio en Git, que no hay archivos `.go`
   dentro de la evidencia (se guardaron como `.txt`), que no hay tokens/claves
   completas en la evidencia y que `go test ./...`/`go vet ./...` siguen en
   verde.

## Comandos y evidencia

| Comprobación | Resultado | Evidencia |
|---|---|---|
| `git rev-parse HEAD` | `476c5df...` | `evidence/context.txt` |
| `git status --short` | Solo `?? docs/audits/2027-01-01/` | `evidence/context.txt` / salida final |
| `go test -count=1 ./...` | config, otp, pool, service, store, web `ok` | `evidence/go-test-baseline.txt` |
| `go vet ./...` | exit 0 | `evidence/go-vet.txt` |
| `go run golang.org/x/vuln/cmd/govulncheck@latest ./...` | 22 vulns alcanzables stdlib (Go 1.26.3); 10 importadas no invocadas; 1 módulo no invocado | `evidence/govulncheck.txt` |
| `npm audit --omit=dev --json` | 0 vulnerabilidades | `evidence/npm-audit.json` |
| `python history_pii_scan.py` | PII real en commits `948f20d`/`fc36fc7` y blob `.tmp/pool.test.exe` (`7f7b2d3`); HEAD ficticio | `evidence/history-pii-scan.txt` |
| Sondas propias (`sec-main`) | 2 MB login→401; HSTS ausente; reveal en URL; default password aceptado | `evidence/probes-output.txt` |
| Sondas `goldfish-web` / `goldfish-probes` / `goldfish-data` | ver logs | `evidence/goldfish-*-probes.log`, `goldfish-probes-run.log` |
| Simulación `JobStore.prune` | `committed`/`sending` sobreviven | `evidence/goldfish-android-jobstore-probe.log` |
| `GET https://opencuotp-production.up.railway.app/login` (lectura) | 200; TSP ausente; CSP/XFO/etc presentes | `evidence/prod-headers.txt` |
| `GET .../healthz` (lectura) | 200 `online_devices:2` | `evidence/context.txt` |

## Cierre ub-mode

- **First Make it Work / Make it Right:** sin implementación (encargo solo de
  auditoría); se aplicó la disciplina de reproducir con prueba/evidencia antes
  de marcar VERIFIED.
- **Cada afirmación con evidencia:** los 23 hallazgos tienen sonda, salida,
  revisión de código o referencia archivo:línea; las limitaciones/sospechas se
  marcan SUSPECTED.
- **Sin arreglos ni commits:** no se tocó código fuente; las direcciones
  recomendadas son parte del informe EGM, no cambios aplicados.
- **Trabajo limpio:** las pruebas/sondas viven en copias temporales; el repo
  solo tiene la carpeta de auditoría sin trackear.
