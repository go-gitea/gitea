#!/usr/bin/env bash
set -euo pipefail

# Run a compiled *.test binary. When TEST_SHARD is set, enumerate top-level
# tests via -test.list and run only the shard's slice; TestMain skips
# environment setup in -test.list mode. Without TEST_SHARD, runs the binary
# directly.

BINARY=${1:?usage: $0 BINARY}

# TEST_PROCESSES runs that many shards at once, each with its own database and temp directory
if [ -n "${TEST_PROCESSES:-}" ]; then
  WORK_DIR=$(mktemp -d)
  trap 'jobs -pr | xargs kill -KILL 2>/dev/null || true; rm -rf "$WORK_DIR"' EXIT # KILL because Gitea's graceful shutdown can hang
  export TEST_TOTAL_SHARDS=$TEST_PROCESSES
  PIDS=()
  for ((i = 1; i <= TEST_PROCESSES; i++)); do
    TEST_PROCESSES='' TEST_SHARD=$i TMPDIR=$(mktemp -d "$WORK_DIR/XXX") "$0" "$BINARY" 2>&1 | sed -u "s/^/[$i] /" &
    PIDS+=($!)
  done
  STATUS=0
  for pid in "${PIDS[@]}"; do wait "$pid" || STATUS=1; done
  exit "$STATUS"
fi

if [ -z "${TEST_SHARD:-}" ]; then
  exec "$BINARY"
fi

if ! [[ "${TEST_TOTAL_SHARDS:-}" =~ ^[1-9][0-9]*$ ]]; then
  echo "TEST_TOTAL_SHARDS must be a positive integer, got: ${TEST_TOTAL_SHARDS:-}" >&2
  exit 2
fi
if ! [[ "$TEST_SHARD" =~ ^[1-9][0-9]*$ ]] || [ "$TEST_SHARD" -gt "$TEST_TOTAL_SHARDS" ]; then
  echo "TEST_SHARD must be in [1, $TEST_TOTAL_SHARDS], got: $TEST_SHARD" >&2
  exit 2
fi

# slowest tests first, each to the least loaded shard, an unlisted test counts as 0.4 seconds
NAMES=$("$BINARY" -test.list='^Test' |
  awk 'NR == FNR { seconds[$1] = $2; next } { print ($1 in seconds ? seconds[$1] : 0.4), $1 }' "$(dirname "$0")/../tests/integration/slow-tests.txt" - |
  LC_ALL=C sort -k1,1nr -k2,2 |
  awk -v shard="$TEST_SHARD" -v total="$TEST_TOTAL_SHARDS" '{
    slot = 1
    for (i = 2; i <= total; i++) if (load[i] < load[slot]) slot = i
    load[slot] += $1
    if (slot == shard) print $2
  }')
if [ -z "$NAMES" ]; then
  echo "shard $TEST_SHARD/$TEST_TOTAL_SHARDS has no tests assigned" >&2
  exit 1
fi
PATTERN=$(echo "$NAMES" | paste -sd '|' -)
echo "Running shard $TEST_SHARD/$TEST_TOTAL_SHARDS ($(echo "$NAMES" | wc -l | tr -d ' ') tests)"
exec "$BINARY" -test.run "^($PATTERN)\$"
