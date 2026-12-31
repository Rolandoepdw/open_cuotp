# internal/otp — contrato (EGM)

Funciones puras, sin base de datos ni red.

## Interface

- `GenerateCode(digits) (string, error)` — dígitos uniformes con `crypto/rand` (4–8).
- `ValidCodeFormat(code, digits) bool`.
- `HashCode(secret, requestID, code) string` — HMAC-SHA256 hex ligado a `requestID`.
- `SealCode(secret, requestID, code) (string, error)` / `OpenCode(...)` — AES-256-GCM con
  nonce aleatorio y AAD = `requestID`.
- `NormalizePhone(raw) (string, error)`, `ParsePrefixes`, `AllowedByPrefixes`, `MaskPhone`.
- `ValidateTemplate(body, digits, minutes) error`, `RenderTemplate(body, code, minutes) (string, error)`,
  `ValidateRenderedText(text) error`.
- `NewID(prefix)`, `HashToken`, `GenerateAPIKey`, `GenerateDeviceToken`,
  `GenerateSessionToken`, `GenerateCSRFToken`, `GeneratePairingCode`,
  `NormalizePairingCode`, `HashPairingCode`.

## Invariants

- El código OTP solo existe en claro en memoria; `HashCode` es irreversible y está ligado
  al `requestID`; `SealCode` falla al abrir con otro `requestID` o secreto.
- Un SMS renderizado cabe en **un segmento GSM-7** (≤160 caracteres del alfabeto básico);
  solo se permiten `{code}` y `{minutes}`; `{code}` es obligatorio.
- Códigos de emparejamiento: alfabeto sin caracteres ambiguos, 8 símbolos `XXXX-XXXX`.
- API keys `ocp_live_*`, tokens de dispositivo `ocp_dev_*`; hashes SHA-256.

## Side Effects

Ninguno (solo lectura de `crypto/rand`).

Pruebas: `internal/otp/otp_test.go`.
