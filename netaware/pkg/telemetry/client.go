// Package telemetry is the HTTP client of the collector service
// (Chapter 3, "collection and validation layer").
package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"thesis.local/netaware/pkg/netcost"
)

// Client talks to the collector.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// New creates a client with a short timeout: telemetry must never block
// the scheduling cycle for long.
func New(baseURL string, timeout time.Duration) *Client {
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		HTTP:    &http.Client{Timeout: timeout},
	}
}

func (c *Client) getJSON(ctx context.Context, path string, q url.Values, out any) error {
	u := c.BaseURL + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("collector request %s failed: %w", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("collector %s returned HTTP %d", path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

type windowsResponse struct {
	Now   float64              `json:"now"`
	Paths []netcost.PathWindow `json:"paths"`
}

// Windows returns a snapshot of all path windows W_ij(t) of length windowSeconds.
func (c *Client) Windows(ctx context.Context, windowSeconds float64) (*netcost.Snapshot, error) {
	var r windowsResponse
	q := url.Values{"window_s": {fmt.Sprint(windowSeconds)}}
	if err := c.getJSON(ctx, "/rtt/windows", q, &r); err != nil {
		return nil, err
	}
	return netcost.NewSnapshot(r.Now, r.Paths), nil
}

// Rates returns lambda_c and r_e over the last windowSeconds.
func (c *Client) Rates(ctx context.Context, windowSeconds float64) (*netcost.Rates, error) {
	var r netcost.Rates
	q := url.Values{"window_s": {fmt.Sprint(windowSeconds)}}
	if err := c.getJSON(ctx, "/app/rates", q, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// ChainStats is the response-time summary of one chain.
type ChainStats struct {
	Chain       string  `json:"chain"`
	Count       int     `json:"count"`
	P50Ms       float64 `json:"p50_ms"`
	P95Ms       float64 `json:"p95_ms"`
	P99Ms       float64 `json:"p99_ms"`
	MeanMs      float64 `json:"mean_ms"`
	RateRPS     float64 `json:"rate_rps"`
	ErrorRate   float64 `json:"error_rate"`
	WindowStart float64 `json:"window_start"`
	Now         float64 `json:"now"`
}

// Chain returns R_95,c over [max(now-windowSeconds, since), now]. `since`
// implements the window reset after a move (0 = no reset).
func (c *Client) Chain(ctx context.Context, chain string, windowSeconds, since float64) (*ChainStats, error) {
	var r ChainStats
	q := url.Values{"window_s": {fmt.Sprint(windowSeconds)}}
	if since > 0 {
		q.Set("since", fmt.Sprintf("%.3f", since))
	}
	if err := c.getJSON(ctx, "/app/chains/"+url.PathEscape(chain), q, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// Event is a structured record kept by the collector for the evaluation.
type Event struct {
	TS     float64        `json:"ts"`
	Source string         `json:"source"`
	Type   string         `json:"type"`
	Data   map[string]any `json:"data"`
}

// PostEvents stores events in the collector (best effort).
func (c *Client) PostEvents(ctx context.Context, events []Event) error {
	body, err := json.Marshal(map[string]any{"records": events})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/events", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("collector /events returned HTTP %d", resp.StatusCode)
	}
	return nil
}
