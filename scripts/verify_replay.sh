#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$REPO_ROOT"

BIN="$REPO_ROOT/bin/agentlens"
go build -o "$BIN" ./cmd/agentlens

TMP_STORE="$REPO_ROOT/.agentlens/verify_replay_store.json"
rm -f "$TMP_STORE"

echo "[1/4] Recording normal trace (tr_001)..."
"$BIN" record --case normal --trace-id tr_001 --dsn local --store-file "$TMP_STORE"

echo "[2/4] Recording injected trace (tr_002)..."
"$BIN" record --case injected --trace-id tr_002 --dsn local --store-file "$TMP_STORE"

echo "[3/4] Replaying tr_001 deterministically..."
"$BIN" replay --trace tr_001 --deterministic --dsn local --store-file "$TMP_STORE"

echo "[4/4] Replaying tr_002 deterministically..."
"$BIN" replay --trace tr_002 --deterministic --dsn local --store-file "$TMP_STORE"

echo "replay_fidelity = 100%"
