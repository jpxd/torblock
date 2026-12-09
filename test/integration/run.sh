#!/usr/bin/env bash
# Starts Traefik (v3 with Yaegi v1 and v2 runtimes, and v2.11) with the plugin in Docker and
# checks it from clients with fixed IP addresses.
set -euo pipefail
cd "$(dirname "$0")"

compose() { docker compose -p torblock-it "$@"; }

cleanup() {
  status=$?
  if [ "$status" -ne 0 ]; then
    compose logs traefik traefik-v2 traefik-v2-11 | grep -i -E 'plugin|torblock|error' | tail -40 || true
  fi
  compose down -v --remove-orphans >/dev/null 2>&1 || true
  exit "$status"
}
trap cleanup EXIT

compose up -d --wait --quiet-pull

failures=0

# request CLIENT HOST PATH [CURL ARGS...]: prints "<status> <body>"
request() {
  local client=$1 host=$2 path=$3
  shift 3
  compose exec -T "$client" curl -s -m 5 -w '\n%{http_code}' "$@" "http://$host$path"
}

# expect CLIENT HOST PATH STATUS [CURL ARGS...]
expect() {
  local client=$1 host=$2 path=$3 want=$4
  shift 4
  local got
  got=$(request "$client" "$host" "$path" "$@" | tail -n 1 || true)
  if [ "$got" = "$want" ]; then
    echo "ok    $host: $client -> $path $* = $got"
  else
    echo "FAIL  $host: $client -> $path $* = $got (want $want)"
    failures=$((failures + 1))
  fi
}

# expect_body CLIENT HOST PATH (contains|lacks) TEXT [CURL ARGS...]
expect_body() {
  local client=$1 host=$2 path=$3 how=$4 text=$5
  shift 5
  local body found=no
  body=$(request "$client" "$host" "$path" "$@" || true)
  if grep -qi "$text" <<<"$body"; then found=yes; fi
  if { [ "$how" = contains ] && [ $found = yes ]; } || { [ "$how" = lacks ] && [ $found = no ]; }; then
    echo "ok    $host: $client -> $path $* $how '$text'"
  else
    echo "FAIL  $host: $client -> $path $* should $how '$text'"
    failures=$((failures + 1))
  fi
}

for host in traefik traefik-v2 traefik-v2-11; do
  # The list is downloaded in the background: wait until it is active.
  for _ in $(seq 30); do
    [ "$(request tor "$host" /block | tail -n 1 || true)" = 403 ] && break
    sleep 1
  done

  expect tor   "$host" /block 403
  expect clean "$host" /block 200
  expect clean "$host" /block 200 -H 'X-Forwarded-For: 203.0.113.66'
  expect tor   "$host" /legacy 403
  expect clean "$host" /legacy 200
  expect tor   "$host" /off 200

  expect tor   "$host" /tag 200
  expect_body tor   "$host" /tag contains 'X-Tor-Exit: true'
  expect_body clean "$host" /tag lacks 'X-Tor-Exit' -H 'X-Tor-Exit: true'

  expect proxy "$host" /proxied 403 -H 'X-Forwarded-For: 198.51.100.66'
  expect proxy "$host" /proxied 200 -H 'X-Forwarded-For: 192.0.2.10'
  expect proxy "$host" /proxied 403 -H 'X-Forwarded-For: 192.0.2.10, 198.51.100.66'
  expect clean "$host" /proxied 200 -H 'X-Forwarded-For: 198.51.100.66'
  expect tor   "$host" /proxied 403
done

for host in traefik traefik-v2 traefik-v2-11; do
  logged=no
  for _ in $(seq 10); do
    if compose logs --no-color "$host" | grep -q 'torblock: updated list from http://lists:8080/list.txt (2 addresses)'; then
      logged=yes
      break
    fi
    sleep 1
  done
  if [ $logged = yes ]; then
    echo "ok    $host: list update logged"
  else
    echo "FAIL  $host: list update not logged"
    compose logs --no-color "$host" | grep torblock | head -5
    failures=$((failures + 1))
  fi
done

if [ "$failures" -ne 0 ]; then
  echo "$failures check(s) failed"
  exit 1
fi
echo "all checks passed"
