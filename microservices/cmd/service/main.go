// Command service is the generic microservice of the experimental
// application. One image is used for every microservice; its behaviour is
// configured with environment variables:
//
//	SERVICE_NAME   name of this microservice (required), e.g. service-b
//	CALLS          sequential downstream calls per request, e.g. "service-c=2"
//	               (m_e of the edge = the count)
//	CHAIN          if set, this service is the entry point of the chain and
//	               reports end-to-end response times under this name
//	WORK_MS        CPU busy time per request (processing part P_c)
//	SLEEP_MS       non-CPU processing delay per request (e.g. a slow backend)
//	RESOLVE_MODE   headless (default): per-request random choice among the
//	               ready replicas returned by the headless Service
//	               "<target>-hl", with keep-alive; requests are therefore
//	               split in proportion to replica counts (pi_j).
//	               service: ClusterIP Service without keep-alive.
//	COLLECTOR_URL  collector base URL for telemetry
//
// Telemetry (batched every FLUSH_SECONDS): end-to-end request durations
// of the entry service (R_95,c, lambda_c) and per-edge call counts (r_e).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type call struct {
	Target string
	Count  int
}

type config struct {
	Name, Port, Chain, Collector string
	Pod, Node                    string
	Calls                        []call
	ResolveMode, HeadlessSuffix  string
	Drain, CallTimeout, Flush    time.Duration
	Report                       bool
	// Overrides maps a target to host:port (local testing only), from
	// ADDR_OVERRIDES="service-b=127.0.0.1:5002,service-c=127.0.0.1:5003".
	Overrides map[string]string
}

func parseOverrides(raw string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(raw, ",") {
		if k, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok && k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envDur(k string, defSeconds float64) time.Duration {
	f, err := strconv.ParseFloat(env(k, fmt.Sprint(defSeconds)), 64)
	if err != nil {
		f = defSeconds
	}
	return time.Duration(f * float64(time.Second))
}

func parseCalls(raw string) ([]call, error) {
	var out []call
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		target, countStr, found := strings.Cut(part, "=")
		count := 1
		if found {
			n, err := strconv.Atoi(strings.TrimSpace(countStr))
			if err != nil || n < 1 {
				return nil, fmt.Errorf("invalid call %q", part)
			}
			count = n
		}
		out = append(out, call{Target: strings.TrimSpace(target), Count: count})
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Endpoint resolution (client-side load balancing over ready replicas)

type resolver struct {
	mu     sync.RWMutex
	ips    map[string][]string
	suffix string
}

func (r *resolver) refresh(ctx context.Context, targets []string) {
	for _, t := range targets {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		addrs, err := net.DefaultResolver.LookupHost(cctx, t+r.suffix)
		cancel()
		if err != nil || len(addrs) == 0 {
			continue // keep the previous list
		}
		r.mu.Lock()
		r.ips[t] = addrs
		r.mu.Unlock()
	}
}

func (r *resolver) loop(ctx context.Context, targets []string) {
	r.refresh(ctx, targets)
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.refresh(ctx, targets)
		}
	}
}

func (r *resolver) pick(target, avoid string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ips := r.ips[target]
	if len(ips) == 0 {
		return ""
	}
	if len(ips) > 1 && avoid != "" {
		for i := 0; i < 4; i++ {
			if ip := ips[rand.IntN(len(ips))]; ip != avoid {
				return ip
			}
		}
	}
	return ips[rand.IntN(len(ips))]
}

// ---------------------------------------------------------------------------
// Telemetry

type reqRecord struct {
	TS         float64 `json:"ts"`
	Chain      string  `json:"chain"`
	DurationMs float64 `json:"duration_ms"`
	OK         bool    `json:"ok"`
	Pod        string  `json:"pod"`
	Node       string  `json:"node"`
}

type edgeRecord struct {
	TS    float64 `json:"ts"`
	From  string  `json:"from"`
	To    string  `json:"to"`
	Count int     `json:"count"`
	Pod   string  `json:"pod"`
}

type telemetry struct {
	mu       sync.Mutex
	requests []reqRecord
	edges    map[string]int
	client   *http.Client
	cfg      *config
}

func (t *telemetry) request(r reqRecord) {
	t.mu.Lock()
	if len(t.requests) < 100000 {
		t.requests = append(t.requests, r)
	}
	t.mu.Unlock()
}

func (t *telemetry) edge(to string) {
	t.mu.Lock()
	t.edges[to]++
	t.mu.Unlock()
}

func (t *telemetry) post(path string, records any) {
	body, _ := json.Marshal(map[string]any{"records": records})
	resp, err := t.client.Post(t.cfg.Collector+path, "application/json", bytes.NewReader(body))
	if err != nil {
		log.Printf("telemetry %s: %v", path, err)
		return
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
}

func (t *telemetry) loop(ctx context.Context) {
	tick := time.NewTicker(t.cfg.Flush)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			t.flush()
			return
		case <-tick.C:
			t.flush()
		}
	}
}

func (t *telemetry) flush() {
	t.mu.Lock()
	reqs := t.requests
	t.requests = nil
	edges := t.edges
	t.edges = map[string]int{}
	t.mu.Unlock()
	if !t.cfg.Report {
		return
	}
	now := float64(time.Now().UnixNano()) / 1e9
	if len(reqs) > 0 {
		t.post("/app/requests", reqs)
	}
	if len(edges) > 0 {
		var recs []edgeRecord
		for to, n := range edges {
			recs = append(recs, edgeRecord{TS: now, From: t.cfg.Name, To: to, Count: n, Pod: t.cfg.Pod})
		}
		t.post("/app/edges", recs)
	}
}

// ---------------------------------------------------------------------------
// Service

type server struct {
	cfg      *config
	res      *resolver
	tel      *telemetry
	client   *http.Client
	workUs   atomic.Int64
	sleepUs  atomic.Int64
	draining atomic.Bool
}

func busy(d time.Duration) {
	if d <= 0 {
		return
	}
	end := time.Now().Add(d)
	for time.Now().Before(end) {
	}
}

func (s *server) callOnce(ctx context.Context, target, avoid string) (string, error) {
	addr := target + ":5000"
	ip := ""
	if override, ok := s.cfg.Overrides[target]; ok {
		addr = override
	} else if s.cfg.ResolveMode == "headless" {
		if ip = s.res.pick(target, avoid); ip != "" {
			addr = net.JoinHostPort(ip, "5000")
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/work", nil)
	if err != nil {
		return ip, err
	}
	s.tel.edge(target)
	resp, err := s.client.Do(req)
	if err != nil {
		return ip, err
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ip, fmt.Errorf("%s returned %d", target, resp.StatusCode)
	}
	return ip, nil
}

func (s *server) callDownstream(ctx context.Context, target string) error {
	ip, err := s.callOnce(ctx, target, "")
	if err == nil {
		return nil
	}
	// One retry on another replica (e.g. a replica removed by a move).
	_, err2 := s.callOnce(ctx, target, ip)
	if err2 != nil {
		return errors.Join(err, err2)
	}
	return nil
}

func (s *server) work(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	busy(time.Duration(s.workUs.Load()) * time.Microsecond)
	if d := time.Duration(s.sleepUs.Load()) * time.Microsecond; d > 0 {
		time.Sleep(d)
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.CallTimeout)
	defer cancel()
	var failure error
	for _, c := range s.cfg.Calls {
		for i := 0; i < c.Count && failure == nil; i++ {
			failure = s.callDownstream(ctx, c.Target)
		}
	}
	elapsed := time.Since(start)
	status := http.StatusOK
	if failure != nil {
		status = http.StatusBadGateway
	}
	if s.cfg.Chain != "" {
		s.tel.request(reqRecord{
			TS: float64(time.Now().UnixNano()) / 1e9, Chain: s.cfg.Chain,
			DurationMs: float64(elapsed.Microseconds()) / 1000, OK: failure == nil,
			Pod: s.cfg.Pod, Node: s.cfg.Node,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	resp := map[string]any{"service": s.cfg.Name, "pod": s.cfg.Pod, "node": s.cfg.Node,
		"elapsed_ms": float64(elapsed.Microseconds()) / 1000}
	if failure != nil {
		resp["error"] = failure.Error()
	}
	json.NewEncoder(w).Encode(resp)
}

func (s *server) admin(w http.ResponseWriter, r *http.Request) {
	set := func(param string, target *atomic.Int64) bool {
		v := r.URL.Query().Get(param)
		if v == "" {
			return true
		}
		ms, err := strconv.ParseFloat(v, 64)
		if err != nil || ms < 0 {
			http.Error(w, "invalid "+param, http.StatusBadRequest)
			return false
		}
		target.Store(int64(ms * 1000))
		log.Printf("%s set to %.3f", param, ms)
		return true
	}
	if !set("work_ms", &s.workUs) || !set("sleep_ms", &s.sleepUs) {
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"service": s.cfg.Name, "pod": s.cfg.Pod,
		"work_ms": float64(s.workUs.Load()) / 1000, "sleep_ms": float64(s.sleepUs.Load()) / 1000})
}

// faultLoop polls experiment faults from the collector every 2 s. Faults
// are stored centrally so that a replacement Pod inherits them. Values are
// only changed when the fault entry of this service changes; when the
// entry disappears the configured defaults are restored.
func (s *server) faultLoop(ctx context.Context, baseWork, baseSleep int64) {
	client := &http.Client{Timeout: 2 * time.Second}
	last := ""
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		resp, err := client.Get(s.cfg.Collector + "/faults")
		if err != nil {
			continue
		}
		var all map[string]map[string]float64
		err = json.NewDecoder(resp.Body).Decode(&all)
		resp.Body.Close()
		if err != nil {
			continue
		}
		mine, ok := all[s.cfg.Name]
		key := "none"
		if ok {
			raw, _ := json.Marshal(mine)
			key = string(raw)
		}
		if key == last {
			continue
		}
		last = key
		work, sleep := baseWork, baseSleep
		if v, has := mine["work_ms"]; has {
			work = int64(v * 1000)
		}
		if v, has := mine["sleep_ms"]; has {
			sleep = int64(v * 1000)
		}
		s.workUs.Store(work)
		s.sleepUs.Store(sleep)
		log.Printf("fault update: work_ms=%.3f sleep_ms=%.3f", float64(work)/1000, float64(sleep)/1000)
	}
}

func main() {
	adminWork := flag.Float64("admin-work-ms", -1, "client mode: set WORK_MS of the local service and exit")
	adminSleep := flag.Float64("admin-sleep-ms", -1, "client mode: set SLEEP_MS of the local service and exit")
	flag.Parse()
	port := env("PORT", "5000")
	if *adminWork >= 0 || *adminSleep >= 0 {
		q := []string{}
		if *adminWork >= 0 {
			q = append(q, fmt.Sprintf("work_ms=%g", *adminWork))
		}
		if *adminSleep >= 0 {
			q = append(q, fmt.Sprintf("sleep_ms=%g", *adminSleep))
		}
		resp, err := http.Post(fmt.Sprintf("http://127.0.0.1:%s/admin?%s", port, strings.Join(q, "&")), "text/plain", nil)
		if err != nil {
			log.Fatal(err)
		}
		io.Copy(os.Stdout, resp.Body)
		return
	}

	calls, err := parseCalls(os.Getenv("CALLS"))
	if err != nil {
		log.Fatal(err)
	}
	cfg := &config{
		Name: env("SERVICE_NAME", ""), Port: port, Chain: os.Getenv("CHAIN"),
		Collector:      strings.TrimRight(env("COLLECTOR_URL", "http://collector.thesis.svc.cluster.local:8000"), "/"),
		Pod:            env("POD_NAME", "local"), Node: env("NODE_NAME", "local"),
		Calls:          calls,
		ResolveMode:    env("RESOLVE_MODE", "headless"),
		HeadlessSuffix: env("HEADLESS_SUFFIX", "-hl"),
		Drain:          envDur("DRAIN_SECONDS", 10),
		CallTimeout:    envDur("CALL_TIMEOUT_SECONDS", 5),
		Flush:          envDur("FLUSH_SECONDS", 1),
		Report:         env("REPORT", "true") == "true",
		Overrides:      parseOverrides(os.Getenv("ADDR_OVERRIDES")),
	}
	if cfg.Name == "" {
		log.Fatal("SERVICE_NAME is required")
	}

	tr := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 2 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:        512,
		MaxIdleConnsPerHost: 128,
		IdleConnTimeout:     30 * time.Second,
		DisableKeepAlives:   cfg.ResolveMode != "headless",
	}
	s := &server{
		cfg:    cfg,
		res:    &resolver{ips: map[string][]string{}, suffix: cfg.HeadlessSuffix},
		client: &http.Client{Transport: tr},
	}
	s.tel = &telemetry{edges: map[string]int{}, client: &http.Client{Timeout: 3 * time.Second}, cfg: cfg}
	workMs, _ := strconv.ParseFloat(env("WORK_MS", "1"), 64)
	s.workUs.Store(int64(workMs * 1000))
	sleepMs, _ := strconv.ParseFloat(env("SLEEP_MS", "0"), 64)
	s.sleepUs.Store(int64(sleepMs * 1000))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	bg, cancelBg := context.WithCancel(context.Background())
	var targets []string
	for _, c := range calls {
		targets = append(targets, c.Target)
	}
	if cfg.ResolveMode == "headless" && len(targets) > 0 {
		go s.res.loop(bg, targets)
	}
	go s.tel.loop(bg)
	if env("FAULTS", "true") == "true" {
		go s.faultLoop(bg, s.workUs.Load(), s.sleepUs.Load())
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/work", s.work)
	mux.HandleFunc("/admin", s.admin)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if s.draining.Load() {
			http.Error(w, "draining", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok"))
	})
	srv := &http.Server{Addr: ":" + port, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		log.Printf("%s listening on :%s calls=%v chain=%q work_ms=%.3f resolve=%s",
			cfg.Name, port, calls, cfg.Chain, workMs, cfg.ResolveMode)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()

	<-ctx.Done()
	// Graceful removal: become unready, keep serving while callers refresh
	// their endpoint lists, then shut down.
	s.draining.Store(true)
	log.Printf("draining for %s", cfg.Drain)
	time.Sleep(cfg.Drain)
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srv.Shutdown(sctx)
	cancelBg()
	s.tel.flush()
}
