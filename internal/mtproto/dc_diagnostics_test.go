package mtproto

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestDCNativeDiagnosticsPartialReadinessAndRedaction(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Error("wrong local authorization")
		}
		switch r.URL.Path {
		case "/v1/health/ready":
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"ok":true,"data":{"ready":false,"healthy_upstreams":0,"total_upstreams":1,"reason":"no_healthy_upstreams"}}`))
		case "/v1/stats/upstreams":
			_, _ = w.Write([]byte(`{"ok":true,"data":{"enabled":true,"upstreams":[{"upstream_id":1,"route_kind":"socks5","address":"private-user:private-password@host","healthy":false,"dc":[{"dc":2,"latency_ema_ms":null}]}]}}`))
		case "/v1/stats/dcs":
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	_, p, _ := net.SplitHostPort(server.Listener.Addr().String())
	port, _ := strconv.Atoi(p)
	result := inspectDCTarget(context.Background(), dcTarget{id: 1, port: port, token: "test-secret", running: true}, server.Client())
	if result.Health == nil || result.Health.Ready == nil || *result.Health.Ready || result.Upstreams == nil || len(result.Upstreams.Routes) != 1 || result.Middle != nil || len(result.Errors) != 1 {
		t.Fatalf("unexpected result %+v", result)
	}
	if result.Upstreams.Routes[0].DC[0].LatencyMS != nil {
		t.Fatal("missing latency must remain unknown")
	}
	raw, _ := json.Marshal(result)
	if strings.Contains(string(raw), "private-password") || strings.Contains(string(raw), "test-secret") {
		t.Fatal("credential leaked")
	}
}
