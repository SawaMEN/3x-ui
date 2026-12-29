package service

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

func TestClientPingEndpoint(t *testing.T) {
	nonce := strings.Repeat("a3", 16)
	if !validPingEndpoint("https://exit.example" + clientPingPath) {
		t.Fatal("generated endpoint rejected")
	}
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, clientPingPath + "?r=" + nonce, http.StatusNoContent},
		{http.MethodGet, clientPingPath, http.StatusBadRequest},
		{http.MethodGet, clientPingPath + "?r=" + nonce + "&subid=no", http.StatusBadRequest},
		{http.MethodGet, clientPingPath + "?r=" + strings.Repeat("z", 32), http.StatusBadRequest},
		{http.MethodPost, clientPingPath, 0},
		{http.MethodGet, clientPingPrefix + "other?r=" + nonce, 0},
	} {
		w := httptest.NewRecorder()
		handled := HandleClientPing(w, httptest.NewRequest(tc.method, tc.path, nil))
		if handled != (tc.want != 0) || (handled && w.Code != tc.want) {
			t.Fatalf("handler %q: %v, %d", tc.path, handled, w.Code)
		}
		if tc.want == http.StatusNoContent {
			h := w.Header()
			if w.Body.Len() != 0 || h.Get("Cache-Control") != "no-store" || h.Get("X-Client-Ping") != nonce || h.Get("Access-Control-Allow-Origin") != "*" || h.Get("Access-Control-Expose-Headers") != "X-Client-Ping" || h.Get("Set-Cookie") != "" {
				t.Fatal("missing or unsafe probe headers")
			}
		}
	}
}

func TestClientPingOrigin(t *testing.T) {
	if got := pingOrigin("https://EXIT.example:4443/sub/private"); got != "https://exit.example:4443" {
		t.Fatal(got)
	}
	for _, origin := range []string{"http://exit.example", "https://127.0.0.1", "https://[::1]", "https://[::ffff:10.0.0.1]", "https://100.64.0.1", "https://192.168.1.1", "https://127.1", "https://name.localhost", "https://user:pass@exit.example", "https://exit.example:65536", "https://exit.example/private", "https://exit.example?url=other"} {
		if validPingEndpoint(origin + clientPingPath) {
			t.Errorf("accepted origin %q", origin)
		}
	}
}

func TestClientPingCascade(t *testing.T) {
	a := "https://entry.example" + clientPingPath
	b := "https://middle.example" + clientPingPath
	c := "https://exit.example" + clientPingPath
	r := clientPingResolver{self: a, next: map[int]ClientPingRoute{7: {Hops: []string{b, c}, Warp: true}}}
	for _, tc := range []struct {
		raw    string
		native bool
	}{
		{`{"route":{"rules":[{"action":"sniff"},{"inbound":"first","outbound":"node-route-2","enabled":false},{"inbound":["first"],"outbound":"node-route-7"}]}}`, true},
		{`{"route":{"final":"node-route-7"}}`, true},
		{`{"routing":{"rules":[{"inboundTag":["other"],"outboundTag":"direct"},{"inboundTag":["first"],"user":["alice"],"outboundTag":"node-route-7"}]}}`, false},
	} {
		var err error
		r.rules, r.final, err = pingRules(tc.raw, tc.native)
		if err != nil {
			t.Fatal(err)
		}
		result := r.resolve("first", "alice")
		if !slices.Equal(result.Hops, []string{a, b, c}) || !result.Warp || result.Conditional {
			t.Fatalf("wrong exit %+v", result)
		}
	}
	if got := r.resolve("first", "bob"); !slices.Equal(got.Hops, []string{a}) {
		t.Fatal("another client's rule matched")
	}
	r.rules = nil
	r.final = "node-route-7"
	r.next[7] = ClientPingRoute{Hops: []string{b, a}}
	if got := r.resolve("first", ""); !slices.Equal(got.Hops, []string{a, ""}) {
		t.Fatal("loop reported as a working node")
	}
	delete(r.next, 7)
	if got := r.resolve("first", ""); !slices.Equal(got.Hops, []string{a, ""}) {
		t.Fatal("missing exit fell back to ingress")
	}
}

func TestClientPingRemoteRoute(t *testing.T) {
	n := &model.Node{Id: 892243, Enable: true, Guid: "test-guid", Address: "management.example"}
	exit := "https://exit.example" + clientPingPath
	defer rememberPingRoutes(n.Id, HeartbeatPatch{})
	snapshot := &pingAdvertisement{Default: missingPingRoute(), ByInbound: map[string]ClientPingRoute{"tag": {Hops: []string{"", exit}}}}
	rememberPingRoutes(n.Id, HeartbeatPatch{Guid: n.Guid, pingAddress: n.Address, pingRoutes: snapshot})
	got := remotePingRoute(n, nodeTagPrefix(&n.Id)+"tag")
	if !slices.Equal(got.Hops, []string{"", exit}) {
		t.Fatalf("lost remote route: %+v", got)
	}
	n.Address = "changed.example"
	if got := remotePingRoute(n, "tag"); !slices.Equal(got.Hops, []string{""}) {
		t.Fatal("stale node address accepted")
	}
}

func TestClientPingUsesEffectiveNativeRouting(t *testing.T) {
	setupSettingTestDB(t)
	s := &SettingService{}
	if err := s.saveSetting("xrayTemplateConfig", `{"routing":{"rules":[{"inboundTag":["cascade"],"outboundTag":"node-route-123"}]}}`); err != nil {
		t.Fatal(err)
	}
	for _, core := range []string{CoreTypeSingBox, CoreTypeSingBoxUpstream} {
		if err := s.SetCoreType(core); err != nil {
			t.Fatal(err)
		}
		for _, raw := range []string{"", `{"log":{"level":"warn"}}`, `{"route":{"final":"direct"}}`} {
			if err := s.SetNativeCoreConfigTemplate(core, raw); err != nil {
				t.Fatal(err)
			}
			resolver := newPingResolver(clientPingPath)
			if got := resolver.resolve("local", "alice"); !slices.Equal(got.Hops, []string{clientPingPath}) {
				t.Fatalf("%s (%s) lost local probe: %+v", core, raw, got)
			}
			want := []string{clientPingPath, ""}
			if strings.Contains(raw, "direct") {
				want = []string{clientPingPath}
			}
			if got := resolver.resolve("cascade", "alice"); !slices.Equal(got.Hops, want) {
				t.Fatalf("%s (%s) used wrong route: %+v", core, raw, got)
			}
		}
	}
}
