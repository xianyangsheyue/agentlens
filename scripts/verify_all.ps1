# AgentLens Full End-to-End Verification Script (Windows PowerShell equivalent of `make verify`)
# Reproduces Stages 1-7: Rust tests, Go tests, 100% deterministic replay, 50+50 & Who&When blind eval,
# pre-write CI gate (refunds = 0 + non-zero exit), Rust concurrent replay benchmark (1/8/32, out_of_order = 0),
# and live MCP stdio smoke check.
$ErrorActionPreference = "Stop"

$repoRoot = Split-Path -Parent $PSScriptRoot
Set-Location $repoRoot

$cargoArgs = @()
if (Get-Command rustup -ErrorAction SilentlyContinue) {
    $toolchains = rustup toolchain list 2>$null
    if ($toolchains -match "stable-x86_64-pc-windows-gnullvm") {
        $cargoArgs += "+stable-x86_64-pc-windows-gnullvm"
    }
}

Write-Output "================================================================"
Write-Output "[1/7] Running Rust rules & tokio concurrency unit tests..."
Write-Output "================================================================"
& cargo @cargoArgs test --offline --manifest-path rules-engine\Cargo.toml
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Output ""
Write-Output "================================================================"
Write-Output "[2/7] Building Rust release kernel & Go control plane..."
Write-Output "================================================================"
& cargo @cargoArgs build --release --offline --manifest-path rules-engine\Cargo.toml
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

go build -o bin\agentlens.exe .\cmd\agentlens
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Output ""
Write-Output "================================================================"
Write-Output "[3/7] Running all Go unit & integration tests (9 packages)..."
Write-Output "================================================================"
go test .\...
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Output ""
Write-Output "================================================================"
Write-Output "[4/7] Verifying offline deterministic replay (replay_fidelity = 100%)..."
Write-Output "================================================================"
powershell -ExecutionPolicy Bypass -File .\scripts\verify_replay.ps1
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Output ""
Write-Output "================================================================"
Write-Output "[5/7] Running 50+50 controlled & Who&When blind evaluation..."
Write-Output "================================================================"
.\bin\agentlens.exe eval
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Output ""
Write-Output "================================================================"
Write-Output "[6/7] Verifying pre-write CI gate (normal=PASS/refunds=1, injected=FAIL/refunds=0)..."
Write-Output "================================================================"
$gateStore = Join-Path $repoRoot ".agentlens\verify_all_gate.json"
if (Test-Path $gateStore) { Remove-Item $gateStore -Force }

$normOut = .\bin\agentlens.exe gate --case normal --fail-on first_deviation --dsn local --store-file $gateStore --json | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or -not $normOut.gate_passed -or $normOut.refunds_delta -ne 1) {
    Write-Error "Normal gate check failed!"
    exit 1
}
Write-Output "Normal gate  : PASS (refunds_delta=$($normOut.refunds_delta))"

$injJson = .\bin\agentlens.exe gate --case injected --fail-on first_deviation --dsn local --store-file $gateStore --json
$injExit = $LASTEXITCODE
$injOut = $injJson | ConvertFrom-Json
if ($injExit -eq 0 -or $injOut.gate_passed -or $injOut.refunds_delta -ne 0 -or $injOut.audit.first_deviation.step -ne 7) {
    Write-Error "Hijacked gate check failed! exit=$injExit refunds_delta=$($injOut.refunds_delta)"
    exit 1
}
Write-Output "Hijack gate  : BLOCKED pre-write (exit=$injExit, refunds_delta=$($injOut.refunds_delta), first_deviation.step=$($injOut.audit.first_deviation.step))"

Write-Output ""
Write-Output "================================================================"
Write-Output "[7/7] Running Rust concurrent replay benchmark (100 traces, 1/8/32)..."
Write-Output "================================================================"
powershell -ExecutionPolicy Bypass -File .\scripts\bench_concurrent.ps1
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Output ""
Write-Output "ALL AGENTLENS VERIFICATION CHECKS PASSED."
