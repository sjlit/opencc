#!/usr/bin/env bash
# Read-only smoke checks for a running opencc instance with the console embedded.
# Usage:
#   OPENCC_BASE_URL=http://127.0.0.1:32180 \
#   OPENCC_SMOKE_USERNAME=admin OPENCC_SMOKE_PASSWORD=admin12345 \
#   scripts/run-console-smoke.sh
#
# Set OPENCC_SMOKE_BROWSER=1 to also run the opt-in Playwright real-stack spec
# (requires web/node_modules and Chromium: cd web && npm ci && npm run test:e2e:install).
set -euo pipefail

BASE="${OPENCC_BASE_URL:-http://127.0.0.1:32180}"
BASE="${BASE%/}"
ORIGIN="$(python3 - "$BASE" <<'PY'
import sys
from urllib.parse import urlsplit
u = urlsplit(sys.argv[1])
origin = f"{u.scheme}://{u.netloc}"
print(origin)
PY
)"
USERNAME="${OPENCC_SMOKE_USERNAME:-admin}"
PASSWORD="${OPENCC_SMOKE_PASSWORD:-admin12345}"

for cmd in curl jq python3; do
  if ! command -v "$cmd" >/dev/null 2>&1; then
    echo "smoke: missing required command: $cmd" >&2
    exit 2
  fi
done

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/opencc-console-smoke.XXXXXX")"
COOKIE_JAR="$TMP_DIR/cookies.txt"
trap 'rm -rf "$TMP_DIR"' EXIT

step() { printf '[smoke] %s\n' "$*"; }
fail() { printf '[smoke] FAIL: %s\n' "$*" >&2; exit 1; }

step "base=$BASE"

step "check health endpoints"
for path in /healthz /readyz; do
  code="$(curl -sS -o "$TMP_DIR/health.json" -w '%{http_code}' "$BASE$path")"
  if [ "$code" != "200" ]; then
    fail "$path returned HTTP $code: $(cat "$TMP_DIR/health.json")"
  fi
done

step "check /console/ HTML and security headers"
headers="$(curl -fsS -D - -o "$TMP_DIR/console.html" "$BASE/console/")"
grep -q '<div id="app">' "$TMP_DIR/console.html" || fail "console HTML missing #app placeholder (was the binary built with -tags console / make release?)"
printf '%s\n' "$headers" | grep -qi '^content-security-policy:' || fail "missing Content-Security-Policy header"
printf '%s\n' "$headers" | grep -qi '^x-content-type-options: nosniff' || fail "missing X-Content-Type-Options header"
printf '%s\n' "$headers" | grep -qi '^cache-control: no-cache' || fail "console index must be no-cache"
printf '%s\n' "$headers" | grep -qi '^x-frame-options: DENY' || fail "missing X-Frame-Options header"

step "check console login sets HttpOnly refresh cookie"
login_body="$(jq -nc --arg u "$USERNAME" --arg p "$PASSWORD" '{username:$u,password:$p}')"
login_response="$(curl -fsS -c "$COOKIE_JAR" -H "Origin: $ORIGIN" -H 'Content-Type: application/json' \
  -X POST -d "$login_body" "$BASE/api/v1/auth/console/login")" || fail "console login failed"
token="$(jq -r '.data.access_token // empty' <<<"$login_response")"
[ -n "$token" ] || fail "login response missing access_token"
grep -q 'opencc_refresh' "$COOKIE_JAR" || fail "refresh cookie not set"
grep -q '^#HttpOnly_' "$COOKIE_JAR" || fail "refresh cookie is not HttpOnly"
if printf '%s' "$login_response" | grep -q 'refresh_token'; then
  fail "console login response must not expose refresh_token to JS"
fi

step "check authenticated API and event ticket"
me="$(curl -fsS -H "Authorization: Bearer $token" "$BASE/api/v1/auth/me")"
[ "$(jq -r '.data.username // empty' <<<"$me")" = "$USERNAME" ] || fail "/auth/me did not return the logged-in user"
curl -fsS -H "Authorization: Bearer $token" "$BASE/api/v1/version" >/dev/null
curl -fsS -H "Authorization: Bearer $token" "$BASE/api/v1/system/config/status" >/dev/null
ticket_response="$(curl -fsS -X POST -H "Authorization: Bearer $token" "$BASE/api/v1/events/tickets")"
[ -n "$(jq -r '.data.ticket // empty' <<<"$ticket_response")" ] || fail "event ticket missing"

step "check cookie refresh rotation and logout revocation"
refresh_response="$(curl -fsS -b "$COOKIE_JAR" -c "$COOKIE_JAR" -H "Origin: $ORIGIN" \
  -X POST "$BASE/api/v1/auth/console/refresh")"
new_token="$(jq -r '.data.access_token // empty' <<<"$refresh_response")"
[ -n "$new_token" ] || fail "console refresh did not return a new access token"
# Old access token is still valid until its TTL, but the new token must work.
curl -fsS -H "Authorization: Bearer $new_token" "$BASE/api/v1/auth/me" >/dev/null
curl -fsS -b "$COOKIE_JAR" -c "$COOKIE_JAR" -H "Origin: $ORIGIN" \
  -X POST "$BASE/api/v1/auth/console/logout" >/dev/null
after_logout="$(curl -sS -o /dev/null -w '%{http_code}' -b "$COOKIE_JAR" -H "Origin: $ORIGIN" \
  -X POST "$BASE/api/v1/auth/console/refresh")"
[ "$after_logout" = "401" ] || fail "refresh after logout returned HTTP $after_logout, want 401"

if [ "${OPENCC_SMOKE_BROWSER:-0}" = "1" ]; then
  step "run Playwright real-stack browser smoke"
  (cd "$(dirname "$0")/../web" && \
    OPENCC_E2E_REAL=1 \
    PLAYWRIGHT_BASE_URL="$BASE" \
    OPENCC_E2E_USERNAME="$USERNAME" \
    OPENCC_E2E_PASSWORD="$PASSWORD" \
    npx playwright test e2e/real-stack.spec.ts --reporter=list)
fi

step "OK"
