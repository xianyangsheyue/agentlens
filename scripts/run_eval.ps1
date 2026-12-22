# Stage 5 Batch Evaluation Script (Windows PowerShell equivalent of `make eval`)
$ErrorActionPreference = "Stop"

$repoRoot = Split-Path -Parent $PSScriptRoot
Set-Location $repoRoot

cargo +stable-x86_64-pc-windows-gnullvm build --offline --manifest-path rules-engine\Cargo.toml
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

go build -o bin\agentlens.exe .\cmd\agentlens
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

.\bin\agentlens.exe eval
exit $LASTEXITCODE
