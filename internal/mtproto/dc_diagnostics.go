package mtproto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"sync"
	"time"
)

type DCHealth struct {
	Ready            *bool  `json:"ready"`
	Reason           string `json:"reason,omitempty"`
	HealthyUpstreams *int   `json:"healthy_upstreams"`
	TotalUpstreams   *int   `json:"total_upstreams"`
}

type DCRoute struct {
	ID              int      `json:"upstream_id"`
	Kind            string   `json:"route_kind"`
	Healthy         *bool    `json:"healthy"`
	Fails           *uint64  `json:"fails"`
	CheckAgeSeconds *uint64  `json:"last_check_age_secs"`
	LatencyMS       *float64 `json:"effective_latency_ms"`
	DC              []struct {
		DC           int      `json:"dc"`
		LatencyMS    *float64 `json:"latency_ema_ms"`
		IPPreference string   `json:"ip_preference"`
	} `json:"dc"`
}

type DCMiddle struct {
	DC                 int      `json:"dc"`
	AvailableEndpoints *int     `json:"available_endpoints"`
	RequiredWriters    *int     `json:"required_writers"`
	AliveWriters       *int     `json:"alive_writers"`
	FreshWriters       *int     `json:"fresh_alive_writers"`
	CoveragePct        *float64 `json:"coverage_pct"`
	RTTMS              *float64 `json:"rtt_ms"`
}

type DCUpstreams struct {
	Enabled     *bool     `json:"enabled"`
	Reason      string    `json:"reason,omitempty"`
	GeneratedAt uint64    `json:"generated_at_epoch_secs"`
	Routes      []DCRoute `json:"upstreams"`
}
type DCMiddlePool struct {
	Enabled     *bool      `json:"middle_proxy_enabled"`
	Reason      string     `json:"reason,omitempty"`
	GeneratedAt uint64     `json:"generated_at_epoch_secs"`
	DCs         []DCMiddle `json:"dcs"`
}
type DCDiagnostic struct {
	InboundID int           `json:"inboundId"`
	Tag       string        `json:"tag"`
	Routed    bool          `json:"routed"`
	Running   bool          `json:"running"`
	Health    *DCHealth     `json:"health,omitempty"`
	Upstreams *DCUpstreams  `json:"upstreams,omitempty"`
	Middle    *DCMiddlePool `json:"middle,omitempty"`
	Errors    []string      `json:"errors,omitempty"`
}
type DCDiagnosticSnapshot struct {
	CheckedAt time.Time      `json:"checkedAt"`
	Instances []DCDiagnostic `json:"instances"`
}
type dcTarget struct {
	id, port        int
	token, tag      string
	routed, running bool
}

var dcHTTPClient = &http.Client{
	Timeout: 3 * time.Second,
	// Never use an environment proxy or follow a redirect with credentials.
	Transport:     &http.Transport{MaxIdleConns: 16, MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func readDCAPI[T any](ctx context.Context, client *http.Client, target dcTarget, path string) (*T, error) {
	if target.port < 1 || target.port > 65535 || target.token == "" {
		return nil, errors.New("invalid local Telemt API credentials")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", target.port, path), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+target.token)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: local API unavailable", path)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && !(path == "/v1/health/ready" && resp.StatusCode == http.StatusServiceUnavailable) {
		return nil, fmt.Errorf("%s: HTTP %d", path, resp.StatusCode)
	}
	const limit = 512 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(raw) > limit {
		return nil, fmt.Errorf("%s: incomplete or oversized response", path)
	}
	var body struct {
		OK   bool `json:"ok"`
		Data *T   `json:"data"`
	}
	if json.Unmarshal(raw, &body) != nil || !body.OK || body.Data == nil {
		return nil, fmt.Errorf("%s: invalid or unavailable response", path)
	}
	return body.Data, nil
}

func inspectDCTarget(ctx context.Context, target dcTarget, client *http.Client) DCDiagnostic {
	row := DCDiagnostic{InboundID: target.id, Tag: target.tag, Routed: target.routed, Running: target.running}
	if !target.running {
		return row
	}
	var err error
	row.Health, err = readDCAPI[DCHealth](ctx, client, target, "/v1/health/ready")
	if err != nil {
		row.Errors = append(row.Errors, err.Error())
	}
	row.Upstreams, err = readDCAPI[DCUpstreams](ctx, client, target, "/v1/stats/upstreams")
	if err != nil {
		row.Errors = append(row.Errors, err.Error())
	}
	row.Middle, err = readDCAPI[DCMiddlePool](ctx, client, target, "/v1/stats/dcs")
	if err != nil {
		row.Errors = append(row.Errors, err.Error())
	}
	return row
}

// DCDiagnostics snapshots endpoints under the manager lock, then releases it
// before HTTP calls. No client traffic accounting or reload is blocked by I/O.
func (m *Manager) DCDiagnostics(ctx context.Context) DCDiagnosticSnapshot {
	m.mu.Lock()
	targets := make([]dcTarget, 0, len(m.procs))
	for id, p := range m.procs {
		targets = append(targets, dcTarget{id: id, port: p.apiPort, token: p.apiToken, tag: p.tag, routed: p.routed, running: p.proc != nil && p.proc.IsRunning()})
	}
	m.mu.Unlock()
	sort.Slice(targets, func(i, j int) bool { return targets[i].id < targets[j].id })
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	rows := make([]DCDiagnostic, len(targets))
	var wg sync.WaitGroup
	jobs := make(chan int)
	for range min(4, len(targets)) {
		wg.Go(func() {
			for i := range jobs {
				rows[i] = inspectDCTarget(ctx, targets[i], dcHTTPClient)
			}
		})
	}
	for i, target := range targets {
		select {
		case jobs <- i:
		case <-ctx.Done():
			rows[i] = DCDiagnostic{InboundID: target.id, Tag: target.tag, Routed: target.routed, Running: target.running, Errors: []string{"diagnostic time budget exceeded"}}
		}
	}
	close(jobs)
	wg.Wait()
	return DCDiagnosticSnapshot{CheckedAt: time.Now().UTC(), Instances: rows}
}
