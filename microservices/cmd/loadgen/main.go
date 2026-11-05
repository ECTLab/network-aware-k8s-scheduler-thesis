// Command loadgen is an open-loop (constant arrival rate) HTTP load
// generator. Requests are sent on a fixed schedule independent of
// responses, and latency is measured from the scheduled send time, so slow
// responses do not reduce the offered load (no coordinated omission).
//
// Output (stdout):
//
//	REQ,<scheduled_unix_s>,<latency_ms>,<http_status>,<phase>   one per request (phase w=warm-up, m=measure)
//	SUMMARY {json}                                               statistics of the measure phase
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type result struct {
	scheduled time.Time
	latencyMs float64
	status    int
	measure   bool
}

func quantile(sorted []float64, a float64) float64 {
	if len(sorted) == 0 {
		return math.NaN()
	}
	k := int(math.Ceil(a*float64(len(sorted)) - 1e-9))
	if k < 1 {
		k = 1
	}
	return sorted[k-1]
}

func main() {
	url := flag.String("url", "http://service-a:5000/work", "target URL")
	rate := flag.Float64("rate", 20, "requests per second")
	duration := flag.Duration("duration", 10*time.Minute, "measure-phase duration")
	warmup := flag.Duration("warmup", 30*time.Second, "warm-up duration (reported with phase w)")
	timeout := flag.Duration("timeout", 10*time.Second, "per-request timeout")
	maxInflight := flag.Int64("max-inflight", 2000, "requests in flight before new ones are dropped")
	quiet := flag.Bool("quiet", false, "do not print REQ lines")
	flag.Parse()
	if *rate <= 0 {
		fmt.Fprintln(os.Stderr, "rate must be positive")
		os.Exit(2)
	}

	client := &http.Client{
		Timeout: *timeout,
		Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			MaxIdleConns:        1024,
			MaxIdleConnsPerHost: 1024,
			IdleConnTimeout:     60 * time.Second,
		},
	}

	results := make(chan result, 4096)
	var all []result
	var collect sync.WaitGroup
	collect.Add(1)
	go func() {
		defer collect.Done()
		w := bufio.NewWriterSize(os.Stdout, 1<<16)
		defer w.Flush()
		last := time.Now()
		for r := range results {
			all = append(all, r)
			if !*quiet {
				phase := "w"
				if r.measure {
					phase = "m"
				}
				fmt.Fprintf(w, "REQ,%.6f,%.3f,%d,%s\n",
					float64(r.scheduled.UnixNano())/1e9, r.latencyMs, r.status, phase)
			}
			if time.Since(last) > time.Second {
				w.Flush()
				last = time.Now()
			}
		}
	}()

	var inflight atomic.Int64
	var dropped atomic.Int64
	var wg sync.WaitGroup
	interval := time.Duration(float64(time.Second) / *rate)
	total := *warmup + *duration
	start := time.Now()
	measureStart := start.Add(*warmup)
	fmt.Fprintf(os.Stderr, "loadgen: url=%s rate=%.2f/s warmup=%s duration=%s\n", *url, *rate, *warmup, *duration)

	for i := int64(0); ; i++ {
		scheduled := start.Add(time.Duration(i) * interval)
		if scheduled.Sub(start) >= total {
			break
		}
		if d := time.Until(scheduled); d > 0 {
			time.Sleep(d)
		}
		measure := !scheduled.Before(measureStart)
		if inflight.Load() >= *maxInflight {
			if measure {
				dropped.Add(1)
			}
			continue
		}
		inflight.Add(1)
		wg.Add(1)
		go func(scheduled time.Time, measure bool) {
			defer wg.Done()
			defer inflight.Add(-1)
			status := 0
			resp, err := client.Get(*url)
			if err == nil {
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				status = resp.StatusCode
			}
			results <- result{scheduled: scheduled,
				latencyMs: float64(time.Since(scheduled).Microseconds()) / 1000,
				status:    status, measure: measure}
		}(scheduled, measure)
	}
	wg.Wait()
	close(results)
	collect.Wait()

	var lat []float64
	errorsN := 0
	sum := 0.0
	for _, r := range all {
		if !r.measure {
			continue
		}
		if r.status != http.StatusOK {
			errorsN++
		}
		lat = append(lat, r.latencyMs)
		sum += r.latencyMs
	}
	sort.Float64s(lat)
	summary := map[string]any{
		"url": *url, "rate": *rate, "duration_s": duration.Seconds(),
		"count": len(lat), "errors": errorsN, "dropped": dropped.Load(),
		"p50_ms": quantile(lat, 0.50), "p95_ms": quantile(lat, 0.95), "p99_ms": quantile(lat, 0.99),
		"start_unix": float64(measureStart.UnixNano()) / 1e9, "end_unix": float64(time.Now().UnixNano()) / 1e9,
	}
	if len(lat) > 0 {
		summary["mean_ms"] = sum / float64(len(lat))
		summary["error_rate"] = float64(errorsN) / float64(len(lat))
	}
	raw, _ := json.Marshal(summary)
	fmt.Println("SUMMARY " + string(raw))
}
