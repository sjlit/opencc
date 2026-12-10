#!/usr/bin/env bash
# Run the SIPp gateway UAS. It answers ~80% of calls after a 5-15s delay,
# holds each call for ~60s, then sends BYE. The remaining calls get 486.
#
# Required:
#   none
#
# Optional:
#   SIPP_BIN             sipp binary (default: sipp)
#   SIPP_LOCAL_IP        local address (default: 192.168.6.76)
#   SIPP_GATEWAY_PORT    local SIP port (default: 5080)
#   SIPP_GATEWAY_MAX     max concurrent calls (default: 60)
#   SIPP_GATEWAY_STAT    statistics CSV path
#   SIPP_GATEWAY_ERR     error log path
#   SIPP_GATEWAY_RTP_MIN first RTP port (default: 22000)
#   SIPP_GATEWAY_RTP_MAX last RTP port (default: 22999)
set -euo pipefail

cd "$(dirname "$0")/.."

SIPP_BIN="${SIPP_BIN:-sipp}"
SIPP_LOCAL_IP="${SIPP_LOCAL_IP:-192.168.6.76}"
SIPP_GATEWAY_PORT="${SIPP_GATEWAY_PORT:-5080}"
SIPP_GATEWAY_MAX="${SIPP_GATEWAY_MAX:-60}"
SIPP_GATEWAY_STAT="${SIPP_GATEWAY_STAT:-/tmp/opencc-sipp-gateway.csv}"
SIPP_GATEWAY_ERR="${SIPP_GATEWAY_ERR:-/tmp/opencc-sipp-gateway-err.log}"
SIPP_GATEWAY_RTP_MIN="${SIPP_GATEWAY_RTP_MIN:-22000}"
SIPP_GATEWAY_RTP_MAX="${SIPP_GATEWAY_RTP_MAX:-22999}"

echo "gateway: local=$SIPP_LOCAL_IP:$SIPP_GATEWAY_PORT max=$SIPP_GATEWAY_MAX"

exec "$SIPP_BIN" \
  -sf test/sipp/gateway-uas.xml \
  -i "$SIPP_LOCAL_IP" -p "$SIPP_GATEWAY_PORT" \
  -l "$SIPP_GATEWAY_MAX" \
  -min_rtp_port "$SIPP_GATEWAY_RTP_MIN" -max_rtp_port "$SIPP_GATEWAY_RTP_MAX" \
  -rtp_echo \
  -trace_stat -stf "$SIPP_GATEWAY_STAT" \
  -trace_err -error_file "$SIPP_GATEWAY_ERR"
