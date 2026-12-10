#!/usr/bin/env bash
# Run the reject-side SIPp gateway UAS. It waits 5-15s and returns 486.
#
# Optional:
#   SIPP_BIN                 sipp binary (default: sipp)
#   SIPP_LOCAL_IP            local address (default: 192.168.6.76)
#   SIPP_GATEWAY_REJECT_PORT local SIP port (default: 5081)
#   SIPP_GATEWAY_REJECT_MAX  max concurrent calls (default: 60)
#   SIPP_GATEWAY_REJECT_STAT statistics CSV path
#   SIPP_GATEWAY_REJECT_ERR  error log path
set -euo pipefail

cd "$(dirname "$0")/.."

SIPP_BIN="${SIPP_BIN:-sipp}"
SIPP_LOCAL_IP="${SIPP_LOCAL_IP:-192.168.6.76}"
SIPP_GATEWAY_REJECT_PORT="${SIPP_GATEWAY_REJECT_PORT:-5081}"
SIPP_GATEWAY_REJECT_MAX="${SIPP_GATEWAY_REJECT_MAX:-60}"
SIPP_GATEWAY_REJECT_STAT="${SIPP_GATEWAY_REJECT_STAT:-/tmp/opencc-sipp-gateway-reject.csv}"
SIPP_GATEWAY_REJECT_ERR="${SIPP_GATEWAY_REJECT_ERR:-/tmp/opencc-sipp-gateway-reject-err.log}"

echo "gateway-reject: local=$SIPP_LOCAL_IP:$SIPP_GATEWAY_REJECT_PORT max=$SIPP_GATEWAY_REJECT_MAX"

exec "$SIPP_BIN" \
  -sf test/sipp/gateway-reject-uas.xml \
  -i "$SIPP_LOCAL_IP" -p "$SIPP_GATEWAY_REJECT_PORT" \
  -l "$SIPP_GATEWAY_REJECT_MAX" \
  -min_rtp_port 23000 -max_rtp_port 23999 \
  -rtp_echo \
  -trace_stat -stf "$SIPP_GATEWAY_REJECT_STAT" \
  -trace_err -error_file "$SIPP_GATEWAY_REJECT_ERR"
