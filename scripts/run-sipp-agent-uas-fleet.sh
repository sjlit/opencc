#!/usr/bin/env bash
# Run one SIPp UAS process per agent device. The devices must already be
# registered on the same local ports (run-sipp-agent-register-fleet.sh).
#
# Optional:
#   SIPP_BIN             sipp binary (default: sipp)
#   SIPP_LOCAL_IP        local address (default: 192.168.6.76)
#   SIPP_DEVICE_START    first device number (default: 18100)
#   SIPP_DEVICE_COUNT    number of devices (default: 50)
#   SIPP_DEVICE_PORT     first local port (default: 5100)
#   SIPP_UAS_CALLS       max calls per agent (default: 30)
#   SIPP_RTP_PORT_BASE   first RTP port base (default: 20000)
#   SIPP_RTP_PORT_SPAN   RTP ports per agent (default: 20)
#   SIPP_OUT_DIR         output directory (default: /tmp/opencc-sipp-agent)
set -euo pipefail

cd "$(dirname "$0")/.."

SIPP_BIN="${SIPP_BIN:-sipp}"
SIPP_LOCAL_IP="${SIPP_LOCAL_IP:-192.168.6.76}"
SIPP_DEVICE_START="${SIPP_DEVICE_START:-18100}"
SIPP_DEVICE_COUNT="${SIPP_DEVICE_COUNT:-50}"
SIPP_DEVICE_PORT="${SIPP_DEVICE_PORT:-5100}"
SIPP_UAS_CALLS="${SIPP_UAS_CALLS:-30}"
SIPP_RTP_PORT_BASE="${SIPP_RTP_PORT_BASE:-20000}"
SIPP_RTP_PORT_SPAN="${SIPP_RTP_PORT_SPAN:-20}"
SIPP_OUT_DIR="${SIPP_OUT_DIR:-/tmp/opencc-sipp-agent}"

mkdir -p "$SIPP_OUT_DIR"
rm -f "$SIPP_OUT_DIR"/a-*.csv "$SIPP_OUT_DIR"/a-*-err.log "$SIPP_OUT_DIR"/a-*.log

pids=()
cleanup() {
  if ((${#pids[@]})); then
    kill "${pids[@]}" 2>/dev/null || true
  fi
}
trap cleanup INT TERM

for ((i = 0; i < SIPP_DEVICE_COUNT; i++)); do
  number=$((SIPP_DEVICE_START + i))
  port=$((SIPP_DEVICE_PORT + i))
  rtp_min=$((SIPP_RTP_PORT_BASE + i * SIPP_RTP_PORT_SPAN))
  rtp_max=$((rtp_min + SIPP_RTP_PORT_SPAN - 1))
  "$SIPP_BIN" \
    -sf test/sipp/agent-uas.xml \
    -i "$SIPP_LOCAL_IP" -p "$port" -s "$number" \
    -m "$SIPP_UAS_CALLS" -l 1 -aa \
    -min_rtp_port "$rtp_min" -max_rtp_port "$rtp_max" \
    -rtp_echo \
    -trace_stat -stf "$SIPP_OUT_DIR/a-$number.csv" \
    -trace_err -error_file "$SIPP_OUT_DIR/a-$number-err.log" \
    >"$SIPP_OUT_DIR/a-$number.log" 2>&1 &
  pids+=("$!")
  sleep 0.05
done

echo "agent UAS fleet started: count=$SIPP_DEVICE_COUNT ports=$SIPP_DEVICE_PORT+"
failed=0
for pid in "${pids[@]}"; do
  if ! wait "$pid"; then
    failed=$((failed + 1))
  fi
done
echo "agent UAS fleet done: failed=$failed"
exit "$failed"
