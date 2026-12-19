#!/usr/bin/env bash
# Checks that the frontend image listens where GQ_LISTEN_ADDR says, over plain
# HTTP and for any Host header. Usage: scripts/test-listen-addr.sh <image>
set -euo pipefail

image="${1:?usage: $0 <image>}"
name="goquery-ui-listen-test-$$"
failed=0
trap 'docker rm -f "$name" >/dev/null 2>&1 || true' EXIT

start() { # GQ_LISTEN_ADDR value
  docker rm -f "$name" >/dev/null 2>&1 || true
  docker run -d --name "$name" --read-only --cap-drop ALL --security-opt no-new-privileges:true \
    --sysctl net.ipv6.conf.lo.disable_ipv6=0 \
    --tmpfs /tmp:uid=1000,gid=1000 --tmpfs /var/run/env:uid=1000,gid=1000 \
    --tmpfs /data:uid=1000,gid=1000 --tmpfs /config:uid=1000,gid=1000 \
    -e GQ_LISTEN_ADDR="$1" -e GQ_BACKEND_HOST=http://127.0.0.1:8146 "$image" >/dev/null
}

check() { # GQ_LISTEN_ADDR value, expected listener, address to request
  start "$1"
  local listener="" host path
  for _ in $(seq 20); do
    listener="$(docker exec "$name" netstat -ltn 2>/dev/null | awk '/:5137 / {print $4}')" || true
    [ -z "$listener" ] || break
    sleep 0.5
  done
  [ "$listener" = "$2" ] || { echo "FAIL '$1': listens on '$listener', want '$2'"; failed=1; }
  for host in 127.0.0.1 goquery.example.internal; do
    for path in / /env.js; do
      [ -n "$(docker exec "$name" wget -qO- --header "Host: $host" "http://$3:5137$path" 2>/dev/null)" ] ||
        { echo "FAIL '$1': no content for $path with Host $host"; failed=1; }
    done
  done
}

check "" 127.0.0.1:5137 127.0.0.1
check 127.0.0.1:5137 127.0.0.1:5137 127.0.0.1
check 127.0.0.2:5137 127.0.0.2:5137 127.0.0.2
check '[::1]:5137' ::1:5137 '[::1]'
check :5137 :::5137 127.0.0.1

for addr in 127.0.0.1 5137 ::1:5137; do
  start "$addr"
  state=""
  for _ in $(seq 10); do
    state="$(docker inspect -f '{{.State.Status}} {{.State.ExitCode}}' "$name")"
    [ "$state" != "exited 1" ] || break
    sleep 0.5
  done
  logs="$(docker logs "$name" 2>&1)"
  if [ "$state" != "exited 1" ] || [[ "$logs" != *"invalid GQ_LISTEN_ADDR"* ]]; then
    echo "FAIL '$addr': not rejected (state '$state')"
    failed=1
  fi
done

[ "$failed" = 1 ] || echo "ok: $image"
exit "$failed"
