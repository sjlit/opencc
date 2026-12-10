#!/usr/bin/env bash
# Drive inbound queue load through one registered caller account.
#
# Optional:
#   SIPP_BIN             sipp binary (default: sipp)
#   SIPP_TARGET          FreeSWITCH address (default: 192.168.9.199:5060)
#   SIPP_LOCAL_IP        local address (default: 192.168.6.76)
#   SIPP_CALLER          caller device (default: 18200)
#   SIPP_CALLER_PORT     local SIP port (default: 5200)
#   SIPP_CALLS           total calls (default: 1000)
#   SIPP_CONCURRENCY     max concurrent calls (default: 60)
#   SIPP_RATE            calls/sec (default: 10)
#   SIPP_RTP_PORT_MIN    RTP range start (default: 24000)
#   SIPP_RTP_PORT_MAX    RTP range end (default: 24999)
#   SIPP_OUT_DIR         output directory (default: /tmp/opencc-sipp-caller)
#   SIPP_SCENARIO        caller scenario (default: test/sipp/caller-uac.xml)
set -euo pipefail

cd "$(dirname "$0")/.."

SIPP_BIN="${SIPP_BIN:-sipp}"
SIPP_TARGET="${SIPP_TARGET:-192.168.9.199:5060}"
SIPP_LOCAL_IP="${SIPP_LOCAL_IP:-192.168.6.76}"
SIPP_CALLER="${SIPP_CALLER:-18200}"
SIPP_CALLER_PORT="${SIPP_CALLER_PORT:-5200}"
SIPP_CALLS="${SIPP_CALLS:-1000}"
SIPP_CONCURRENCY="${SIPP_CONCURRENCY:-60}"
SIPP_RATE="${SIPP_RATE:-10}"
SIPP_RTP_PORT_MIN="${SIPP_RTP_PORT_MIN:-24000}"
SIPP_RTP_PORT_MAX="${SIPP_RTP_PORT_MAX:-24999}"
SIPP_OUT_DIR="${SIPP_OUT_DIR:-/tmp/opencc-sipp-caller}"
SIPP_SCENARIO="${SIPP_SCENARIO:-test/sipp/caller-uac.xml}"

mkdir -p "$SIPP_OUT_DIR"

exec "$SIPP_BIN" \
  -sf "$SIPP_SCENARIO" "$SIPP_TARGET" \
  -i "$SIPP_LOCAL_IP" -p "$SIPP_CALLER_PORT" \
  -s "$SIPP_CALLER" -au "$SIPP_CALLER" -ap "${SIPP_CALLER_PASSWORD:?set SIPP_CALLER_PASSWORD}" \
  -m "$SIPP_CALLS" -l "$SIPP_CONCURRENCY" -r "$SIPP_RATE" \
  -min_rtp_port "$SIPP_RTP_PORT_MIN" -max_rtp_port "$SIPP_RTP_PORT_MAX" \
  -rtp_echo \
  -trace_stat -stf "$SIPP_OUT_DIR/caller.csv" \
  -trace_err -error_file "$SIPP_OUT_DIR/caller-err.log"
