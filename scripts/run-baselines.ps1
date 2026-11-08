<#
.SYNOPSIS
  Runs the Diktyo and Kinitos baselines after the main campaign.

.DESCRIPTION
  Must be started only after experiments/run_all.py has printed
  "campaign finished": the runner restarts the scheduler and the controller
  for every run with imagePullPolicy Always, so rebuilding thesis-netaware
  or changing deploy/scheduler.yaml during the campaign would change the
  remaining runs.

  Steps:
    1. install deploy/pending/scheduler.yaml (adds the netaware-diktyo profile)
    2. rebuild the images (kinitos controller mode, diktyo estimator)
    3. apply the app graph (maxNetworkCostMs) and the scheduler manifest
    4. python experiments/run_all.py --only base   (15 runs, about 4.4 h)

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File scripts\run-baselines.ps1
#>
param([switch]$SkipBuild)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot
Set-Location $Root

function Invoke-Checked([string]$What, [scriptblock]$Block) {
    Write-Host "==> $What"
    & $Block
    if ($LASTEXITCODE -ne 0) { throw "$What failed (exit $LASTEXITCODE)" }
}

$running = Get-CimInstance Win32_Process -Filter "Name like 'python%'" |
    Where-Object { $_.CommandLine -match "run_all.py|run_experiment.py" }
if ($running) {
    throw "the experiment campaign is still running (PID $($running.ProcessId -join ', ')); wait for 'campaign finished'"
}

$pending = Join-Path $Root "deploy\pending\scheduler.yaml"
if (Test-Path $pending) {
    Write-Host "==> installing deploy\pending\scheduler.yaml"
    Copy-Item $pending (Join-Path $Root "deploy\scheduler.yaml") -Force
    Remove-Item $pending
}

Push-Location (Join-Path $Root "netaware")
Invoke-Checked "go test" { go test ./... }
Pop-Location

if (-not $SkipBuild) {
    Invoke-Checked "build images" { powershell -ExecutionPolicy Bypass -File (Join-Path $Root "scripts\build-images.ps1") }
}

Invoke-Checked "apply app graph" { kubectl apply -f (Join-Path $Root "deploy\appgraph.yaml") }
Invoke-Checked "apply scheduler" { kubectl apply -f (Join-Path $Root "deploy\scheduler.yaml") }
Invoke-Checked "restart scheduler" { kubectl rollout restart deployment/netaware-scheduler -n kube-system }
Invoke-Checked "scheduler ready" { kubectl rollout status deployment/netaware-scheduler -n kube-system --timeout=180s }

Invoke-Checked "baseline runs" { python experiments\run_all.py --only base }
