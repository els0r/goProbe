#!/bin/sh
set -eu

# Split GQ_LISTEN_ADDR (host:port) into the bind host and port the Caddyfile uses.
# An empty host (":5137") binds all interfaces.
GQ_LISTEN_ADDR="${GQ_LISTEN_ADDR:-127.0.0.1:5137}"
if ! echo "$GQ_LISTEN_ADDR" | grep -Eq '^([A-Za-z0-9._-]*|\[[A-Za-z0-9:.%_-]+\]):[0-9]+$'; then
  echo "invalid GQ_LISTEN_ADDR \"$GQ_LISTEN_ADDR\": want host:port, e.g. 127.0.0.1:5137, [::1]:5137 or :5137 (all interfaces)" >&2
  exit 1
fi
export GQ_LISTEN_HOST="${GQ_LISTEN_ADDR%:*}"
export GQ_LISTEN_PORT="${GQ_LISTEN_ADDR##*:}"

# Generate runtime env.js from environment variables, then start Caddy.
# This makes the image fully self-contained — no sidecar / initContainer needed.

cat > /tmp/env.js.tmpl << 'TMPL'
// Generated at container startup
window.__ENV__ = {
  GQ_API_BASE_URL: "${GQ_API_BASE_URL}",
  HOST_RESOLVER_TYPES: "${HOST_RESOLVER_TYPES}",
  SSE_ON_LOAD: "${SSE_ON_LOAD}"
};
TMPL

GQ_API_BASE_URL="${GQ_API_BASE_URL:-}" \
  HOST_RESOLVER_TYPES="${HOST_RESOLVER_TYPES:-string}" \
  SSE_ON_LOAD="${SSE_ON_LOAD:-true}" \
  envsubst '$GQ_API_BASE_URL $HOST_RESOLVER_TYPES $SSE_ON_LOAD' \
  < /tmp/env.js.tmpl > /var/run/env/env.js

rm -f /tmp/env.js.tmpl

echo "env.js written with GQ_API_BASE_URL=${GQ_API_BASE_URL:-<empty/proxy>}"

# Hand off to Caddy (or whatever CMD was passed)
exec "$@"
