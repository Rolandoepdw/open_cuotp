# Auditoría de seguridad OpenCuOTP — 2027-01-01

> **BLUF:** Auditoría de seguridad de solo lectura sobre el commit `476c5df`
> (worker v1.0.4; incluye los arreglos posteriores a la auditoría funcional del
> 2026-12-31). Resultado: **0 P0, 1 P1, 9 P2 y 13 P3**. No se encontró bypass de
> auth, CSRF, XSS, IDOR entre apps, path traversal ni falsificación de sesión;
> los problemas son vulnerabilidades conocidas del toolchain Go 1.26.3, clave
> OTP co-locada en la DB, PII en historial Git, contraseña de ejemplo aceptada,
> DoS/lockout en endpoints públicos, token Android sin origen, firma debug
> fallback y varios endurecimientos. **No se aplicó ningún arreglo ni commit.**

- **Fecha de auditoría:** 2027-01-01.
- **Commit auditado:** `476c5df843054024b07f065dd8dbce0f9fca5069`.
- **Alcance:** seguridad de backend/web/API/WS, cripto/secretos/datos,
  Android, configuración/despliegue/cadena de suministro e historial Git.
- **Fuera de alcance:** lógica funcional/de negocio ya auditada el 2026-12-31.
- **Restricciones:** sin commits, sin editar código, sin leer `.env`/keystore/
  `.tmp/railway-info.json`, sin tocar producción (solo `GET /login` y
  `GET /healthz` de lectura), sin dispositivos ni SMS reales.

## Documentos

| Archivo | Contenido |
|---|---|
| [`security-audit-report.md`](security-audit-report.md) | Informe detallado: 23 hallazgos con ID, severidad, VERIFIED/SUSPECTED, archivo:línea, impacto, evidencia, dirección recomendada y cobertura limpia. |
| [`goldfish_review_report.md`](goldfish_review_report.md) | Informe Goldfish anotado (formato EGM: `Prioritized Findings & AI Suggestions`, `PROPOSE FIX`/`ESCALATE`). |
| [`2027-01-01_DRIFT_REPORT.md`](2027-01-01_DRIFT_REPORT.md) | Drift documental de seguridad (diseño/READMEs vs código). |
| [`ub-mode-log.md`](ub-mode-log.md) | Registro ub-mode de acciones, motivos, comandos y verificación de higiene. |
| [`evidence/README.md`](evidence/README.md) | Índice de evidencia bruta y sondas. |
| [`evidence/reviews/`](evidence/reviews/) | Informes completos de los 4 revisores Goldfish. |

## Resumen de hallazgos

| Severidad | Cantidad | IDs |
|---|---|---|
| P0 bloqueante | 0 | — |
| P1 grave | 1 | SEC-01 |
| P2 moderado | 9 | SEC-02 … SEC-10 |
| P3 menor | 13 | SEC-11 … SEC-23 |
| **Total** | **23** | |

### Top riesgos

1. **SEC-01 (P1):** Go 1.26.3 con **22 vulnerabilidades alcanzables** de
   librería estándar (`govulncheck`; fixes hasta 1.26.12); CI/`go.mod` usan
   1.26.3 y Docker usa tag flotante sin digest.
2. **SEC-03 (P2):** PII real (teléfonos) recuperable del **historial Git** en
   blobs viejos de `docs/egm/*` y en `.tmp/pool.test.exe` (18 MB); el HEAD
   actual está redactado pero la historia no.
3. **SEC-02 (P2):** `otp_secret` en la **misma SQLite** que
   `code_ciphertext`/`code_hash`; una copia de la DB descifra OTPs pendientes y
   reproduce hashes.
4. **SEC-04 (P2):** `ADMIN_PASSWORD=change-me-now` de `.env.example` es
   aceptado; mínimo 8 caracteres sin política/forzado de cambio.
5. **SEC-05/06/07 (P2):** lockout anónimo del admin por IP de proxy compartida;
   `/login` parsea hasta 10 MB antes del limitador; pairing público sin rate
   limit con escrituras SQLite serializadas.
6. **SEC-09/10 (P2):** Android reenvía el token al cambiar URL/confía `ws_url`
   sin validar origen; release cae a firma debug sin keystore (CI incluido).
7. **SEC-08 (P2):** contenedor Docker corre como root con volumen `/data`
   escribible.

## Verificación base

- `go test -count=1 ./...` → todos los paquetes `ok` (`evidence/go-test-baseline.txt`).
- `go vet ./...` → limpio (`evidence/go-vet.txt`).
- `govulncheck@latest ./...` → 22 vulnerabilidades alcanzables en stdlib
  (`evidence/govulncheck.txt`).
- `npm audit --omit=dev` → 0 vulnerabilidades (`evidence/npm-audit.json`).
- `GET /login` producción (solo lectura) → 200, sin `Strict-Transport-Security`
  (`evidence/prod-headers.txt`); `GET /healthz` → 200 `online_devices: 2`
  (`evidence/context.txt`).
- Repo: solo `?? docs/audits/2027-01-01/`; sin cambios en código ni commits.
