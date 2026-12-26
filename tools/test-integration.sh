#!/usr/bin/env bash
set -euo pipefail

# Run a compiled *.test binary. When TEST_SHARD is set, enumerate top-level
# tests via -test.list and run only the shard's slice; TestMain skips
# environment setup in -test.list mode. Without TEST_SHARD, runs the binary
# directly.

BINARY=${1:?usage: $0 BINARY}

# TEST_PROCESSES splits the run or shard into that many shards at once, each with its own database and temp directory
if [ -n "${TEST_PROCESSES:-}" ]; then
  WORK_DIR=$(mktemp -d)
  trap 'jobs -pr | xargs kill -KILL 2>/dev/null || true; rm -rf "$WORK_DIR"' EXIT # KILL because Gitea's graceful shutdown can hang
  PREVIOUS_SHARDS=$(((${TEST_SHARD:-1} - 1) * TEST_PROCESSES))
  export TEST_TOTAL_SHARDS=$((${TEST_TOTAL_SHARDS:-1} * TEST_PROCESSES))
  PIDS=()
  for ((i = 1; i <= TEST_PROCESSES; i++)); do
    TEST_PROCESSES='' TEST_SHARD=$((PREVIOUS_SHARDS + i)) TEST_DB_SUFFIX=$i TMPDIR=$(mktemp -d "$WORK_DIR/XXX") "$0" "$BINARY" 2>&1 | sed -u "s/^/[$i] /" &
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

NAMES=$("$BINARY" -test.list='^Test' | LC_ALL=C sort -u | awk -v r=$((TEST_SHARD - 1)) -v t="$TEST_TOTAL_SHARDS" '(NR - 1) % t == r')
if [ -z "$NAMES" ]; then
  echo "shard $TEST_SHARD/$TEST_TOTAL_SHARDS has no tests assigned" >&2
  exit 1
fi
PATTERN=$(echo "$NAMES" | paste -sd '|' -)
echo "Running shard $TEST_SHARD/$TEST_TOTAL_SHARDS ($(echo "$NAMES" | wc -l | tr -d ' ') tests)"
exec "$BINARY" -test.run "^($PATTERN)\$"
