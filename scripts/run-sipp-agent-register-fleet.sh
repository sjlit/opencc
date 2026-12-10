#!/usr/bin/env bash
# Register the 50 agent devices once. The registration stays valid for one
# hour, so the UAS fleet can then bind the same ports and receive ACD calls.
#
# Optional:
#   SIPP_BIN             sipp binary (default: sipp)
#   SIPP_TARGET          FreeSWITCH address (default: 192.168.9.199:5060)
#   SIPP_LOCAL_IP        local address (default: 192.168.6.76)
#   SIPP_DEVICE_START    first device number (default: 18100)
#   SIPP_DEVICE_COUNT    number of devices (default: 50)
#   SIPP_DEVICE_PORT     first local port (default: 5100)
#   SIPP_PASSWORD_PREFIX password prefix (default: Pwd#)
set -euo pipefail

cd "$(dirname "$0")/.."

SIPP_BIN="${SIPP_BIN:-sipp}"
SIPP_TARGET="${SIPP_TARGET:-192.168.9.199:5060}"
SIPP_LOCAL_IP="${SIPP_LOCAL_IP:-192.168.6.76}"
SIPP_DEVICE_START="${SIPP_DEVICE_START:-18100}"
SIPP_DEVICE_COUNT="${SIPP_DEVICE_COUNT:-50}"
SIPP_DEVICE_PORT="${SIPP_DEVICE_PORT:-5100}"
SIPP_PASSWORD_PREFIX="${SIPP_PASSWORD_PREFIX:-Pwd#}"

pids=()
for ((i = 0; i < SIPP_DEVICE_COUNT; i++)); do
  number=$((SIPP_DEVICE_START + i))
  port=$((SIPP_DEVICE_PORT + i))
  password="${SIPP_PASSWORD_PREFIX}${number}"
  "$SIPP_BIN" \
    -sf test/sipp/agent-register.xml "$SIPP_TARGET" \
    -i "$SIPP_LOCAL_IP" -p "$port" \
    -s "$number" -au "$number" -ap "$password" \
    -m 1 -l 1 -r 1 \
    -trace_err -error_file "/tmp/opencc-sipp-register-$number.err" \
    >"/tmp/opencc-sipp-register-$number.log" 2>&1 &
  pids+=("$!")
  sleep 0.05
done

failed=0
for pid in "${pids[@]}"; do
  if ! wait "$pid"; then
    failed=$((failed + 1))
  fi
done
echo "agent register done: failed=$failed"
exit "$failed"
