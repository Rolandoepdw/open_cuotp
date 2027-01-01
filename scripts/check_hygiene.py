#!/usr/bin/env python3
"""Fail CI if tracked files contain secrets, real phone PII or build artifacts.

No matched value is ever printed; only the offending path and rule.
"""
import os
import re
import subprocess
import sys

FORBIDDEN_PATH_PATTERNS = [
    re.compile(r"^\.env$"),
    re.compile(r"^\.env\.(?!example$)"),
    re.compile(r"(^|/)\.tmp/"),
    re.compile(r"(^|/)android/keystore(/|$)"),
    re.compile(r"(^|/)android/keystore\.properties$"),
    re.compile(r"(^|/)node_modules/"),
    re.compile(r"(^|/)android/[^/]+/build/"),
    re.compile(r"\.(db|db-shm|db-wal|sqlite|jks|keystore|log|exe|dll|so|apk|aab|p12|pem|key)$", re.I),
]
MAX_TRACKED_BYTES = 5 * 1024 * 1024  # 5 MiB (evidence PNGs are smaller)

# Fictional Cuban test numbers in this repo must match +535555xxxx.
PHONE_RE = re.compile(r"\+53\d{8}")
FICTIONAL_PHONE_RE = re.compile(r"^\+535555\d{4}$")

SECRET_PATTERNS = [
    ("api_key", re.compile(r"ocp_live_[A-Za-z0-9_-]{16,}")),
    ("device_token", re.compile(r"ocp_dev_[A-Za-z0-9_-]{16,}")),
    ("reveal_token", re.compile(r"rv_[A-Za-z0-9_-]{24,}")),
    ("private_key", re.compile(r"-----BEGIN (RSA |EC |OPENSSH )?PRIVATE KEY-----")),
]

ALLOW_BINARY = {
    "android/gradle/wrapper/gradle-wrapper.jar",
}


def tracked_files():
    out = subprocess.check_output(["git", "ls-files", "-z"])
    return [p.decode("utf-8", "replace") for p in out.split(b"\0") if p]


def main():
    errors = []
    files = tracked_files()
    for rel in files:
        for rx in FORBIDDEN_PATH_PATTERNS:
            if rx.search(rel.replace("\\", "/")):
                errors.append(f"{rel}: forbidden tracked path/artifact")
                break
        if not os.path.isfile(rel):
            continue
        size = os.path.getsize(rel)
        if size > MAX_TRACKED_BYTES:
            errors.append(f"{rel}: tracked file exceeds {MAX_TRACKED_BYTES} bytes")
            continue
        if rel in ALLOW_BINARY:
            continue
        try:
            with open(rel, "rb") as fh:
                raw = fh.read()
            if b"\0" in raw:
                continue
            text = raw.decode("utf-8")
        except (OSError, UnicodeDecodeError):
            continue
        if rel.endswith(".png"):
            continue
        for m in PHONE_RE.finditer(text):
            token = m.group(0)
            if not FICTIONAL_PHONE_RE.match(token):
                errors.append(f"{rel}: non-fictional +53 phone-like number")
                break
        for name, rx in SECRET_PATTERNS:
            if rx.search(text):
                errors.append(f"{rel}: possible {name} value")
    if errors:
        for err in errors:
            print("HYGIENE FAIL:", err)
        return 1
    print(f"hygiene OK: {len(files)} tracked files checked")
    return 0


if __name__ == "__main__":
    sys.exit(main())
