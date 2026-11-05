<#
.SYNOPSIS
  Prepares the kind cluster for the experiments.

.DESCRIPTION
  1. Labels the worker nodes: thesis-worker=true and thesis-node=worker1..N
     (sorted by node name; aliases used by the scenarios and netem.py).
  2. Removes the runtime objects of the pilot implementation (old scheduler,
     old latency-collector, pinned service-a/b/c, test Pods), unless -KeepPilot.
  3. Deploys namespace, collector, latency agents, app graph, NetworkAware
     scheduler and redeployment controller (MODE=observe) and waits for them.

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File scripts\setup-cluster.ps1
#>
param([switch]$KeepPilot)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot
$Deploy = Join-Path $Root "deploy"

function kc { kubectl @args; if ($LASTEXITCODE -ne 0) { throw "kubectl $args failed" } }

Write-Host "==> Labelling worker nodes"
$names = (kubectl get nodes -l '!node-role.kubernetes.io/control-plane' -o jsonpath='{.items[*].metadata.name}') -split '\s+' |
    Where-Object { $_ } | Sort-Object
if ($names.Count -lt 3) { Write-Warning "Expected 3 worker nodes, found $($names.Count)" }
$i = 1
foreach ($n in $names) {
    kc label node $n thesis-worker=true "thesis-node=worker$i" --overwrite
    $i++
}

if (-not $KeepPilot) {
    Write-Host "==> Removing pilot runtime objects (if present)"
    kubectl delete deployment thesis-scheduler -n kube-system --ignore-not-found
    kubectl delete configmap thesis-scheduler-config -n kube-system --ignore-not-found
    kubectl delete serviceaccount thesis-scheduler -n kube-system --ignore-not-found
    kubectl delete clusterrolebinding thesis-scheduler-as-kube-scheduler thesis-scheduler-as-volume-scheduler --ignore-not-found
    kubectl delete rolebinding thesis-scheduler-extension-apiserver-authentication-reader -n kube-system --ignore-not-found
    kubectl delete clusterrolebinding latency-agent-node-reader --ignore-not-found
    kubectl delete clusterrole latency-agent-node-reader --ignore-not-found
    kubectl delete deployment,service latency-collector -n thesis --ignore-not-found
    kubectl delete deployment service-a service-b service-c -n thesis --ignore-not-found
    kubectl delete pod network-score-test fixed-score-test -n thesis --ignore-not-found
    kubectl delete configmap latency-agent-config -n thesis --ignore-not-found
}

Write-Host "==> Deploying the environment"
foreach ($f in "00-namespace.yaml", "collector.yaml", "latency-agent.yaml", "appgraph.yaml", "scheduler.yaml", "rescheduler.yaml") {
    kc apply -f (Join-Path $Deploy $f)
}
kc rollout status deployment/collector -n thesis --timeout=180s
kc rollout status daemonset/latency-agent -n thesis --timeout=180s
kc rollout status deployment/netaware-scheduler -n kube-system --timeout=180s
kc rollout status deployment/netaware-rescheduler -n thesis --timeout=180s

Write-Host ""
Write-Host "Environment ready. Check RTT windows with:"
Write-Host "  kubectl get --raw /api/v1/namespaces/thesis/services/collector:8000/proxy/stats"
Write-Host "Install per-path shaping with:"
Write-Host "  python experiments\netem.py setup"
