# Stage 6 Concurrent Replay Stress Benchmark (100 traces, concurrency 1 / 8 / 32)
$ErrorActionPreference = "Stop"

$repoRoot = Split-Path -Parent $PSScriptRoot
Set-Location $repoRoot

$rustBin = Join-Path $repoRoot "rules-engine\target\release\agentlens-rules-engine.exe"
if (-not (Test-Path $rustBin)) {
    Write-Output "Building Rust concurrent replay kernel (release profile)..."
    cargo +stable-x86_64-pc-windows-gnullvm build --release --offline --manifest-path rules-engine\Cargo.toml
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}

$tracesFile = Join-Path $repoRoot "evals\datasets\controlled_100\traces.json"
if (-not (Test-Path $tracesFile)) {
    Write-Output "Generating 100-trace corpus..."
    go run .\cmd\agentlens eval --rules-bin $rustBin | Out-Null
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}

$results = @()
Write-Output "=== Rust Concurrent Replay Benchmark (100 traces, tokio + JoinSet + Semaphore + bounded mpsc) ==="
Write-Output ("{0,-12} {1,-10} {2,-12} {3,-18} {4,-10} {5,-10} {6,-12}" -f "Concurrency", "Processed", "OutOfOrder", "Throughput(tr/s)", "P50(ms)", "P95(ms)", "Elapsed(ms)")
Write-Output ("-" * 88)

foreach ($c in @(1, 8, 32)) {
    $raw = & $rustBin replay-batch --input $tracesFile --concurrency $c --queue-size 16
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    $r = $raw | ConvertFrom-Json
    $results += $r
    Write-Output ("{0,-12} {1,-10} {2,-12} {3,-18} {4,-10} {5,-10} {6,-12}" -f $r.concurrency, $r.processed_traces, $r.out_of_order_steps, $r.throughput_traces_per_sec, $r.p50_latency_ms, $r.p95_latency_ms, $r.total_elapsed_ms)
    if ($r.out_of_order_steps -ne 0) {
        Write-Error "FAIL: detected out_of_order_steps=$($r.out_of_order_steps) at concurrency=$c"
        exit 1
    }
}

$outFile = Join-Path $repoRoot "evals\results\concurrent_bench.json"
New-Item -ItemType Directory -Force -Path (Split-Path -Parent $outFile) | Out-Null
$results | ConvertTo-Json -Depth 6 | Set-Content -Path $outFile -Encoding UTF8
Write-Output ""
Write-Output "Saved benchmark report -> $outFile (all concurrency levels: out_of_order_steps = 0)"
