#!/usr/bin/env bash
# Start one SIPp UAC process per device. Each device registers, makes one
# outbound call at a time, then starts the next call. 50 devices => ~50
# concurrent outbound calls.
#
# Required:
#   none (the default password convention is Pwd#<device number>)
#
# Optional:
#   SIPP_BIN             sipp binary (default: sipp)
#   SIPP_TARGET          FreeSWITCH SIP address (default: 192.168.9.199:5060)
#   SIPP_LOCAL_IP        local address (default: 192.168.6.76)
#   SIPP_DEVICE_START    first device number (default: 18100)
#   SIPP_DEVICE_COUNT    number of devices (default: 50)
#   SIPP_DEVICE_PORT     first local SIP port (default: 5100)
#   SIPP_CALLS           calls per device (default: 10)
#   SIPP_RATE            calls/sec per device (default: 1)
#   SIPP_STAGGER         seconds between process starts (default: 0.2)
#   SIPP_PASSWORD_PREFIX password prefix (default: Pwd#)
#   SIPP_OUT_DIR         output directory (default: /tmp/opencc-sipp-fleet)
#   SIPP_RTP_PORT_BASE   first RTP port base (default: 20000)
#   SIPP_RTP_PORT_SPAN   RTP ports per device (default: 20)
#   SIPP_ANSWER_DEST     destination for answered calls (default: 91234)
#   SIPP_REJECT_DEST     destination for rejected calls (default: 92234)
#   SIPP_REJECT_EVERY    one reject every N calls (default: 5 => 80/20)
set -euo pipefail

cd "$(dirname "$0")/.."

SIPP_BIN="${SIPP_BIN:-sipp}"
SIPP_TARGET="${SIPP_TARGET:-192.168.9.199:5060}"
SIPP_LOCAL_IP="${SIPP_LOCAL_IP:-192.168.6.76}"
SIPP_DEVICE_START="${SIPP_DEVICE_START:-18100}"
SIPP_DEVICE_COUNT="${SIPP_DEVICE_COUNT:-50}"
SIPP_DEVICE_PORT="${SIPP_DEVICE_PORT:-5100}"
SIPP_CALLS="${SIPP_CALLS:-10}"
SIPP_RATE="${SIPP_RATE:-1}"
SIPP_STAGGER="${SIPP_STAGGER:-0.2}"
SIPP_PASSWORD_PREFIX="${SIPP_PASSWORD_PREFIX:-Pwd#}"
SIPP_OUT_DIR="${SIPP_OUT_DIR:-/tmp/opencc-sipp-fleet}"
SIPP_RTP_PORT_BASE="${SIPP_RTP_PORT_BASE:-20000}"
SIPP_RTP_PORT_SPAN="${SIPP_RTP_PORT_SPAN:-20}"
SIPP_ANSWER_DEST="${SIPP_ANSWER_DEST:-91234}"
SIPP_REJECT_DEST="${SIPP_REJECT_DEST:-92234}"
SIPP_REJECT_EVERY="${SIPP_REJECT_EVERY:-5}"

mkdir -p "$SIPP_OUT_DIR"
rm -f "$SIPP_OUT_DIR"/b-*.csv "$SIPP_OUT_DIR"/b-*-err.log "$SIPP_OUT_DIR"/b-*.log

echo "fleet: target=$SIPP_TARGET local=$SIPP_LOCAL_IP start=$SIPP_DEVICE_START count=$SIPP_DEVICE_COUNT calls=$SIPP_CALLS rate=$SIPP_RATE"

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
  password="${SIPP_PASSWORD_PREFIX}${number}"
  rtp_min=$((SIPP_RTP_PORT_BASE + i * SIPP_RTP_PORT_SPAN))
  rtp_max=$((rtp_min + SIPP_RTP_PORT_SPAN - 1))
  decision_file="$SIPP_OUT_DIR/decisions-$number.csv"
  printf 'SEQUENTIAL\n' >"$decision_file"
  for ((j = 0; j < SIPP_CALLS; j++)); do
    if (((j + i) % SIPP_REJECT_EVERY == 0)); then
      printf '%s\n' "$SIPP_REJECT_DEST" >>"$decision_file"
    else
      printf '%s\n' "$SIPP_ANSWER_DEST" >>"$decision_file"
    fi
  done
  log="$SIPP_OUT_DIR/b-$number.log"
  "$SIPP_BIN" \
    -sf test/sipp/device-uac.xml -inf "$decision_file" "$SIPP_TARGET" \
    -i "$SIPP_LOCAL_IP" -p "$port" \
    -s "$number" -au "$number" -ap "$password" \
    -m "$SIPP_CALLS" -l 1 -r "$SIPP_RATE" \
    -min_rtp_port "$rtp_min" -max_rtp_port "$rtp_max" \
    -rtp_echo \
    -trace_stat -stf "$SIPP_OUT_DIR/b-$number.csv" \
    -trace_err -error_file "$SIPP_OUT_DIR/b-$number-err.log" \
    >"$log" 2>&1 &
  pids+=("$!")
  sleep "$SIPP_STAGGER"
done

failed_processes=0
for pid in "${pids[@]}"; do
  if ! wait "$pid"; then
    failed_processes=$((failed_processes + 1))
  fi
done

answered=0
rejected=0
completed=0
for file in "$SIPP_OUT_DIR"/b-*.csv; do
  [[ -f "$file" ]] || continue
  header=$(head -n 1 "$file")
  answered_col=$(printf '%s' "$header" | tr ';' '\n' | grep -n '^answered(C)$' | cut -d: -f1)
  rejected_col=$(printf '%s' "$header" | tr ';' '\n' | grep -n '^rejected(C)$' | cut -d: -f1)
  success_col=$(printf '%s' "$header" | tr ';' '\n' | grep -n '^SuccessfulCall(C)$' | cut -d: -f1)
  [[ -n "$answered_col" && -n "$rejected_col" ]] || continue
  line=$(tail -n 1 "$file")
  answered=$((answered + $(printf '%s' "$line" | awk -F';' -v col="$answered_col" '{print $col}')))
  rejected=$((rejected + $(printf '%s' "$line" | awk -F';' -v col="$rejected_col" '{print $col}')))
  completed=$((completed + $(printf '%s' "$line" | awk -F';' -v col="$success_col" '{print $col}')))
done

echo "fleet done: processes_failed=$failed_processes completed=$completed answered=$answered rejected=$rejected"

# Non-zero only for process failures; individual 486 calls are expected.
exit "$failed_processes"
