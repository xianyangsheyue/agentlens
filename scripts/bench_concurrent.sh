#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$REPO_ROOT"

RUST_BIN="$REPO_ROOT/rules-engine/target/release/agentlens-rules-engine"
if [ ! -x "$RUST_BIN" ]; then
  cargo build --release --manifest-path rules-engine/Cargo.toml
fi

TRACES_FILE="$REPO_ROOT/evals/datasets/controlled_100/traces.json"
if [ ! -f "$TRACES_FILE" ]; then
  go run ./cmd/agentlens eval --rules-bin "$RUST_BIN" >/dev/null
fi

echo "=== Rust Concurrent Replay Benchmark (100 traces, concurrency 1 / 8 / 32) ==="
for c in 1 8 32; do
  echo "--- concurrency=$c ---"
  "$RUST_BIN" replay-batch --input "$TRACES_FILE" --concurrency "$c" --queue-size 16
done
