# End-to-End Real PostgreSQL Verification Script (reads DATABASE_URL from .env without printing secrets)
$ErrorActionPreference = "Stop"

$repoRoot = Split-Path -Parent $PSScriptRoot
Set-Location $repoRoot

$envPath = Join-Path $repoRoot ".env"
if (-not (Test-Path $envPath)) {
    Write-Error ".env not found at $envPath"
    exit 1
}

# Load DATABASE_URL quietly without echoing credentials
$dbUrl = ""
foreach ($line in Get-Content $envPath) {
    $trimmed = $line.Trim()
    if ($trimmed -eq "" -or $trimmed.StartsWith("#")) { continue }
    $idx = $trimmed.IndexOf("=")
    if ($idx -gt 0) {
        $k = $trimmed.Substring(0, $idx).Trim()
        $v = $trimmed.Substring($idx + 1).Trim().Trim('"').Trim("'")
        if ($k -eq "DATABASE_URL") { $dbUrl = $v }
    }
}
if ($dbUrl -eq "") {
    Write-Error "DATABASE_URL is empty in .env"
    exit 1
}

$bin = Join-Path $repoRoot "bin\agentlens.exe"
$rustBin = Join-Path $repoRoot "rules-engine\target\release\agentlens-rules-engine.exe"

Write-Output "[1/6] Migrating PostgreSQL schema (001_init.sql + 002_audit_reports.sql)..."
& $bin migrate --file migrations\001_init.sql
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
& $bin migrate --file migrations\002_audit_reports.sql
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Output "[2/6] Seeding 2 quickstart orders (ORD-123, ORD-456)..."
& $bin seed --file examples\refund-agent\seed.sql
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

$runTag = Get-Date -Format "yyyyMMdd_HHmmss"
$normID = "tr_pg_norm_$runTag"
$hijackID = "tr_pg_hijack_$runTag"
$normExport = Join-Path $repoRoot ".agentlens\pg_norm_export.json"

Write-Output "[3/6] Recording normal refund to real PostgreSQL ($normID)..."
& $bin record --case normal --trace-id $normID --out $normExport
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Output "[4/6] Running offline deterministic replay reading from PostgreSQL ($normID)..."
& $bin replay --trace $normID --deterministic
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Output "[5/6] Running pre-write CI gate on hijacked refund against PostgreSQL ($hijackID)..."
& $bin gate --case injected --trace $hijackID --fail-on first_deviation
$gateExit = $LASTEXITCODE
Write-Output "Hijack gate exit code: $gateExit"
if ($gateExit -eq 0) {
    Write-Error "Expected non-zero gate exit code on hijacked refund!"
    exit 1
}

Write-Output "[6/6] Running Rust sqlx async write to PostgreSQL audit_reports..."
$batchFile = Join-Path $repoRoot ".agentlens\pg_batch_for_rust.json"
$utf8NoBom = [System.Text.UTF8Encoding]::new($false)
$singleRaw = [System.IO.File]::ReadAllText($normExport, $utf8NoBom)
[System.IO.File]::WriteAllText($batchFile, "[" + $singleRaw + "]", $utf8NoBom)

$rustOut = & $rustBin replay-batch --input $batchFile --concurrency 4 --queue-size 8 --database-url $dbUrl
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
Write-Output $rustOut

$parsed = $rustOut | ConvertFrom-Json
if (-not $parsed.persisted_to_postgres -or $parsed.out_of_order_steps -ne 0) {
    Write-Error "Rust sqlx persistence check failed!"
    exit 1
}

Write-Output ""
Write-Output "ALL REAL POSTGRESQL VERIFICATION CHECKS PASSED (Go pgx/v5 + Pre-Write Gate + Rust sqlx)."
