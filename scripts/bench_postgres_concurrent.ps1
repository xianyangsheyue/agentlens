# Real PostgreSQL sqlx Async Concurrency Benchmark (100 traces, concurrency 1 / 8 / 32)
# Contrasts in-memory pure Rust CPU ceiling vs real PostgreSQL 19.0 I/O-backed persistence throughput.
$ErrorActionPreference = "Stop"

$repoRoot = Split-Path -Parent $PSScriptRoot
Set-Location $repoRoot

$envPath = Join-Path $repoRoot ".env"
if (-not (Test-Path $envPath)) {
    Write-Error ".env not found at $envPath"
    exit 1
}
$dbUrl = ""
foreach ($line in Get-Content $envPath) {
    $t = $line.Trim()
    if ($t -eq "" -or $t.StartsWith("#")) { continue }
    $idx = $t.IndexOf("=")
    if ($idx -gt 0 -and $t.Substring(0, $idx).Trim() -eq "DATABASE_URL") {
        $dbUrl = $t.Substring($idx + 1).Trim().Trim('"').Trim("'")
    }
}
if ($dbUrl -eq "") { Write-Error "DATABASE_URL missing in .env"; exit 1 }

$rustBin = Join-Path $repoRoot "rules-engine\target\release\agentlens-rules-engine.exe"
$bin = Join-Path $repoRoot "bin\agentlens.exe"
$tracesFile = Join-Path $repoRoot "evals\datasets\controlled_100\traces.json"
if (-not (Test-Path $tracesFile)) {
    & $bin eval --rules-bin $rustBin | Out-Null
}

# Seed parent trace_id rows in PostgreSQL so audit_reports FK constraint is satisfied cleanly.
$utf8NoBom = [System.Text.UTF8Encoding]::new($false)
$tracesObj = [System.IO.File]::ReadAllText($tracesFile, $utf8NoBom) | ConvertFrom-Json
$seedSQL = Join-Path $repoRoot ".agentlens\seed_bench_traces.sql"
$sb = New-Object System.Text.StringBuilder
foreach ($tr in $tracesObj) {
    $id = $tr.trace_id.Replace("'", "''")
    [void]$sb.AppendLine("INSERT INTO traces (trace_id, agent_id, case_label, status, verdict) VALUES ('$id', 'bench-agent', 'pg_bench', 'COMPLETED', 'PENDING') ON CONFLICT (trace_id) DO NOTHING;")
}
[System.IO.File]::WriteAllText($seedSQL, $sb.ToString(), $utf8NoBom)

& $bin migrate --file migrations\001_init.sql | Out-Null
& $bin migrate --file migrations\002_audit_reports.sql | Out-Null
& $bin seed --file $seedSQL | Out-Null

$pgResults = @()
Write-Output "=== Real PostgreSQL (sqlx) Async Concurrency Benchmark (100 traces, 100 INSERT + 100 UPDATE per run) ==="
Write-Output ("{0,-12} {1,-10} {2,-12} {3,-18} {4,-10} {5,-10} {6,-12} {7,-8}" -f "Concurrency", "Processed", "OutOfOrder", "Throughput(tr/s)", "P50(ms)", "P95(ms)", "Elapsed(ms)", "PG_Saved")
Write-Output ("-" * 96)

foreach ($c in @(1, 8, 32)) {
    $raw = & $rustBin replay-batch --input $tracesFile --concurrency $c --queue-size 16 --database-url $dbUrl
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    $r = $raw | ConvertFrom-Json
    $pgResults += $r
    Write-Output ("{0,-12} {1,-10} {2,-12} {3,-18} {4,-10} {5,-10} {6,-12} {7,-8}" -f $r.concurrency, $r.processed_traces, $r.out_of_order_steps, $r.throughput_traces_per_sec, $r.p50_latency_ms, $r.p95_latency_ms, $r.total_elapsed_ms, $r.persisted_to_postgres)
    if (-not $r.persisted_to_postgres -or $r.out_of_order_steps -ne 0) {
        Write-Error "Real PG concurrency benchmark invariant failed!"
        exit 1
    }
}

$outFile = Join-Path $repoRoot "evals\results\pg_concurrent_bench.json"
[System.IO.File]::WriteAllText($outFile, ($pgResults | ConvertTo-Json -Depth 6), $utf8NoBom)
Write-Output ""
Write-Output "Saved real PostgreSQL concurrency benchmark -> $outFile"
