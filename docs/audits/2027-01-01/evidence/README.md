# Evidencia — Auditoría de seguridad 2027-01-01

Evidencia bruta de la auditoría de seguridad sobre `HEAD = 476c5df`. Nada de
esto modifica el código de la aplicación; las pruebas se ejecutaron en copias
temporales fuera del repositorio. No se abrieron ni imprimieron `.env`,
`.tmp/railway-info.json` ni keystores.

## Arneses y salidas propias

- `probes-output.txt` — sondas propias en copia temporal (`sec-main`):
  cabeceras de `/login` y `/healthz`, `/login` con cuerpo de ~2 MB, token
  `reveal` en URL (token efímero redactado), aceptación de la contraseña de
  ejemplo `.env.example`.
- `probes/probe_sec_test.go.txt`, `probes/probe_sec_store_test.go.txt` —
  fuentes de esas sondas (renombradas `.txt` para no afectar `go test ./...`).
- `prod-headers.txt` — cabeceras de `GET /login` en producción (solo lectura,
  sin autenticación): HSTS ausente; CSP/XFO/Referrer/Permissions/Cache
  presentes.
- `govulncheck.txt` — salida completa de
  `go run golang.org/x/vuln/cmd/govulncheck@latest ./...` (exit 3): 22
  vulnerabilidades alcanzables en stdlib de Go 1.26.3, 10 en paquetes
  importados no invocadas y 1 en módulo requerido no invocada.
- `go-version.txt`, `go-modules.txt` — toolchain local y módulos Go.
- `npm-audit.json` — `npm audit --omit=dev` (0 vulnerabilidades).
- `history-pii-scan.txt` — escaneo seguro del historial Git: solo tamaños,
  rutas/commits y conteos de tokens de teléfono (ficticios vs no ficticios), sin
  imprimir números. Confirma PII en blobs antiguos de `docs/egm/*` y en
  `.tmp/pool.test.exe` (`7f7b2d3`), redactada solo en el árbol actual.

## Revisores Goldfish (contexto fresco)

- `reviews/goldfish-web.md` — auditoría backend/web/API/WS (SEC-WEB-01..04).
- `reviews/goldfish-data.md` — cripto/secretos/datos/infra/cadena de
  suministro/historial (SEC-DATA-01..11).
- `reviews/goldfish-android.md` — worker Android, manifiestos, APK local,
  almacenamiento, pairing y build (SEC-AND-01..08).
- `reviews/goldfish-probes.md` — verificación adversarial empírica web/API/WS
  (SEC-PROBE-01..07) y cobertura limpia.

## Sondas de revisores y logs

- `goldfish-web-probes.log`, `probes/goldfish-web-sec_probe_test.go.txt` —
  sondas web (lockout por peer compartido, parseo antes del limiter,
  headers/cookies, XSS, CSRF, pairing, etc.).
- `goldfish-probes-run.log`, `probes/goldfish-probes-sec_probe_test.go.txt` —
  salida de las sondas adversariales (incluye asignaciones/tiempos de login,
  pairing, CSRF, IDOR, WS, XSS, estáticos, retención).
- `goldfish-data-probes.log`, `probes/goldfish-data-sec_probe_test.go.txt` —
  probe de DB copiada (descifra OTP + reproduce hash) y retención WAL/páginas
  libres.
- `goldfish-android-jobstore-probe.log`,
  `probes/goldfish-android-jobstore_retention_probe.py` — simulación SQLite de
  `JobStore.prune`: `committed`/`sending` sobreviven a la poda.

## Notas

- Las pruebas usan bases SQLite temporales, números ficticios y tokens
  generados dentro de tests; no contienen secretos de producción. Los logs de
  sondas pueden incluir fixtures sintéticos.
- Los revisores no modificaron el repositorio; trabajaron en
  `C:\Users\Rolando\AppData\Local\Temp\opencode\sec-*` y `goldfish-*` previos.
