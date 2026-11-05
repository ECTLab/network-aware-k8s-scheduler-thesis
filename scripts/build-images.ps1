<#
.SYNOPSIS
  Builds all images of the thesis environment.

.DESCRIPTION
  Go components are cross-compiled on the host (GOOS=linux, CGO disabled),
  using the local module cache, and packaged FROM scratch, so these builds
  need no registry access. The collector uses only the Python standard
  library (no PyPI); the latency agent installs iputils-ping with apt.
  Both use the local python:3.12-slim image. Docker Desktop's kind nodes
  pull local images through its registry mirror, so the manifests use
  imagePullPolicy: Always and a restarted Pod picks up a rebuilt image.

  Images:
    thesis-netaware:1.0        NetworkAware scheduler + redeployment controller
    thesis-microservice:1.0    experimental microservice + load generator
    thesis-collector:1.0       collector
    thesis-latency-agent:2.0   latency agent

.PARAMETER KindLoad
  Also run "kind load docker-image" (only needed if the cluster nodes do not
  share the Docker image store, e.g. a plain kind cluster).

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File scripts\build-images.ps1
#>
param(
    [switch]$KindLoad,
    [string]$KindCluster = "desktop"
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot

function Invoke-Checked([string]$What, [scriptblock]$Block) {
    Write-Host "==> $What"
    & $Block
    if ($LASTEXITCODE -ne 0) { throw "$What failed (exit $LASTEXITCODE)" }
}

$env:GOOS = "linux"; $env:GOARCH = "amd64"; $env:CGO_ENABLED = "0"
try {
    Push-Location (Join-Path $Root "netaware")
    Invoke-Checked "go build netaware-scheduler"   { go build -trimpath -o bin/netaware-scheduler ./cmd/scheduler }
    Invoke-Checked "go build netaware-rescheduler" { go build -trimpath -o bin/netaware-rescheduler ./cmd/rescheduler }
    Pop-Location
    Push-Location (Join-Path $Root "microservices")
    Invoke-Checked "go build service" { go build -trimpath -o bin/service ./cmd/service }
    Invoke-Checked "go build loadgen" { go build -trimpath -o bin/loadgen ./cmd/loadgen }
    Pop-Location
}
finally {
    Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue
}

$images = @(
    @{ Tag = "thesis-netaware:1.0";      Dir = "netaware" },
    @{ Tag = "thesis-microservice:1.0";  Dir = "microservices" },
    @{ Tag = "thesis-collector:1.0";     Dir = "collector" },
    @{ Tag = "thesis-latency-agent:2.0"; Dir = "latency-agent" }
)
foreach ($img in $images) {
    $dir = Join-Path $Root $img.Dir
    Invoke-Checked "docker build $($img.Tag)" { docker build -t $img.Tag $dir }
}
if ($KindLoad) {
    foreach ($img in $images) {
        Invoke-Checked "kind load $($img.Tag)" { kind load docker-image $img.Tag --name $KindCluster }
    }
}
Write-Host "All images built."
