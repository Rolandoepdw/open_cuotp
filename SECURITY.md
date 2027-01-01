# Política de seguridad

## Versiones soportadas

La rama `main` y la última versión publicada del backend y del worker Android
(`1.0.x`) reciben correcciones de seguridad. Las versiones anteriores no tienen
soporte activo.

## Cómo reportar una vulnerabilidad

**No abras un issue público** con detalles de seguridad, tokens, contraseñas,
números de teléfono reales ni capturas con esos datos.

Usa el **reporte privado de vulnerabilidades de GitHub**:

1. Entra en la pestaña **Security** del repositorio.
2. Pulsa **Report a vulnerability** y describe el problema.

Incluye, si puedes:

- componente afectado (backend Go, dashboard web, worker Android, Docker/CI);
- versión o commit y pasos de reproducción;
- impacto esperado y una prueba de concepto mínima con datos ficticios
  (usa números `+535555xxxx`, nunca reales);
- si lo conoces, una propuesta de mitigación.

Se intentará acusar recibo y coordinar la divulgación en un plazo razonable.
Este es un proyecto personal sin programa de recompensas económicas.

## Alcance

Entran en alcance las vulnerabilidades del código de este repositorio: bypass de
autenticación/CSRF/aislamiento por app, filtración de secretos o PII desde el
servicio, fallos de autorización del worker WebSocket, corrupción de estados de
envío o de costos y debilidades de la cadena de suministro/CI.

Quedan fuera de alcance:

- ataques que requieran un teléfono rooteado, acceso físico al dispositivo o
  extracción forense del almacenamiento (son riesgos locales mitigados por el
  sandbox de Android y los controles documentados);
- ingeniería social, phishing de credenciales o abuso de la red móvil/operador;
- denegación de servicio mediante fuerza bruta masiva de red sin vector
  específico del código;
- dependencias de terceros sin una prueba de explotación en este proyecto
  (repórtalas también si afectan al código; Dependabot está activo).

## Modelo de seguridad (resumen operativo)

- El panel admin es de un solo administrador: usa contraseña de ≥12 caracteres,
  sesión `HttpOnly`/`Secure`/`SameSite=Lax` y CSRF por sesión.
- En producción HTTPS son obligatorios `OTP_SECRET` (32 bytes en base64 fuera de
  SQLite), `PUBLIC_URL=https://...`, `COOKIE_SECURE=true` y
  `TRUSTED_PROXY_HOPS=1` en Railway. El arranque falla cerrado sin `OTP_SECRET`.
- Los códigos OTP se guardan como HMAC + AES-GCM solo mientras están pendientes;
  el hash y el cifrado se limpian al terminar. Los códigos de emparejamiento se
  verifican con HMAC y son de un solo uso.
- El APK release exige HTTPS/WSS, valida que `ws_url` pertenezca al mismo origen
  y no cae a firma debug si falta el keystore. Nunca se versionan keystores,
  `.env`, bases SQLite ni tokens.
