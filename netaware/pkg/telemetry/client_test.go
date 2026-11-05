package telemetry

import (
	"context"
	"os"
	"testing"
	"time"

	"thesis.local/netaware/pkg/netcost"
)

// TestAgainstCollector runs only when COLLECTOR_TEST_URL points to a running
// collector (e.g. python collector/collector.py with PORT=8099):
//
//	COLLECTOR_TEST_URL=http://127.0.0.1:8099 go test ./pkg/telemetry/
func TestAgainstCollector(t *testing.T) {
	base := os.Getenv("COLLECTOR_TEST_URL")
	if base == "" {
		t.Skip("COLLECTOR_TEST_URL not set")
	}
	c := New(base, 5*time.Second)
	ctx := context.Background()
	now := float64(time.Now().UnixNano()) / 1e9
	if err := c.PostEvents(ctx, []Event{{TS: now, Source: "test", Type: "ping", Data: map[string]any{"x": 1}}}); err != nil {
		t.Fatalf("PostEvents: %v", err)
	}
	snap, err := c.Windows(ctx, 120)
	if err != nil {
		t.Fatalf("Windows: %v", err)
	}
	w, ok := snap.Paths[netcost.PathKey("w1", "w2")]
	if !ok || len(w.Samples) == 0 {
		t.Fatalf("path w1->w2 missing: %+v", snap.Paths)
	}
	if q := netcost.Quantile(w.Samples, 0.95); q <= 0 {
		t.Fatalf("bad quantile %v", q)
	}
	if !snap.Valid("w1", "w2", netcost.Validity{FreshSeconds: 30, MinSamples: 10}) {
		t.Fatal("path should be valid")
	}
	if _, err := c.Rates(ctx, 60); err != nil {
		t.Fatalf("Rates: %v", err)
	}
	st, err := c.Chain(ctx, "abc", 60, 0)
	if err != nil {
		t.Fatalf("Chain: %v", err)
	}
	t.Logf("windows paths=%d samples(w1->w2)=%d chain=%+v", len(snap.Paths), len(w.Samples), st)
}
