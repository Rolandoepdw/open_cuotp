# Contribuir a OpenCuOTP

Gracias por querer mejorar OpenCuOTP. Las issues y pull requests son bienvenidas.
Para vulnerabilidades, sigue [`SECURITY.md`](SECURITY.md) y **no** las publiques
como issues.

## Desarrollo local

Requisitos:

- Go **1.26.12** (el `go.mod` fija la versión; con `GOTOOLCHAIN=auto` se descarga).
- Para Android: JDK 17 y Android SDK 37 (`compileSdk = 37`, `minSdk = 26`, `targetSdk = 36`).
- Opcional: Python 3 (script de higiene) y Node.js (IaC de Railway / `npm audit`).

Backend:

```bash
cp .env.example .env
# Edita .env: ADMIN_PASSWORD (>=12 caracteres, <=72 bytes) y, para HTTPS, OTP_SECRET.
go run ./cmd/opencuotp
```

Worker Android:

```bash
cd android
./gradlew assembleDebug          # APK debug (permite ws:// para LAN)
./gradlew assembleRelease        # requiere android/keystore.properties para firmar
```

La firma release solo se aplica si existe `android/keystore.properties`; sin él
el APK queda **unsigned** (nunca se firma con la clave debug). No subas nunca
keystores, `keystore.properties`, `.env`, bases SQLite ni APKs al repositorio.

## Comprobaciones antes de abrir un PR

```bash
gofmt -l cmd internal web
go vet ./...
go test -count=1 ./...
python scripts/check_hygiene.py

cd android
./gradlew testDebugUnitTest lintDebug assembleDebug assembleRelease
```

El CI ejecuta además `govulncheck`, `npm audit`, `docker build` y una
verificación de que el APK release de CI no esté firmado con la clave debug.
Mantén el PR pequeño y enfocado, añade o ajusta pruebas cuando cambies
comportamiento y actualiza la documentación del contrato afectado
(`README.md`, `web/README.md`, `android/README.md`, `docs/design/...`).

## Datos de prueba y privacidad

- Usa únicamente números ficticios con el formato `+535555xxxx`.
- No incluyas tokens, contraseñas, números reales ni capturas con datos reales.
- `scripts/check_hygiene.py` falla si detecta artefactos (`.db`, `.jks`, `.tmp`,
  binarios grandes), teléfonos no ficticios o patrones de secretos en archivos
  rastreados.

## Estilo y commits

- Sigue el estilo existente (Go idiomático, Kotlin oficial, plantillas Go y CSS
  sin JS inline).
- Commits atómicos y descriptivos; explica el qué y el porqué.
- Al abrir el PR completa la plantilla e indica cómo lo probaste.
