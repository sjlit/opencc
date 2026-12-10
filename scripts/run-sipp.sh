#!/usr/bin/env bash
# Run the SIPp UAC scenario against opencc/FreeSWITCH.
#
# Required:
#   SIPP_PASS           SIP password for SIPP_USER
#
# Optional:
#   SIPP_BIN            sipp binary (default: sipp)
#   SIPP_TARGET         FreeSWITCH SIP address (default: 192.168.9.199:5060)
#   SIPP_LOCAL_IP       local source address (default: 192.168.6.76)
#   SIPP_LOCAL_PORT     local SIP port (default: 5070)
#   SIPP_USER           SIP account / auth username (default: 15626585645)
#   SIPP_CALLS          total calls (default: 50)
#   SIPP_CONCURRENCY    max concurrent calls (default: 50)
#   SIPP_RATE           calls per second (default: 10)
#   SIPP_STAT_FILE      statistics CSV path (default: /tmp/opencc-sipp.csv)
#   SIPP_ERROR_FILE     SIPp error log path (default: /tmp/opencc-sipp-err.log)
set -euo pipefail

cd "$(dirname "$0")/.."

SIPP_BIN="${SIPP_BIN:-sipp}"
SIPP_TARGET="${SIPP_TARGET:-192.168.9.199:5060}"
SIPP_LOCAL_IP="${SIPP_LOCAL_IP:-192.168.6.76}"
SIPP_LOCAL_PORT="${SIPP_LOCAL_PORT:-5070}"
SIPP_USER="${SIPP_USER:-15626585645}"
SIPP_CALLS="${SIPP_CALLS:-50}"
SIPP_CONCURRENCY="${SIPP_CONCURRENCY:-50}"
SIPP_RATE="${SIPP_RATE:-10}"
SIPP_STAT_FILE="${SIPP_STAT_FILE:-/tmp/opencc-sipp.csv}"
SIPP_ERROR_FILE="${SIPP_ERROR_FILE:-/tmp/opencc-sipp-err.log}"

: "${SIPP_PASS:?set SIPP_PASS to the SIP account password}"

echo "sipp: target=$SIPP_TARGET local=$SIPP_LOCAL_IP:$SIPP_LOCAL_PORT user=$SIPP_USER calls=$SIPP_CALLS concurrency=$SIPP_CONCURRENCY rate=$SIPP_RATE"

exec "$SIPP_BIN" \
  -sf test/sipp/opencc-uac.xml "$SIPP_TARGET" \
  -i "$SIPP_LOCAL_IP" -p "$SIPP_LOCAL_PORT" \
  -s "$SIPP_USER" -au "$SIPP_USER" -ap "$SIPP_PASS" \
  -m "$SIPP_CALLS" -l "$SIPP_CONCURRENCY" -r "$SIPP_RATE" \
  -rtp_echo \
  -trace_stat -stf "$SIPP_STAT_FILE" \
  -trace_err -error_file "$SIPP_ERROR_FILE"
