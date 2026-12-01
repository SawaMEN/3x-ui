package mtproto

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestPollTrafficBatchBoundedParallelism(t *testing.T) {
	var active, peak atomic.Int32
	snapshots := make([]trafficSnapshot, 12)
	for i := range snapshots {
		snapshots[i].apiPort = i + 1
	}
	results := pollTrafficBatch(context.Background(), snapshots, func(ctx context.Context, port int, token string) (map[string]statsUser, error) {
		n := active.Add(1)
		defer active.Add(-1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		time.Sleep(10 * time.Millisecond)
		return map[string]statsUser{"user": {TotalOctets: int64(port)}}, nil
	})
	if peak.Load() < 2 || peak.Load() > trafficPollParallelism {
		t.Fatalf("parallelism %d", peak.Load())
	}
	for i, result := range results {
		if result.err != nil || result.users["user"].TotalOctets != int64(i+1) {
			t.Fatalf("bad snapshot %d: %+v", i, result)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	results = pollTrafficBatch(ctx, snapshots, func(context.Context, int, string) (map[string]statsUser, error) {
		t.Error("canceled scrape invoked")
		return nil, nil
	})
	for _, r := range results {
		if r.err == nil {
			t.Fatal("canceled scrape marked success")
		}
	}
}

func TestMalformedCountersNeverAdvanceBaseline(t *testing.T) {
	for _, data := range []string{
		`[{"username":"alice","current_connections":1}]`,
		`[{"username":"alice","total_octets":-1}]`,
		`[{"username":"alice","total_octets":12},{"username":"alice","total_octets":13}]`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprintf(w, `{"ok":true,"data":%s}`, data) }))
		_, err := scrapeStatsChecked(serverPort(t, srv), "sesame")
		srv.Close()
		if err == nil {
			t.Fatalf("invalid metrics accepted: %s", data)
		}
	}
}

func TestRetainClientBaselinesAfterReload(t *testing.T) {
	cur := &managed{last: map[string]clientCounters{"alice": {down: 100}, "deleted": {down: 900}}}
	retainClientBaselines(cur, []SecretEntry{{Name: "alice"}, {Name: "new"}})
	if len(cur.last) != 1 || cur.last["alice"].down != 100 {
		t.Fatalf("bad remaining baselines: %+v", cur.last)
	}
}
