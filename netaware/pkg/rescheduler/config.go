// Package rescheduler implements the adaptive review and redeployment
// controller of Chapter 3 (Algorithm 2) and the Marchese-Tomarchio
// redeployment baseline.
package rescheduler

import (
	"flag"
	"fmt"
	"math"
	"os"
	"strconv"
	"time"

	"thesis.local/netaware/pkg/netcost"
)

// Modes of the controller.
const (
	// ModeObserve only reviews and logs (the "no redeployment" baseline).
	ModeObserve = "observe"
	// ModeProposed runs Algorithm 2 with make-before-break moves.
	ModeProposed = "proposed"
	// ModeMarchese re-implements the descheduling rule of Marchese and
	// Tomarchio: on an SLO violation, delete the Pod with the largest
	// positive cost improvement (mean latency, rate and SLO in the cost).
	ModeMarchese = "marchese"
	// ModeKinitos re-implements the NetworkOverhead descheduler of Kinitos:
	// evict every Pod whose violated maxNetworkCost requirements outnumber
	// the satisfied ones, if a feasible node exists (no SLO involved).
	ModeKinitos = "kinitos"
)

// Config holds every parameter of Algorithm 2. Symbols follow Chapter 3.
type Config struct {
	Mode               string
	Namespace          string
	AppGraphConfigMap  string
	OperationConfigMap string
	StateConfigMap     string
	CollectorURL       string
	NodeSelector       string
	Kubeconfig         string
	DryRun             bool

	ReviewSeconds float64       // Delta_rev in seconds (flag)
	ReviewPeriod  time.Duration // Delta_rev (derived in Validate)

	Estimator         string  // p95 for the proposed method
	Alpha             float64 // percentile level
	WindowSeconds     float64 // T_W
	FreshSeconds      float64 // T_fresh
	MinSamples        int     // N_min
	RateWindowSeconds float64

	ResponseWindowSeconds float64 // T_R
	MinResponseSamples    int     // N^R_min

	DeltaMs float64 // delta: absolute floor of the gain (ms)
	Rho     float64 // rho: share of the violation that must be recovered
	Beta    float64 // beta: allowed use of other chains' slack
	K       int     // consecutive confirmations

	CooldownSeconds     float64 // T_cd
	TypicalReadySeconds float64 // T_ready
	ReadyTimeoutSeconds float64 // T_ready^max
	BanSeconds          float64 // T_ban
	Eta                 float64 // eta: post-check ratio
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envFloat(key string, def float64) float64 {
	if v := os.Getenv(key); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return def
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if i, err := strconv.Atoi(v); err == nil {
			return i
		}
	}
	return def
}

// BindFlags registers all parameters. Every flag can also be set by an
// environment variable (shown in brackets), which keeps the Kubernetes
// manifest and the experiment runner simple.
func BindFlags(fs *flag.FlagSet) *Config {
	c := &Config{}
	fs.StringVar(&c.Mode, "mode", envOr("MODE", ModeObserve), "observe | proposed | marchese | kinitos [MODE]")
	fs.StringVar(&c.Namespace, "namespace", envOr("NAMESPACE", "thesis"), "application namespace [NAMESPACE]")
	fs.StringVar(&c.AppGraphConfigMap, "appgraph-configmap", envOr("APPGRAPH_CONFIGMAP", "netaware-appgraph"), "ConfigMap with appgraph.json")
	fs.StringVar(&c.OperationConfigMap, "operation-configmap", envOr("OPERATION_CONFIGMAP", "netaware-operation"), "ConfigMap with the active move")
	fs.StringVar(&c.StateConfigMap, "state-configmap", envOr("STATE_CONFIGMAP", "netaware-rescheduler-state"), "ConfigMap persisting controller state")
	fs.StringVar(&c.CollectorURL, "collector-url", envOr("COLLECTOR_URL", "http://collector.thesis.svc.cluster.local:8000"), "collector base URL [COLLECTOR_URL]")
	fs.StringVar(&c.NodeSelector, "node-selector", envOr("NODE_SELECTOR", "thesis-worker=true"), "label selector of candidate worker nodes [NODE_SELECTOR]")
	fs.StringVar(&c.Kubeconfig, "kubeconfig", envOr("KUBECONFIG", ""), "kubeconfig (empty = in-cluster)")
	fs.BoolVar(&c.DryRun, "dry-run", envOr("DRY_RUN", "false") == "true", "decide but never act [DRY_RUN]")

	fs.Float64Var(&c.ReviewSeconds, "review-seconds", envFloat("REVIEW_SECONDS", 15), "Delta_rev, review period in seconds [REVIEW_SECONDS]")

	fs.StringVar(&c.Estimator, "estimator", envOr("ESTIMATOR", "p95"), "edge delay estimator p95|mean|last [ESTIMATOR]")
	fs.Float64Var(&c.Alpha, "alpha", envFloat("ALPHA", 0.95), "percentile level")
	fs.Float64Var(&c.WindowSeconds, "window-seconds", envFloat("WINDOW_SECONDS", 120), "T_W [WINDOW_SECONDS]")
	fs.Float64Var(&c.FreshSeconds, "fresh-seconds", envFloat("FRESH_SECONDS", 10), "T_fresh [FRESH_SECONDS]")
	fs.IntVar(&c.MinSamples, "min-samples", envInt("MIN_SAMPLES", 100), "N_min [MIN_SAMPLES]")
	fs.Float64Var(&c.RateWindowSeconds, "rate-window-seconds", envFloat("RATE_WINDOW_SECONDS", 60), "window for lambda_c and r_e")

	fs.Float64Var(&c.ResponseWindowSeconds, "response-window-seconds", envFloat("RESPONSE_WINDOW_SECONDS", 60), "T_R [RESPONSE_WINDOW_SECONDS]")
	fs.IntVar(&c.MinResponseSamples, "min-response-samples", envInt("MIN_RESPONSE_SAMPLES", 200), "N^R_min [MIN_RESPONSE_SAMPLES]")

	fs.Float64Var(&c.DeltaMs, "delta-ms", envFloat("DELTA_MS", 5), "delta, absolute gain floor in ms [DELTA_MS]")
	fs.Float64Var(&c.Rho, "rho", envFloat("RHO", 0.3), "rho, required share of the violation [RHO]")
	fs.Float64Var(&c.Beta, "beta", envFloat("BETA", 0.5), "beta, share of other chains' slack that may be used [BETA]")
	fs.IntVar(&c.K, "k", envInt("K", 2), "K, consecutive confirmations [K]")

	fs.Float64Var(&c.CooldownSeconds, "cooldown-seconds", envFloat("COOLDOWN_SECONDS", 150), "T_cd [COOLDOWN_SECONDS]")
	fs.Float64Var(&c.TypicalReadySeconds, "typical-ready-seconds", envFloat("TYPICAL_READY_SECONDS", 10), "T_ready (used to check the cooldown rule)")
	fs.Float64Var(&c.ReadyTimeoutSeconds, "ready-timeout-seconds", envFloat("READY_TIMEOUT_SECONDS", 90), "T_ready^max [READY_TIMEOUT_SECONDS]")
	fs.Float64Var(&c.BanSeconds, "ban-seconds", envFloat("BAN_SECONDS", 600), "T_ban [BAN_SECONDS]")
	fs.Float64Var(&c.Eta, "eta", envFloat("ETA", 0.5), "eta, post-check ratio [ETA]")

	return c
}

// Validate checks parameter ranges and the cooldown rule (Eq. cooldown-rule)
// and derives ReviewPeriod. It must be called after flag parsing and
// returns warnings that do not prevent start-up.
func (c *Config) Validate() (warnings []string, err error) {
	c.ReviewPeriod = time.Duration(c.ReviewSeconds * float64(time.Second))
	switch c.Mode {
	case ModeObserve, ModeProposed, ModeMarchese, ModeKinitos:
	default:
		return nil, fmt.Errorf("unknown mode %q", c.Mode)
	}
	if !netcost.Estimator(c.Estimator).Valid() {
		return nil, fmt.Errorf("unknown estimator %q", c.Estimator)
	}
	if c.ReviewPeriod <= 0 {
		return nil, fmt.Errorf("review period must be positive")
	}
	if c.Rho <= 0 || c.Rho > 1 {
		return nil, fmt.Errorf("rho must be in (0,1]")
	}
	if c.Beta < 0 || c.Beta > 1 {
		return nil, fmt.Errorf("beta must be in [0,1]")
	}
	if c.Eta <= 0 || c.Eta > 1 {
		return nil, fmt.Errorf("eta must be in (0,1]")
	}
	if c.K < 1 {
		return nil, fmt.Errorf("K must be >= 1")
	}
	minCd := math.Max(c.ResponseWindowSeconds, c.WindowSeconds) + c.TypicalReadySeconds
	if c.CooldownSeconds < minCd {
		warnings = append(warnings, fmt.Sprintf(
			"T_cd=%.0fs violates T_cd >= max(T_R,T_W)+T_ready = %.0fs", c.CooldownSeconds, minCd))
	}
	return warnings, nil
}

// Params returns the cost-model parameters. The Marchese and Kinitos
// baselines log the predicted chain cost with the window mean regardless
// of the configured estimator (their decisions use their own costs).
func (c *Config) Params() netcost.Params {
	est := netcost.Estimator(c.Estimator)
	if c.Mode == ModeMarchese || c.Mode == ModeKinitos {
		est = netcost.EstimatorMean
	}
	return netcost.Params{
		Estimator: est,
		Alpha:     c.Alpha,
		Validity:  netcost.Validity{FreshSeconds: c.FreshSeconds, MinSamples: c.MinSamples},
	}
}
