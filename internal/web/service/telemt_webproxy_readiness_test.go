package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTelemtWebHealthyDecoyStatus(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   bool
	}{
		{http.StatusOK, true},
		{http.StatusNoContent, true},
		{http.StatusMovedPermanently, true},
		{http.StatusFound, true},
		{http.StatusUnauthorized, true},
		{http.StatusForbidden, true},
		{http.StatusNotFound, true},
		{http.StatusMethodNotAllowed, true},
		{http.StatusBadRequest, false},
		{http.StatusTooManyRequests, false},
		{http.StatusInternalServerError, false},
		{http.StatusBadGateway, false},
		{http.StatusServiceUnavailable, false},
	} {
		if got := telemtWebHealthyDecoyStatus(tc.status); got != tc.want {
			t.Errorf("HTTP %d: healthy=%t want %t", tc.status, got, tc.want)
		}
	}
}

func TestPreparedTelemtWebSiteRequiresSuccessfulRoot(t *testing.T) {
	for _, status := range []int{204, 206, 301, 403, 404, 405, 502} {
		if telemtWebSiteReady(TelemtWebProxyState{}, status) {
			t.Errorf("prepared site incorrectly marked ready on HTTP %d", status)
		}
	}
	if !telemtWebSiteReady(TelemtWebProxyState{}, 200) ||
		!telemtWebSiteReady(TelemtWebProxyState{Site: &TelemtWebSiteOptions{Mode: "origin"}}, 302) {
		t.Fatal("ready site incorrectly marked unavailable")
	}
}

// A valid primary host must not hide a broken alias.
type telemtWebTestTransport func(*http.Request) (*http.Response, error)

func (f telemtWebTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestTelemtWebProbeChecksEveryHost(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("site"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := TelemtWebProxyState{Domain: "example.com", Aliases: []string{"alias.example.com"}, DecoyDir: dir}
	var hosts []string
	aliasStatus := http.StatusBadGateway
	client := &http.Client{
		Transport: telemtWebTestTransport(func(r *http.Request) (*http.Response, error) {
			hosts = append(hosts, r.URL.Host)
			if r.Host != r.URL.Host || r.URL.Path != "/" || r.URL.Scheme != "https" {
				t.Fatalf("unexpected request: %s %s", r.Host, r.URL)
			}
			status := http.StatusOK
			if r.URL.Host == state.Aliases[0] {
				status = aliasStatus
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("site")), Header: make(http.Header)}, nil
		}),
	}
	err := telemtWebProbeHosts(context.Background(), state, client)
	if err == nil || !strings.Contains(err.Error(), "alias.example.com") || !strings.Contains(err.Error(), "502") {
		t.Fatalf("alias failure was missed: %v", err)
	}
	if strings.Join(hosts, ",") != "example.com,alias.example.com" {
		t.Fatalf("unexpected hosts: %v", hosts)
	}
	aliasStatus = http.StatusOK
	if err := telemtWebProbeHosts(context.Background(), state, client); err != nil {
		t.Fatal(err)
	}
}

func TestTelemtWebIPv6AdvertisedAddressNeedsIPv6Listener(t *testing.T) {
	if !telemtWebNeedsIPv6(TelemtWebProxyState{PublicAddr: "[2001:db8::1]:443"}) {
		t.Fatal("IPv6 endpoint requires IPv6 HTTPS listener")
	}
	if telemtWebNeedsIPv6(TelemtWebProxyState{}) {
		t.Fatal("empty endpoint must not change default listener")
	}
}

func TestTelemtWebBackendProbeChecksEveryHost(t *testing.T) {
	state := TelemtWebProxyState{
		Domain: "example.com", Aliases: []string{"alias.example.com"},
		Site: &TelemtWebSiteOptions{Mode: "origin"},
	}
	var hosts []string
	client := &http.Client{Transport: telemtWebTestTransport(func(r *http.Request) (*http.Response, error) {
		hosts = append(hosts, r.Host)
		if r.URL.Host != "127.0.0.1:15080" || r.URL.Path != "/" {
			t.Fatalf("unexpected backend URL: %s", r.URL)
		}
		status := http.StatusOK
		if r.Host == "alias.example.com" {
			status = http.StatusBadGateway
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("site")), Header: make(http.Header)}, nil
	})}
	err := telemtWebProbeBackendHosts(context.Background(), state, "127.0.0.1:15080", client)
	if err == nil || !strings.Contains(err.Error(), "alias.example.com") ||
		strings.Join(hosts, ",") != "example.com,alias.example.com" {
		t.Fatalf("backend alias failure was missed: %v (%v)", err, hosts)
	}
}

func TestTelemtWebRuntimeReadiness(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		body        string
		wantError   string
		unsupported bool
	}{
		{name: "ready", status: 200, body: `{"ok":true,"data":{"available":true,"lifecycle":"running","listeners":["127.0.0.1:15080"],"ingress":{"accepting_connections":true},"operator_lifecycle":{"effective_new_work_admission":true},"runtime":{"manager":{"sessions":2,"issuance_enabled":true}}}}`},
		{name: "wrong port", status: 200, body: `{"ok":true,"data":{"available":true,"lifecycle":"running","listeners":["127.0.0.1:15081"]}}`, wantError: "no listener"},
		{name: "starting", status: 200, body: `{"ok":true,"data":{"available":false,"lifecycle":"starting"}}`, wantError: "starting"},
		{name: "paused", status: 200, body: `{"ok":true,"data":{"available":true,"lifecycle":"running","listeners":["127.0.0.1:15080"],"operator_lifecycle":{"effective_new_work_admission":false,"state":"paused"}}}`, wantError: "paused"},
		{name: "disabled", status: 200, body: `{"ok":true,"data":{"available":true,"lifecycle":"running","listeners":["127.0.0.1:15080"],"effective_config_enabled":false}}`, wantError: "web_disabled"},
		{name: "unauthorized", status: 401, wantError: "401"},
		{name: "unsupported", status: 404, unsupported: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: telemtWebTestTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body)), Header: make(http.Header)}, nil
			})}
			request, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:9091/v1/runtime/web/status", nil)
			if err != nil {
				t.Fatal(err)
			}
			status, err := readTelemtWebRuntimeDiagnostics(client, request)
			if tc.unsupported {
				if !errors.Is(err, errTelemtWebRuntimeUnsupported) {
					t.Fatalf("missing API must permit the legacy HTTP probe, got %v", err)
				}
				return
			}
			if err == nil {
				err = verifyTelemtWebRuntime(status, "127.0.0.1:15080")
			}
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("expected %q, got %v", tc.wantError, err)
				}
				return
			}
			if err != nil || status.ActiveSessions == nil || *status.ActiveSessions != 2 {
				t.Fatalf("unexpected runtime status: %+v, %v", status, err)
			}
		})
	}
}

func TestTelemtWebProbeAddressFamilies(t *testing.T) {
	if got := strings.Join(telemtWebProbeLoopbacks(false), ","); got != "127.0.0.1" {
		t.Fatalf("IPv4-only probe: %s", got)
	}
	if got := strings.Join(telemtWebProbeLoopbacks(true), ","); got != "127.0.0.1,::1" {
		t.Fatalf("dual-stack probe: %s", got)
	}
	client := telemtWebFrontendProbeClient("127.0.0.1", nil)
	transport := client.Transport.(*http.Transport)
	if !transport.DisableKeepAlives || !transport.ForceAttemptHTTP2 || transport.Proxy != nil {
		t.Fatal("frontend health check must use fresh direct browser-compatible connections")
	}
}

func TestTelemtWebVerifyPreparedIndex(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("site"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := TelemtWebProxyState{DecoyDir: dir}
	for _, body := range []string{"", "default nginx page", "site", "site extra"} {
		resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
		err := telemtWebVerifySiteResponse(state, resp)
		if (err == nil) != (body == "site") {
			t.Fatalf("body %q: %v", body, err)
		}
	}
}

func TestTelemtWebHTTPRedirectWithAliases(t *testing.T) {
	conf := renderTelemtWebHTTPNginxConfig([]string{"example.com", "alias.example.com"}, true)
	for _, expected := range []string{"listen 80;", "listen [::]:80;", "server_name example.com alias.example.com;", "/.well-known/acme-challenge/", "return 308 https://$host$request_uri;"} {
		if !strings.Contains(conf, expected) {
			t.Fatalf("missing %q in HTTP config: %s", expected, conf)
		}
	}
}
