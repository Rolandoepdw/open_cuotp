#!/bin/sh
set -eu

# Keep every file created by SQLite private to the service user (SEC-08/14).
umask 0077

if [ "$(id -u)" = "0" ]; then
  mkdir -p /data
  # Railway volumes may predate the non-root image and be root-owned: fix
  # ownership/permissions once at startup, then drop privileges via su-exec.
  chown -R opencuotp:opencuotp /data
  chmod 0700 /data
  find /data -maxdepth 1 -type f -exec chmod 0600 {} + 2>/dev/null || true
  exec su-exec opencuotp:opencuotp /app/opencuotp "$@"
fi
exec /app/opencuotp "$@"
