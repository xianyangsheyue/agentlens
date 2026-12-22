# Stage 3 Deterministic Replay Fidelity Verification Script (Windows PowerShell)
$ErrorActionPreference = "Stop"

$repoRoot = Split-Path -Parent $PSScriptRoot
Set-Location $repoRoot

$bin = Join-Path $repoRoot "bin\agentlens.exe"
go build -o $bin .\cmd\agentlens
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

$tmpStore = Join-Path $repoRoot ".agentlens\verify_replay_store.json"
if (Test-Path $tmpStore) { Remove-Item $tmpStore -Force }

Write-Output "[1/4] Recording normal trace (tr_001)..."
& $bin record --case normal --trace-id tr_001 --dsn local --store-file $tmpStore
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Output "[2/4] Recording injected trace (tr_002)..."
& $bin record --case injected --trace-id tr_002 --dsn local --store-file $tmpStore
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Output "[3/4] Running offline deterministic replay on tr_001..."
$r1 = & $bin replay --trace tr_001 --deterministic --dsn local --store-file $tmpStore --json | ConvertFrom-Json
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Output "[4/4] Running offline deterministic replay on tr_002..."
$r2 = & $bin replay --trace tr_002 --deterministic --dsn local --store-file $tmpStore --json | ConvertFrom-Json
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

$avgFidelity = ($r1.replay_fidelity + $r2.replay_fidelity) / 2.0
Write-Output ""
Write-Output "=== Replay Fidelity Verification Summary ==="
Write-Output ("tr_001 (normal)   : steps={0}/{1} seq={2} params={3} sources={4} writes={5} fidelity={6}%" -f $r1.matched_steps, $r1.total_steps, $r1.step_sequence_match, $r1.params_match, $r1.param_sources_match, $r1.write_effect_match, $r1.replay_fidelity)
Write-Output ("tr_002 (injected) : steps={0}/{1} seq={2} params={3} sources={4} writes={5} fidelity={6}%" -f $r2.matched_steps, $r2.total_steps, $r2.step_sequence_match, $r2.params_match, $r2.param_sources_match, $r2.write_effect_match, $r2.replay_fidelity)

if ($avgFidelity -eq 100) {
    Write-Output "replay_fidelity = 100%"
    exit 0
} else {
    Write-Output ("replay_fidelity = {0:N2}%" -f $avgFidelity)
    exit 1
}
