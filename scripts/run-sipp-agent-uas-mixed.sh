#!/usr/bin/env bash
# Run agent UAS processes with per-device behaviour.
#
# The devices must already be registered on the same local ports
# (run-sipp-agent-register-fleet.sh). Each entry is <number>=<mode>, where mode
# is one of: answer, reject, noanswer, slow, control.
#
# Example:
#   SIPP_AGENTS="18100=reject,18101=answer" scripts/run-sipp-agent-uas-mixed.sh
#
# Optional:
#   SIPP_BIN             sipp binary (default: sipp)
#   SIPP_LOCAL_IP        local address (default: 192.168.6.76)
#   SIPP_DEVICE_BASE     first device number, used for port mapping (default: 18100)
#   SIPP_DEVICE_PORT     first local port (default: 5100)
#   SIPP_UAS_CALLS       max calls per agent (default: 30)
#   SIPP_RTP_PORT_BASE   first RTP port base (default: 20000)
#   SIPP_RTP_PORT_SPAN   RTP ports per agent (default: 20)
#   SIPP_OUT_DIR         output directory (default: /tmp/opencc-sipp-agent-mixed)
set -euo pipefail

cd "$(dirname "$0")/.."

SIPP_BIN="${SIPP_BIN:-sipp}"
SIPP_LOCAL_IP="${SIPP_LOCAL_IP:-192.168.6.76}"
SIPP_DEVICE_BASE="${SIPP_DEVICE_BASE:-18100}"
SIPP_DEVICE_PORT="${SIPP_DEVICE_PORT:-5100}"
SIPP_UAS_CALLS="${SIPP_UAS_CALLS:-30}"
SIPP_RTP_PORT_BASE="${SIPP_RTP_PORT_BASE:-20000}"
SIPP_RTP_PORT_SPAN="${SIPP_RTP_PORT_SPAN:-20}"
SIPP_OUT_DIR="${SIPP_OUT_DIR:-/tmp/opencc-sipp-agent-mixed}"

: "${SIPP_AGENTS:?set SIPP_AGENTS, e.g. 18100=reject,18101=answer}"

mkdir -p "$SIPP_OUT_DIR"
rm -f "$SIPP_OUT_DIR"/a-*.csv "$SIPP_OUT_DIR"/a-*-err.log "$SIPP_OUT_DIR"/a-*.log

scenario_for() {
  case "$1" in
    answer) echo "test/sipp/agent-uas.xml" ;;
    reject) echo "test/sipp/agent-reject.xml" ;;
    noanswer) echo "test/sipp/agent-noanswer.xml" ;;
    slow) echo "test/sipp/agent-slow.xml" ;;
    control) echo "test/sipp/agent-call-control.xml" ;;
    *) echo "unknown agent mode: $1" >&2; return 1 ;;
  esac
}

pids=()
cleanup() {
  if ((${#pids[@]})); then
    kill "${pids[@]}" 2>/dev/null || true
  fi
}
trap cleanup INT TERM

IFS=',' read -ra entries <<<"$SIPP_AGENTS"
for entry in "${entries[@]}"; do
  number="${entry%%=*}"
  mode="${entry#*=}"
  scenario="$(scenario_for "$mode")"
  index=$((number - SIPP_DEVICE_BASE))
  port=$((SIPP_DEVICE_PORT + index))
  rtp_min=$((SIPP_RTP_PORT_BASE + index * SIPP_RTP_PORT_SPAN))
  rtp_max=$((rtp_min + SIPP_RTP_PORT_SPAN - 1))
  "$SIPP_BIN" \
    -sf "$scenario" \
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

echo "agent UAS fleet started: agents=$SIPP_AGENTS"
failed=0
for pid in "${pids[@]}"; do
  if ! wait "$pid"; then
    failed=$((failed + 1))
  fi
done
echo "agent UAS fleet done: failed=$failed"
exit "$failed"
