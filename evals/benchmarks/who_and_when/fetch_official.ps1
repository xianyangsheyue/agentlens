# Fetches official Who&When (Kevin355/Who_and_When) dataset files into official_raw/
# Requires internet access and git (or huggingface-cli / python datasets).
$ErrorActionPreference = "Stop"

$targetDir = Join-Path $PSScriptRoot "official_raw"
New-Item -ItemType Directory -Force -Path $targetDir | Out-Null

Write-Output "Cloning official Who&When dataset repository (Kevin355/Who_and_When)..."
$tmpRepo = Join-Path $PSScriptRoot "_hf_repo"
if (Test-Path $tmpRepo) { Remove-Item -Recurse -Force $tmpRepo }

git clone --depth 1 https://huggingface.co/datasets/Kevin355/Who_and_When $tmpRepo
if ($LASTEXITCODE -ne 0) {
    Write-Error "Clone failed. You can also download JSON logs manually from https://huggingface.co/datasets/Kevin355/Who_and_When into $targetDir"
    exit 1
}

Get-ChildItem -Path $tmpRepo -Recurse -Filter "*.json" | ForEach-Object {
    Copy-Item $_.FullName -Destination (Join-Path $targetDir $_.Name) -Force
}

$count = (Get-ChildItem -Path $targetDir -Filter "*.json").Count
Write-Output "Copied $count official Who&When JSON files into $targetDir"
Write-Output "Run: .\bin\agentlens.exe eval --who-and-when-dir $targetDir"
