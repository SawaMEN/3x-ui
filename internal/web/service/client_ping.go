package service

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
)

const (
	ClientPingRequest = "X-Client-Ping-Routes"
	clientPingPrefix  = "/.well-known/route-ping/"
	maxPingHops       = 8
)

// An ephemeral identifier lets the browser distinguish nodes behind the same
// reverse proxy. It is not a panel GUID, subscription ID or access credential.
var clientPingPath = clientPingPrefix + strings.ToLower(rand.Text())

// HandleClientPing is served on the subscription listener only. No cookie,
// subscriber lookup, outbound connection or client-selected destination.
func HandleClientPing(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet || r.URL.Path != clientPingPath {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	nonce, ok := strings.CutPrefix(r.URL.RawQuery, "r=")
	if !ok || len(nonce) != 32 {
		w.WriteHeader(http.StatusBadRequest)
		return true
	}
	if _, err := hex.DecodeString(nonce); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return true
	}
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
	w.Header().Set("Access-Control-Expose-Headers", "X-Client-Ping")
	w.Header().Set("X-Client-Ping", nonce)
	w.WriteHeader(http.StatusNoContent)
	return true
}

var (
	pingHostLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	pingNodeKey   = regexp.MustCompile(`^[a-z2-7]{26,64}$`)
)

// Only an explicitly public subscription origin may be sent to a browser.
// Never derive this from the remote administration endpoint or a share URL.
func pingOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" || strings.HasSuffix(u.Host, ":") {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
			return ""
		}
	} else {
		labels := strings.Split(host, ".")
		if len(labels) < 2 || len(host) > 253 {
			return ""
		}
		for _, label := range labels {
			if !pingHostLabel.MatchString(label) {
				return ""
			}
		}
		tld := labels[len(labels)-1]
		if tld[0] < 'a' || tld == "local" || tld == "localhost" || tld == "internal" || tld == "lan" || tld == "home" || tld == "arpa" {
			return ""
		}
	}
	if port := u.Port(); port != "" {
		num, err := strconv.Atoi(port)
		if err != nil || num < 1 || num > 65535 {
			return ""
		}
	}
	return "https://" + strings.ToLower(u.Host)
}

func publicPingEndpoint(s *SettingService) string {
	if enabled, _ := s.GetSubEnable(); !enabled {
		return ""
	}
	raw, _ := s.GetSubURI()
	if raw == "" {
		raw = s.BuildSubURIBase("")
	}
	if origin := pingOrigin(raw); origin != "" {
		return origin + clientPingPath
	}
	return ""
}

func validPingEndpoint(raw string) bool {
	if len(raw) > 384 {
		return false
	}
	origin := pingOrigin(raw)
	key, ok := strings.CutPrefix(raw, origin+clientPingPrefix)
	return origin != "" && ok && pingNodeKey.MatchString(key)
}

// Endpoints are ordered from ingress to the last managed node. An empty
// slot means unavailable. It must not be dropped or replaced by an earlier hop.
type ClientPingRoute struct {
	Hops        []string `json:"hops"`
	Warp        bool     `json:"warp,omitempty"`
	Conditional bool     `json:"conditional,omitempty"`
}

type pingAdvertisement struct {
	Default   ClientPingRoute            `json:"default"`
	ByInbound map[string]ClientPingRoute `json:"byInbound,omitempty"`
}

type cachedPingRoutes struct {
	guid, address string
	updated       time.Time
	routes        *pingAdvertisement
}

var pingCache = struct {
	sync.RWMutex
	nodes map[int]cachedPingRoutes
}{nodes: make(map[int]cachedPingRoutes)}

func rememberPingRoutes(id int, p HeartbeatPatch) {
	pingCache.Lock()
	defer pingCache.Unlock()
	for key, item := range pingCache.nodes {
		if time.Since(item.updated) > 5*time.Minute {
			delete(pingCache.nodes, key)
		}
	}
	if p.pingRoutes == nil || len(p.pingRoutes.ByInbound) > 128 {
		delete(pingCache.nodes, id)
		return
	}
	pingCache.nodes[id] = cachedPingRoutes{p.Guid, p.pingAddress, time.Now(), p.pingRoutes}
}

func missingPingRoute() ClientPingRoute { return ClientPingRoute{Hops: []string{""}} }

// ManagedHostPingEndpoint measures the host of a standalone service.
// It does not follow the core's default outbound or use the proxy credentials.
func ManagedHostPingEndpoint(n *model.Node) string {
	if n == nil {
		return clientPingPath
	}
	return remotePingRoute(n, "").Hops[0]
}

func remotePingRoute(n *model.Node, tag string) ClientPingRoute {
	if n == nil || !n.Enable {
		return missingPingRoute()
	}
	pingCache.RLock()
	item, ok := pingCache.nodes[n.Id]
	pingCache.RUnlock()
	if !ok || item.guid != n.Guid || item.address != n.Address || time.Since(item.updated) > 5*time.Minute {
		return missingPingRoute()
	}
	route, ok := item.routes.ByInbound[tag]
	if !ok {
		route, ok = item.routes.ByInbound[strings.TrimPrefix(tag, nodeTagPrefix(&n.Id))]
	}
	if !ok {
		route = item.routes.Default
	}
	if len(route.Hops) == 0 || len(route.Hops) > maxPingHops {
		return missingPingRoute()
	}
	seen := map[string]bool{}
	for _, endpoint := range route.Hops {
		if endpoint == "" {
			continue
		}
		if !validPingEndpoint(endpoint) || seen[endpoint] {
			return missingPingRoute()
		}
		seen[endpoint] = true
	}
	return route
}
