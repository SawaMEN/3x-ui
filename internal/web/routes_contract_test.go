package web

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/SawaMEN/3x-ui/v3/internal/database"
	"github.com/SawaMEN/3x-ui/v3/internal/web/global"
)

var contractExtraRoutes = map[string]bool{
	"POST /login":              true,
	"POST /logout":             true,
	"GET /csrf-token":          true,
	"POST /getTwoFactorEnable": true,
	"GET /ws":                  true,
}

// Host-firewall mutation and panel-only feature toggles/actions are intentionally
// internal UI surfaces rather than supported public automation APIs. Keep
// them out of OpenAPI until they have a stable compatibility contract.
func isInternalUIAPI(path string) bool {
	return strings.HasPrefix(path, "/panel/api/server/firewall/") ||
		// VK ID authorization binds a browser popup to the panel session.
		strings.HasPrefix(path, "/panel/api/server/vk-turn-proxy/vk-auth/") ||
		path == "/panel/api/setting/anti-dpi/sources" ||
		strings.HasPrefix(path, "/panel/api/setting/anti-dpi/sources/") ||
		strings.HasPrefix(path, "/panel/api/gateway/") ||
		strings.HasPrefix(path, "/panel/api/telemt/meko/") ||
		// Managed node-route provisioning is an authenticated UI-only operation,
		// not a stable external automation API.
		strings.HasPrefix(path, "/panel/api/xray/node-route/") ||
		// Live synthetic routing tests are authenticated UI-only diagnostics.
		path == "/panel/api/xray/routeTest" ||
		strings.HasPrefix(path, "/panel/api/adblock/") ||
		// Core selection/installation are administrative UI actions, not stable
		// public endpoints for third-party automation.
		path == "/panel/api/setting/cores" ||
		path == "/panel/api/setting/cores/:core/install" ||
		path == "/panel/api/setting/cores/:core/select" ||
		path == "/panel/api/setting/cores/:core/delete" ||
		path == "/panel/api/setting/cores/:core/update" ||
		// Site recommendation and draft preflight are authenticated UI-only
		// diagnostics, not stable public automation APIs. Both perform bounded
		// network checks and preflight never persists configuration.
		path == "/panel/api/domains/recommend" ||
		path == "/panel/api/domains/preflight" ||
		path == "/panel/api/domains/certificates/renew" ||
		// TLS key material distribution is an internal admin-to-node operation,
		// not a supported public API contract.
		path == "/panel/api/domains/certificates/distribute" ||
		path == "/panel/api/domains/certificates/fleet" ||
		path == "/panel/api/domains/certificates/preparation" ||
		path == "/panel/api/domains/certificates/prepare" ||
		path == "/panel/api/domains/certificates/export-cover" ||
		path == "/panel/api/domains/cover-sites" ||
		path == "/panel/api/domains/cover-sites/local" ||
		path == "/panel/api/domains/cover-sites/content" ||
		path == "/panel/api/domains/cover-sites/content/local" ||
		path == "/panel/api/domains/cover-sites/change-template" ||
		path == "/panel/api/domains/cover-sites/template" ||
		path == "/panel/api/domains/certificates/resolve" ||
		path == "/panel/api/domains/certificates/panel-domain" ||
		path == "/panel/api/domains/certificates/resolve-local" ||
		path == "/panel/api/domains/certificates/install" ||
		path == "/panel/api/domains/certificates" ||
		// Certificate event history, scoped DNS credential administration and
		// ephemeral HTTP-01 proof are panel-only, not stable public APIs.
		path == "/panel/api/domains/certificates/events" ||
		path == "/panel/api/domains/dns/credential" ||
		// Main-node DNS-01 certificate issuance is an owner-only UI action,
		// not a stable third-party automation endpoint.
		path == "/panel/api/manager/domains/local-certificate" ||
		path == "/panel/api/domains/probe/http01" ||
		path == "/panel/api/telemt/subscription-proxy" ||
		path == "/panel/api/xray/outbound-subs/:id/probe"
}

func inContractScope(method, path string) bool {
	return (strings.HasPrefix(path, "/panel/api/") && !isInternalUIAPI(path)) || contractExtraRoutes[method+" "+path]
}

func registeredContractRoutes(t *testing.T) map[string]bool {
	t.Helper()
	if err := database.InitDB(filepath.Join(t.TempDir(), "x-ui.db")); err != nil {
		t.Fatalf("init db: %v", err)
	}
	t.Cleanup(func() { _ = database.CloseDB() })

	previous := global.GetWebServer()
	s := NewServer(nil)
	s.cron = cron.New(cron.WithLocation(time.Local), cron.WithSeconds())
	global.SetWebServer(s)
	t.Cleanup(func() {
		s.cancel()
		global.SetWebServer(previous)
	})

	engine, err := s.initRouter()
	if err != nil {
		t.Fatalf("init router: %v", err)
	}
	routes := make(map[string]bool)
	for _, r := range engine.Routes() {
		routes[r.Method+" "+r.Path] = true
	}
	if len(routes) == 0 {
		t.Fatal("no routes registered; router construction is broken")
	}
	return routes
}

func documentedContractRoutes(t *testing.T) map[string]bool {
	t.Helper()
	registryDir := filepath.Join("..", "..", "frontend", "src", "pages", "api-docs")
	registryFiles := []string{"endpoints.ts", "singbox-sessions.ts"}
	var registry strings.Builder
	for _, name := range registryFiles {
		source, err := os.ReadFile(filepath.Join(registryDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		registry.Write(source)
		registry.WriteByte('\n')
	}
	text := registry.String()
	methodRe := regexp.MustCompile(`method:\s*'(GET|POST|PUT|DELETE|PATCH|HEAD|WS)'`)
	pathRe := regexp.MustCompile(`path:\s*'([^']+)'`)
	methods := methodRe.FindAllStringSubmatchIndex(text, -1)
	if declared := strings.Count(text, "method: '"); len(methods) != declared {
		t.Fatalf("parsed %d method fields but API registries declare %d — the parser regex no longer matches the file shape", len(methods), declared)
	}
	docs := make(map[string]bool)
	for i, m := range methods {
		segmentEnd := len(text)
		if i+1 < len(methods) {
			segmentEnd = methods[i+1][0]
		}
		pathMatch := pathRe.FindStringSubmatch(text[m[1]:segmentEnd])
		if pathMatch == nil {
			t.Fatalf("entry %d in API registries has a method but no path before the next entry — the parser cannot pair it", i)
		}
		method := text[m[2]:m[3]]
		if strings.HasPrefix(pathMatch[1], "/{") || !strings.HasPrefix(pathMatch[1], "/") {
			continue
		}
		docs[method+" "+pathMatch[1]] = true
	}
	if len(docs) == 0 {
		t.Fatal("no entries parsed from API registries; the parser regex is broken")
	}
	return docs
}

func TestRouteRegistryContract(t *testing.T) {
	registered := registeredContractRoutes(t)
	documented := documentedContractRoutes(t)

	t.Run("every API route is documented", func(t *testing.T) {
		var missing []string
		for route := range registered {
			fields := strings.Fields(route)
			// Keep the internal-UI guard at the call site too. A PR merge ref may
			// combine this branch with a newer inContractScope helper from main;
			// this direct check does not depend on any helper surviving merge.
			if len(fields) >= 2 && isInternalUIAPI(fields[1]) {
				continue
			}
			if inContractScope(fields[0], fields[1]) && !documented[route] {
				missing = append(missing, route)
			}
		}
		sort.Strings(missing)
		for _, route := range missing {
			t.Error(fmt.Errorf("route %s is registered but absent from API registries — add an entry or it vanishes from the API docs", route))
		}
	})

	t.Run("every documented route is registered", func(t *testing.T) {
		var stale []string
		for route := range documented {
			if !registered[route] {
				stale = append(stale, route)
			}
		}
		sort.Strings(stale)
		for _, route := range stale {
			t.Error(fmt.Errorf("API registries document %s but the server does not register it — remove or fix the entry", route))
		}
	})
}
