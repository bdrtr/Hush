#!/usr/bin/env bash
# Hush end-to-end load harness.
#
# This is a CLOSED-LOOP throughput-ceiling measurement (bombardier). It answers
# "how many req/sec before saturation" and is the CI regression gate. It does NOT
# correct for coordinated omission, so DO NOT publish its p99 as a tail-latency
# figure — use wrk2 -R<rate> (open loop) for that; see README.md.
#
# Env knobs:
#   DUR=10s CONN=200 SRV_CORES=0-7 GEN_CORES=8-15 GOMAXPROCS=8 ./load.sh
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DUR="${DUR:-10s}"
CONN="${CONN:-200}"
SRV_CORES="${SRV_CORES:-0-7}"
GEN_CORES="${GEN_CORES:-8-15}"
GMP="${GOMAXPROCS:-8}"
PORT="${PORT:-18093}"
ADDR=":${PORT}"
HOST="http://127.0.0.1:${PORT}"
BOMB="${BOMB:-bombardier}"

command -v "$BOMB" >/dev/null || { echo "bombardier not found; go install github.com/codesenberg/bombardier@latest"; exit 1; }

echo ">> building example server"
BIN="$(mktemp -d)/hush-example"
( cd "$ROOT" && go build -o "$BIN" ./example/ )

echo ">> starting server (cores ${SRV_CORES}, GOMAXPROCS=${GMP}) on ${ADDR}"
GOMAXPROCS="$GMP" taskset -c "$SRV_CORES" env HUSH_ADDR="$ADDR" "$BIN" >/tmp/hush-load.log 2>&1 &
SRV=$!
trap 'kill $SRV 2>/dev/null || true' EXIT
sleep 1.5

echo
echo "########## PLAINTEXT: GET /health (c=${CONN}, ${DUR}) ##########"
taskset -c "$GEN_CORES" "$BOMB" -c "$CONN" -d "$DUR" -l "${HOST}/health"

echo
echo "########## JSON RPC: POST /v1/bid (c=${CONN}, ${DUR}) ##########"
taskset -c "$GEN_CORES" "$BOMB" -c "$CONN" -d "$DUR" -l \
  -m POST -H 'Content-Type: application/json' \
  -b '{"auction_id":"a-1","floor":2.0}' "${HOST}/v1/bid"

echo
echo ">> server-side counters:"
curl -s "${HOST}/metrics" || true
echo
