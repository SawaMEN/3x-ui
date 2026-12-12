package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const nativeTelemtWebSecret = "abcdef0123456789abcdef0123456789"

func TestNativeTelemtWebCarrierConfig(t *testing.T) {
	binary := os.Getenv("TELEMT_TEST_BINARY")
	if binary == "" {
		t.Skip("set TELEMT_TEST_BINARY for native WEB transport validation")
	}
	for _, tc := range []struct {
		name   string
		site   *TelemtWebSiteOptions
		marker string
	}{
		{"automatic", nil, "example.com — Fieldnotes"},
		{"catalog-notes", &TelemtWebSiteOptions{Mode: "catalog", Catalog: "builtin", Template: "notes"}, "Fieldnotes"},
		{"catalog-media", &TelemtWebSiteOptions{Mode: "catalog", Catalog: "builtin", Template: "video"}, "Frame Library"},
		{"catalog-stub", &TelemtWebSiteOptions{Mode: "catalog", Catalog: "mtproxyl", Template: "stub"}, "Сайт временно недоступен"},
		{"catalog-catrunner", &TelemtWebSiteOptions{Mode: "catalog", Catalog: "mtproxyl", Template: "catrunner"}, "Cat Runner"},
		{"catalog-mekorunner", &TelemtWebSiteOptions{Mode: "catalog", Catalog: "mtproxyl", Template: "mekorunner"}, "Meko Runner"},
		{"generated", &TelemtWebSiteOptions{Mode: "generate", Theme: "travel", Title: "Native Travel Check"}, "Native Travel Check"},
		{"imported", &TelemtWebSiteOptions{Mode: "html", HTML: "<!doctype html><html><head><title>Native Imported Page</title></head><body>Ready</body></html>"}, "Native Imported Page"},
	} {
		t.Run(tc.name, func(t *testing.T) { testNativeTelemtWebSite(t, binary, tc.site, tc.marker) })
	}
}

func testNativeTelemtWebSite(t *testing.T, binary string, site *TelemtWebSiteOptions, marker string, paths ...string) {
	basePath := ""
	if len(paths) > 0 {
		basePath = paths[0]
	}
	// The transport base path does not relocate the public cover website.
	publicPath := "/"
	dir := t.TempDir()
	freePort := func() int {
		t.Helper()
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := l.Addr().(*net.TCPAddr).Port
		_ = l.Close()
		return port
	}
	rawPort, webPort, apiPort := freePort(), freePort(), freePort()
	siteDir, err := prepareTelemtWebProxySite("example.com", filepath.Join(dir, "default"), filepath.Join(dir, "sites"), site)
	if err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("[general]\ndata_path = %q\nuse_middle_proxy = false\n\n[general.modes]\nclassic = true\nsecure = true\ntls = false\n\n[network]\nipv4 = true\nipv6 = false\n\n[server]\nport = %d\n\n[server.api]\nenabled = true\nlisten = \"127.0.0.1:%d\"\nauth_header = \"Bearer integration-test\"\n\n[[server.listeners]]\nip = \"127.0.0.1\"\n\n[access.users]\nxui = \"0123456789abcdef0123456789abcdef\"\n\n[[upstreams]]\ntype = \"direct\"\n", dir, rawPort, apiPort)
	config, err := appendTelemtWebProxyConfig(base, TelemtWebProxyState{Enabled: true, Domain: "example.com", BasePath: basePath, Secret: nativeTelemtWebSecret, PublicAddr: "203.0.113.1:443", ListenPort: webPort, DecoyDir: siteDir, Carrier: "https", Carriers: []string{"websocket-lanes", "websocket", "https-lanes", "https"}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "telemt.toml")
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "run", path)
	cmd.Dir = dir
	log, err := os.Create(filepath.Join(dir, "telemt.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd.Stdout = log
	cmd.Stderr = log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	defer func() { _ = cmd.Process.Kill(); <-exited }()
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	deadline := time.Now().Add(25 * time.Second)
	for {
		select {
		case <-exited:
			logs, _ := os.ReadFile(log.Name())
			t.Fatalf("Telemt exited before WEB startup: %s", logs)
		default:
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort("127.0.0.1", strconv.Itoa(webPort))+publicPath, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "example.com"
		resp, err := client.Do(req)
		if err == nil {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				if readErr != nil || !strings.Contains(string(body), marker) {
					t.Fatalf("Telemt did not serve the generated cover site: %s, %v", body, readErr)
				}
				apiRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/v1/runtime/web/status", apiPort), nil)
				if err != nil {
					t.Fatal(err)
				}
				apiRequest.Header.Set("Authorization", "Bearer integration-test")
				runtimeStatus, err := readTelemtWebRuntimeDiagnostics(client, apiRequest)
				if err != nil {
					t.Fatalf("read native WEB runtime: %v", err)
				}
				if err := verifyTelemtWebRuntime(runtimeStatus, net.JoinHostPort("127.0.0.1", strconv.Itoa(webPort))); err != nil {
					t.Fatal(err)
				}
				testNativeTelemtWebSession(t, ctx, client, req.URL.Host, req.Host, basePath)
				entries, err := os.ReadDir(siteDir)
				if err != nil {
					t.Fatal(err)
				}
				for _, entry := range entries {
					if entry.Name() == "index.html" {
						continue
					}
					assetReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort("127.0.0.1", strconv.Itoa(webPort))+publicPath+entry.Name(), nil)
					if err != nil {
						t.Fatal(err)
					}
					assetReq.Host = "example.com"
					asset, err := client.Do(assetReq)
					if err != nil {
						t.Fatal(err)
					}
					data, err := io.ReadAll(io.LimitReader(asset.Body, 256<<10))
					_ = asset.Body.Close()
					expected, readErr := os.ReadFile(filepath.Join(siteDir, entry.Name()))
					if err != nil || readErr != nil || asset.StatusCode != http.StatusOK || string(data) != string(expected) {
						t.Fatalf("asset %s not served correctly: HTTP %d, %v, %v", entry.Name(), asset.StatusCode, err, readErr)
					}
					if strings.HasSuffix(entry.Name(), ".css") && !strings.Contains(asset.Header.Get("Content-Type"), "text/css") {
						t.Fatal("invalid CSS content type")
					}
					if strings.HasSuffix(entry.Name(), ".js") && !strings.Contains(asset.Header.Get("Content-Type"), "javascript") {
						t.Fatal("invalid JavaScript content type")
					}
				}
				if script := os.Getenv("TELEMT_SITE_BROWSER_SCRIPT"); script != "" {
					command := exec.CommandContext(ctx, "node", script, req.URL.String(), "example.com", t.Name())
					if output, err := command.CombinedOutput(); err != nil {
						t.Fatalf("browser rejected cover site: %v\n%s", err, output)
					}
				}
				return
			}
		}
		if time.Now().After(deadline) {
			logs, _ := os.ReadFile(log.Name())
			t.Fatalf("native Telemt rejected WEB carriers or did not start: %v\n%s", err, logs)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func testNativeTelemtWebSession(t *testing.T, ctx context.Context, client *http.Client, addr, host, basePath string) {
	t.Helper()
	// Match the client contract for a dd WEB proxy link, including the base
	// path in the capability if the link specifies one.
	secret, err := hex.DecodeString("dd" + nativeTelemtWebSecret)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, secret)
	root := "http://" + addr + "/"
	if basePath == "" {
		fmt.Fprint(mac, "tdesktop-web-proxy-bridge-v1\n"+host)
	} else {
		fmt.Fprint(mac, "tdesktop-web-proxy-bridge-v2\n"+host+"\n"+basePath)
		root += basePath + "/"
	}
	capability := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	request := func(method, url, bearer string, body []byte, wantStatus int) (http.Header, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
		if err != nil {
			t.Fatal("build WEB carrier test request")
		}
		req.Host = host
		req.Header.Set("X-Forwarded-For", "192.0.2.10")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if len(body) != 0 {
			req.Header.Set("Content-Type", "application/octet-stream")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("WEB carrier %s request failed: %v", method, err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
		if err != nil || resp.StatusCode != wantStatus {
			t.Fatalf("WEB carrier %s returned HTTP %d, want %d: %v", method, resp.StatusCode, wantStatus, err)
		}
		return resp.Header, data
	}
	_, bridge := request(http.MethodGet, root+"?bridge="+capability, "", nil, http.StatusOK)
	_, bootstrap, found := strings.Cut(string(bridge), `bootstrap="`)
	bootstrap, _, closed := strings.Cut(bootstrap, `"`)
	if !found || !closed || bootstrap == "" {
		t.Fatal("Telemt did not issue a WEB bridge bootstrap token")
	}
	// Open a local carrier session using the version-1 HELLO frame.
	sessionURL := root + "api/v1/session"
	hello := []byte{0x10, 0, 0, 0, 0, 0, 0, 1, 1}
	header, welcome := request(http.MethodPost, sessionURL, bootstrap, hello, http.StatusOK)
	token := header.Get("X-Session-Token")
	if token == "" || header.Get("X-Carrier-Mode") != "https" || !bytes.Equal(welcome, []byte{0x11, 0, 0, 0, 0, 0, 0, 0}) {
		t.Fatal("Telemt did not establish the HTTPS carrier session")
	}
	request(http.MethodDelete, sessionURL, token, nil, http.StatusNoContent)
}

func TestNativeTelemtWebSiteWithBasePath(t *testing.T) {
	binary := os.Getenv("TELEMT_TEST_BINARY")
	if binary == "" {
		t.Skip("set TELEMT_TEST_BINARY")
	}
	for _, tc := range []struct {
		name   string
		site   *TelemtWebSiteOptions
		marker string
	}{
		{"automatic", nil, "example.com — Fieldnotes"},
		{"game", &TelemtWebSiteOptions{Mode: "catalog", Catalog: "mtproxyl", Template: "catrunner"}, "Cat Runner"},
		{"imported", &TelemtWebSiteOptions{Mode: "html", HTML: `<!doctype html><HTML><HEAD><title>Imported</title><STYLE media="screen">h1{color:rgb(20,40,60)}</STYLE></HEAD><BODY><h1>Imported Page</h1><SCRIPT TYPE="module">document.body.dataset.ready="yes"</SCRIPT></BODY></HTML>`}, "Imported Page"},
	} {
		t.Run(tc.name, func(t *testing.T) { testNativeTelemtWebSite(t, binary, tc.site, tc.marker, "relay01/nested") })
	}
}
