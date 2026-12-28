package service

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	telemtWebFrontUnit = "3x-ui-telemt-web-front.service"
	telemtWebFrontDir  = "/etc/x-ui/telemt-web-front"
)

var telemtWebOperationMu sync.Mutex

// Protected by telemtWebOperationMu. Avoid repeated frontend reloads during a
// sustained failure while keeping healthy connections and Telemt users intact.
var telemtWebLastFrontendRepair time.Time

type TelemtWebRetryJitter struct {
	Enabled bool `json:"enabled"`
	MinMS   int  `json:"minMs"`
	MaxMS   int  `json:"maxMs"`
}

type TelemtWebProxyOptions struct {
	VPNMigrations []TelemtVPNMigrationRequest `json:"vpnMigrations,omitempty"`
	ingressRouter string
	ingressRouterModule string
	SharedIngress *TelemtWebIngress     `json:"sharedIngress,omitempty"`
	Site          *TelemtWebSiteOptions `json:"site,omitempty"`
	Frontend      string                `json:"frontend"`
	Carrier       string                `json:"carrier"`
	BasePath      *string               `json:"basePath,omitempty"`
	Aliases       *[]string             `json:"aliases,omitempty"`
	Carriers      []string              `json:"carriers"`
	RetryJitter   *TelemtWebRetryJitter `json:"retryJitter,omitempty"`
}

func normalizeTelemtWebOptions(o TelemtWebProxyOptions) (TelemtWebProxyOptions, error) {
	if o.Site != nil && o.Site.Mode == "origin" && o.Site.OriginResolve &&
		!telemtWebVersionAtLeast(telemtVersion(), "3.5.16") {
		return o, errors.New("WEB private DNS origin requires Telemt 3.5.16 or newer")
	}
	if o.RetryJitter != nil && (o.RetryJitter.MinMS < 0 || o.RetryJitter.MaxMS < o.RetryJitter.MinMS || o.RetryJitter.MaxMS > 30000) {
		return o, errors.New("WEB retry jitter requires 0 <= minMs <= maxMs <= 30000")
	}
	if err := validateTelemtWebSite(o.Site); err != nil {
		return o, err
	}
	if o.Frontend == "" {
		o.Frontend = "nginx"
	}
	if o.SharedIngress != nil {
		if !o.SharedIngress.Enabled {
			o.SharedIngress = &TelemtWebIngress{Enabled: false}
		} else {
			ids, err := telemtIngressInboundIDs(o.SharedIngress)
			if err != nil {
				return o, err
			}
			o.SharedIngress = &TelemtWebIngress{Enabled: true, InboundIDs: ids}
		}
	}
	if o.Carrier == "" {
		o.Carrier = "https"
	}
	// An explicit empty list must be serialised as [] (never null) for
	// clients and form validators that require an array of transports.
	if o.Carriers == nil {
		o.Carriers = []string{}
	}
	if o.Aliases != nil {
		aliases, err := normalizeTelemtWebAliases("", *o.Aliases)
		if err != nil {
			return o, err
		}
		o.Aliases = &aliases
	}
	if o.BasePath != nil {
		path, err := normalizeTelemtWebBasePath(*o.BasePath)
		if err != nil {
			return o, err
		}
		o.BasePath = &path
	}
	if o.SharedIngress != nil && o.SharedIngress.Enabled && (o.BasePath == nil || *o.BasePath == "") {
		path := telemtWebIngressDefaultPath
		o.BasePath = &path
	}
	if !slices.Contains([]string{"nginx", "caddy", "haproxy"}, o.Frontend) {
		return o, errors.New("WEB Proxy frontend must be nginx, caddy or haproxy")
	}
	allowed := []string{"https", "https-lanes", "websocket", "websocket-lanes"}
	if !slices.Contains(allowed, o.Carrier) {
		return o, errors.New("invalid WEB Proxy fallback carrier")
	}
	seen := map[string]bool{}
	for _, c := range o.Carriers {
		if !slices.Contains(allowed, c) || seen[c] {
			return o, errors.New("WEB Proxy carriers must be unique supported transports")
		}
		seen[c] = true
	}
	return o, nil
}

func telemtWebFrontend(s TelemtWebProxyState) string {
	if s.Frontend == "" {
		return "nginx"
	}
	return s.Frontend
}

func telemtWebCarrier(s TelemtWebProxyState) string {
	if s.Carrier == "" {
		return "https"
	}
	return s.Carrier
}

func (s TelemtService) EnableWebProxy(ctx context.Context, domain, cert, key string, options ...TelemtWebProxyOptions) (TelemtWebProxyStatus, error) {
	telemtWebOperationMu.Lock()
	defer telemtWebOperationMu.Unlock()
	if len(options) > 0 && len(options[0].VPNMigrations) != 0 {
		return s.enableWithVPNMigrationLocked(ctx, domain, cert, key, options[0])
	}
	return s.enableWebProxyLocked(ctx, domain, cert, key, options...)
}

func (s TelemtService) enableWebProxyLocked(ctx context.Context, domain, cert, key string, options ...TelemtWebProxyOptions) (TelemtWebProxyStatus, error) {
	domain = normalizeTelemtWebDomain(domain)
	if !telemtWebDomainPattern.MatchString(domain) || len(domain) > 253 {
		return TelemtWebProxyStatus{}, errors.New("WEB Proxy requires a public FQDN")
	}
	if os.Geteuid() != 0 {
		return TelemtWebProxyStatus{}, errors.New("WEB Proxy setup requires root privileges")
	}
	if !telemtWebVersionAtLeast(telemtVersion(), telemtWebMinEngine) {
		return TelemtWebProxyStatus{}, errors.New("Telemt does not support WEB Proxy")
	}
	if migration, err := TelemtPendingPortMigration(); err != nil {
		return TelemtWebProxyStatus{}, err
	} else if migration != nil {
		return TelemtWebProxyStatus{}, errors.New("confirm the listener port migration before enabling WEB Proxy")
	}
	old, err := readTelemtWebState()
	if err != nil {
		return TelemtWebProxyStatus{}, err
	}
	o := TelemtWebProxyOptions{SharedIngress: old.SharedIngress, Frontend: old.Frontend, Carrier: old.Carrier, Carriers: old.Carriers, Site: old.Site, BasePath: &old.BasePath, Aliases: &old.Aliases, RetryJitter: old.RetryJitter}
	if len(options) > 0 {
		if options[0].SharedIngress != nil {
			o.SharedIngress = options[0].SharedIngress
		}
		if options[0].Aliases != nil {
			o.Aliases = options[0].Aliases
		}
		if options[0].BasePath != nil {
			o.BasePath = options[0].BasePath
		}
		if options[0].Site != nil {
			o.Site = options[0].Site
		}
		if options[0].Frontend != "" {
			o.Frontend = options[0].Frontend
		}
		if options[0].Carrier != "" {
			o.Carrier = options[0].Carrier
		}
		if options[0].Carriers != nil {
			o.Carriers = options[0].Carriers
		}
		if options[0].RetryJitter != nil {
			o.RetryJitter = options[0].RetryJitter
		}
	}
	o, err = normalizeTelemtWebOptions(o)
	if err != nil {
		return TelemtWebProxyStatus{}, err
	}
	if o.RetryJitter != nil && o.RetryJitter.Enabled && !telemtWebVersionAtLeast(telemtVersion(), "3.5.16") {
		return TelemtWebProxyStatus{}, errors.New("WEB retry jitter requires Telemt 3.5.16 or newer")
	}
	if (len(o.Carriers) > 0 || o.Carrier != "https") && !telemtWebVersionAtLeast(telemtVersion(), "3.5.4") {
		return TelemtWebProxyStatus{}, errors.New("WEB carrier selection requires Telemt 3.5.4 or newer")
	}
	if journal, err := loadTelemtVPNMigrationForEnable(); err != nil {
		return TelemtWebProxyStatus{}, err
	} else if journal != nil {
		ids, err := telemtIngressInboundIDs(o.SharedIngress)
		if err != nil {
			return TelemtWebProxyStatus{}, err
		}
		for _, move := range journal.Moves {
			if !slices.Contains(ids, move.ID) {
				return TelemtWebProxyStatus{}, errors.New("return migrated VPN listeners before removing their shared routes")
			}
		}
	}
	proposed := TelemtWebProxyState{Frontend: o.Frontend, SharedIngress: o.SharedIngress}
	o.ingressRouter, o.ingressRouterModule = telemtIngressSelectRouter(ctx, proposed)
	proposed.IngressRouter, proposed.IngressRouterModule = o.ingressRouter, o.ingressRouterModule
	// Fail before changing packages, certificates, state or listeners.
	preflight, err := s.PreflightWebProxy(ctx, domain, o, cert, key)
	if err != nil {
		return TelemtWebProxyStatus{}, err
	}
	if !preflight.Ready {
		for _, check := range preflight.Checks {
			if !check.OK {
				return TelemtWebProxyStatus{}, fmt.Errorf("WEB Proxy preflight (%s): %s", check.ID, check.Message)
			}
		}
		return TelemtWebProxyStatus{}, errors.New("WEB Proxy prerequisites are not met")
	}
	snapshot, err := s.CaptureWebProxyEnableSnapshot(domain)
	if err != nil {
		return TelemtWebProxyStatus{}, err
	}
	if old.Enabled && (telemtWebFrontend(old) != o.Frontend || telemtIngressRouterEngine(old) != telemtIngressRouterEngine(proposed)) {
		if err := disableTelemtWebProxy(); err != nil {
			return TelemtWebProxyStatus{}, withTelemtRollbackError(err, s.RestoreWebProxyEnableSnapshot(snapshot))
		}
		// Graceful shutdown/reload can retain the old listening socket briefly.
		if err := telemtIngressWaitPortRelease(ctx, old, proposed); err != nil {
			return TelemtWebProxyStatus{}, withTelemtRollbackError(err, s.RestoreWebProxyEnableSnapshot(snapshot))
		}
		old.Enabled = false
		if err := writeTelemtWebState(old); err != nil {
			return TelemtWebProxyStatus{}, withTelemtRollbackError(err, s.RestoreWebProxyEnableSnapshot(snapshot))
		}
	}
	result, err := enableTelemtWebProxy(ctx, domain, cert, key, o)
	if err == nil {
		err = s.ensureWebProxyBackend(ctx)
		if err == nil {
			current, readErr := readTelemtWebState()
			if readErr != nil {
				err = readErr
			} else {
				err = telemtWebWaitFrontendReady(ctx, current)
			}
		}
	}
	if err != nil {
		return result, withTelemtRollbackError(err, s.RestoreWebProxyEnableSnapshot(snapshot))
	}
	if o.SharedIngress != nil && o.SharedIngress.Enabled {
		current, err := readTelemtWebState()
		if err != nil {
			return result, withTelemtRollbackError(err, s.RestoreWebProxyEnableSnapshot(snapshot))
		}
		if err := refreshTelemtIngress(current); err != nil {
			return result, withTelemtRollbackError(err, s.RestoreWebProxyEnableSnapshot(snapshot))
		}
	} else {
		publishedTelemtIngress.Store(nil)
	}
	// The initial status was captured before the backend was started.
	return s.WebProxyStatus(domain, cert, key)
}

func (s TelemtService) DisableWebProxy() error {
	telemtWebOperationMu.Lock()
	defer telemtWebOperationMu.Unlock()
	if journal, err := loadTelemtVPNMigrationForEnable(); err != nil {
		return err
	} else if journal != nil {
		return s.restoreVPNMigrationLocked()
	}
	if err := disableTelemtWebProxy(); err != nil {
		return err
	}
	return cleanupWebProxyBootUnit()
}

func telemtWebFrontendActive(s TelemtWebProxyState) bool {
	if telemtWebFrontend(s) == "nginx" {
		return telemtWebNginxActive()
	}
	return telemtWebUnitExecutableActive(telemtWebFrontUnit, telemtWebFrontend(s))
}

// A shared unit name alone does not identify the running executable.
func telemtWebUnitExecutableActive(unit, executableName string) bool {
	if systemctl("is-active", "--quiet", unit) != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "systemctl", "show", "--property=MainPID", "--value", unit).Output()
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(output)))
	if err != nil || pid <= 0 {
		return false
	}
	executable, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	if err != nil {
		return false
	}
	return filepath.Base(strings.TrimSuffix(executable, " (deleted)")) == executableName
}

func telemtWebFrontendEnabled(s TelemtWebProxyState) bool {
	if telemtWebFrontend(s) == "nginx" {
		return telemtWebNginxEnabled()
	}
	return systemctl("is-enabled", "--quiet", telemtWebFrontUnit) == nil
}

func telemtWebEnsureFrontendPackage(ctx context.Context, s TelemtWebProxyState) error {
	front := telemtWebFrontend(s)
	if telemtIngressRouterEngine(s) == "haproxy" {
		if err := telemtWebEnsureFrontendPackage(ctx, TelemtWebProxyState{Frontend: "haproxy"}); err != nil {
			return err
		}
	}
	if front == "nginx" {
		return telemtWebEnsureNginxPackage(ctx)
	}
	if !telemtWebCommandExists("systemctl") {
		return errors.New("Caddy/HAProxy WEB frontend requires systemd")
	}
	if telemtWebCommandExists(front) {
		return nil
	}
	manager := telemtWebPackageManager()
	var args []string
	switch manager {
	case "apt-get":
		if err := runTelemtWebCommand(ctx, "apt-get", "update"); err != nil {
			return err
		}
		args = []string{manager, "install", "-y", front}
	case "dnf", "yum":
		args = []string{manager, "install", "-y", front}
	case "apk":
		args = []string{manager, "add", "--no-cache", front}
	case "zypper":
		args = []string{manager, "--non-interactive", "install", front}
	case "pacman":
		args = []string{manager, "-S", "--noconfirm", "--needed", front}
	default:
		return fmt.Errorf("cannot install %s automatically: unsupported package manager", front)
	}
	if err := runTelemtWebCommand(ctx, args...); err != nil {
		return err
	}
	// Only a newly installed package service is stopped; existing services are untouched.
	return systemctl("disable", "--now", front+".service")
}

func telemtWebFrontendCertificate(ctx context.Context, s TelemtWebProxyState, domain, cert, key string) (string, string, error) {
	if len(s.Aliases) > 0 {
		hosts := telemtWebHosts(s)
		if telemtWebCertificateCoversHosts(cert, key, hosts) {
			return cert, key, nil
		}
		acmeCert := "/etc/letsencrypt/live/" + domain + "/fullchain.pem"
		acmeKey := "/etc/letsencrypt/live/" + domain + "/privkey.pem"
		if telemtWebCertificateCoversHosts(acmeCert, acmeKey, hosts) {
			return acmeCert, acmeKey, nil
		}
		if telemtWebCertificateCoversHosts(s.CertFile, s.KeyFile, hosts) {
			return s.CertFile, s.KeyFile, nil
		}
		return "", "", errors.New("additional WEB domains require an existing SAN or wildcard certificate covering every hostname")
	}
	if telemtWebCertificatePairReady(cert, key, domain) {
		return cert, key, nil
	}
	// Preflight accepts the persisted certificate. Deployment must use the
	// same valid pair instead of trying to issue another certificate.
	if telemtWebCertificatePairReady(s.CertFile, s.KeyFile, domain) {
		return s.CertFile, s.KeyFile, nil
	}
	if telemtWebFrontend(s) == "nginx" {
		return telemtWebEnsureCertificate(ctx, domain, cert, key)
	}
	cert = "/etc/letsencrypt/live/" + domain + "/fullchain.pem"
	key = "/etc/letsencrypt/live/" + domain + "/privkey.pem"
	if telemtWebCertificatePairReady(cert, key, domain) {
		return cert, key, nil
	}
	if !telemtWebPortAvailable(80) {
		return "", "", errors.New("automatic certificate issuance requires free port 80 or an existing certificate for this domain")
	}
	if !telemtWebCommandExists("certbot") {
		if err := telemtWebInstallCertbot(ctx, telemtWebPackageManager()); err != nil {
			return "", "", err
		}
	}
	if !telemtWebDomainPattern.MatchString(domain) {
		return "", "", errors.New("invalid WEB domain")
	}
	if err := runTelemtWebCommand(ctx, "certbot", "certonly", "--standalone", "--non-interactive", "--agree-tos", "--register-unsafely-without-email", "--preferred-challenges", "http", "--cert-name", domain, "-d", domain); err != nil {
		return "", "", err
	}
	if !telemtWebCertificatePairReady(cert, key, domain) {
		return "", "", errors.New("issued WEB certificate is missing or invalid")
	}
	return cert, key, nil
}

type telemtWebSubscriptionTarget struct {
	Paths         []string
	Upstream      string
	TLSCAFile     string
	TLSServerName string
}

func telemtWebFrontendConfig(s TelemtWebProxyState, sub telemtWebSubscriptionTarget) ([]byte, error) {
	if !telemtWebDomainPattern.MatchString(s.Domain) || s.ListenPort < 1 || s.ListenPort > 65535 {
		return nil, errors.New("invalid WEB frontend domain or port")
	}
	if len(sub.Paths) > 0 {
		u, err := url.Parse(sub.Upstream)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, errors.New("invalid panel subscription upstream")
		}
		if u.Scheme == "https" && (sub.TLSCAFile == "" || sub.TLSServerName == "") {
			return nil, errors.New("panel HTTPS subscription routes require a trusted certificate and server name")
		}
	}
	backend := net.JoinHostPort(telemtWebListenIP, strconv.Itoa(s.ListenPort))
	switch telemtWebFrontend(s) {
	case "caddy":
		proxy := func(address string) map[string]any {
			target, _ := url.Parse(address)
			transport := map[string]any{"protocol": "http", "versions": []string{"1.1"}}
			if target.Scheme == "https" {
				transport["tls"] = map[string]any{"server_name": sub.TLSServerName, "root_ca_pem_files": []string{sub.TLSCAFile}}
			}
			return map[string]any{"handler": "reverse_proxy", "upstreams": []any{map[string]any{"dial": target.Host}}, "flush_interval": -1, "headers": map[string]any{"request": map[string]any{"set": map[string][]string{"X-Forwarded-For": {"{http.request.remote.host}"}, "X-Forwarded-Proto": {"https"}, "Host": {"{http.request.host}"}}}}, "transport": transport}
		}
		routes := []any{}
		if len(sub.Paths) > 0 {
			routes = append(routes, map[string]any{"match": []any{map[string]any{"path": sub.Paths}}, "handle": []any{proxy(sub.Upstream)}, "terminal": true})
		}
		webProxy := proxy("http://" + backend)
		// Keep established WEB WebSocket lanes alive during certificate/config reloads.
		if telemtWebCaddySupportsStreamDelay() {
			webProxy["stream_close_delay"] = "5m"
		}
		routes = append(routes, map[string]any{"handle": []any{webProxy}})
		server := map[string]any{"listen": []string{":443"}, "protocols": []string{"h1", "h2"}, "automatic_https": map[string]any{"disable": true}, "tls_connection_policies": []any{map[string]any{}}, "routes": []any{map[string]any{"match": []any{map[string]any{"host": telemtWebHosts(s)}}, "handle": []any{map[string]any{"handler": "subroute", "routes": routes}}, "terminal": true}, map[string]any{"handle": []any{map[string]any{"handler": "static_response", "status_code": 404}}}}}
		config := map[string]any{"admin": map[string]any{"listen": "unix//run/3x-ui-telemt-front/caddy.sock", "config": map[string]any{"persist": false}}, "apps": map[string]any{"tls": map[string]any{"certificates": map[string]any{"load_files": []any{map[string]any{"certificate": s.CertFile, "key": s.KeyFile}}}}, "http": map[string]any{"servers": map[string]any{"web": server}}}}
		return json.MarshalIndent(config, "", "  ")
	case "haproxy":
		bind := ":443"
		if telemtWebNeedsIPv6(s) {
			bind = "[::]:443 v4v6"
		}
		var b strings.Builder
		b.WriteString("global\n    maxconn 4096\n\ndefaults\n    mode http\n    timeout connect 5s\n    timeout client 65s\n    timeout server 65s\n    timeout tunnel 1h\n\nfrontend web\n    bind " + bind + " ssl crt " + telemtWebFrontDir + "/tls.pem alpn h2,http/1.1\n")
		fmt.Fprintf(&b, "    http-request deny deny_status 404 unless { hdr(host),field(1,:) -i %s }\n", strings.Join(telemtWebHosts(s), " "))
		b.WriteString("    http-request set-header X-Forwarded-For %[src]\n    http-request set-header X-Forwarded-Proto https\n")
		if len(sub.Paths) > 0 {
			for _, path := range sub.Paths {
				fmt.Fprintf(&b, "    acl subscription path_beg %s\n", strings.TrimSuffix(path, "*"))
			}
			b.WriteString("    use_backend panel if subscription\n")
		}
		b.WriteString("    default_backend telemt\n\nbackend telemt\n    http-reuse safe\n    server telemt " + backend + "\n")
		if len(sub.Paths) > 0 {
			u, err := url.Parse(sub.Upstream)
			if err != nil || u.Host == "" {
				return nil, errors.New("invalid panel subscription upstream")
			}
			fmt.Fprintf(&b, "\nbackend panel\n    server panel %s", u.Host)
			if u.Scheme == "https" {
				fmt.Fprintf(&b, " ssl verify required ca-file %s verifyhost %s sni str(%s)", strconv.Quote(sub.TLSCAFile), sub.TLSServerName, sub.TLSServerName)
			}
			b.WriteByte('\n')
		}
		return []byte(b.String()), nil
	default:
		return nil, errors.New("alternative WEB frontend must be caddy or haproxy")
	}
}

func writeTelemtWebFrontendConfig(s TelemtWebProxyState) error {
	if s.SharedIngress != nil && s.SharedIngress.Enabled {
		if !telemtWebCertificateCoversHosts(s.CertFile, s.KeyFile, telemtWebHosts(s)) {
			return errors.New("WEB certificate does not cover all configured domains")
		}
		plan, err := buildTelemtWebIngress(s)
		if err != nil { return err }
		if telemtWebFrontend(s) == "nginx" {
			if err := telemtWebEnsureNginxHTTPRedirect(s); err != nil {
				return err
			}
		}
		return writeTelemtIngressFrontend(s, plan)
	}
	if telemtWebFrontend(s) == "nginx" {
		return writeTelemtWebNginxConfig(s)
	}
	if !telemtWebCertificateCoversHosts(s.CertFile, s.KeyFile, telemtWebHosts(s)) {
		return errors.New("WEB certificate does not cover all configured domains")
	}
	aliases, upstream, err := telemtWebSubscriptionTargets(&SettingService{})
	if err != nil {
		return err
	}
	sub := telemtWebSubscriptionTarget{Upstream: upstream}
	for _, a := range aliases {
		if path, err := normalizeHiddifyLegacySubPath(a.Path); err == nil && path != "" {
			sub.Paths = append(sub.Paths, "/"+path+"/*")
		}
	}
	if strings.HasPrefix(upstream, "https://") {
		sub.TLSCAFile, err = (&SettingService{}).GetCertFile()
		if err != nil {
			return err
		}
		sub.TLSServerName, err = telemtWebCertificateName(sub.TLSCAFile)
		if err != nil {
			return err
		}
	}
	data, err := telemtWebFrontendConfig(s, sub)
	if err != nil {
		return err
	}
	return writeTelemtWebFrontendFiles(s, data)
}

func writeTelemtWebFrontendFiles(s TelemtWebProxyState, data []byte) error {
	if err := os.MkdirAll(telemtWebFrontDir, 0o700); err != nil {
		return err
	}
	if telemtWebFrontend(s) == "haproxy" {
		cert, err := os.ReadFile(s.CertFile)
		if err != nil {
			return err
		}
		key, err := os.ReadFile(s.KeyFile)
		if err != nil {
			return err
		}
		if err := writeTelemtWebFrontendFile(telemtWebFrontDir+"/tls.pem", append(append(cert, '\n'), key...)); err != nil {
			return err
		}
	}
	return writeTelemtWebFrontendFile(telemtWebFrontDir+"/config", data)
}

func writeTelemtWebFrontendFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".telemt-frontend-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(data)
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func telemtWebCertificateName(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return "", errors.New("invalid TLS certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", err
	}
	if len(cert.DNSNames) > 0 {
		return strings.Replace(cert.DNSNames[0], "*.", "x-ui.", 1), nil
	}
	if len(cert.IPAddresses) > 0 {
		return cert.IPAddresses[0].String(), nil
	}
	return "", errors.New("TLS certificate requires a DNS name or IP SAN")
}

func telemtWebFrontUnitContent(front, binary string) string {
	command := strconv.Quote(binary)
	start := command + " run --config " + telemtWebFrontDir + "/config"
	reload := command + " reload --force --address unix//run/3x-ui-telemt-front/caddy.sock --config " + telemtWebFrontDir + "/config"
	if front == "haproxy" {
		start = command + " -W -db -f " + telemtWebFrontDir + "/config"
		reload = "/bin/kill -USR2 $MAINPID"
	}
	return "[Unit]\nDescription=3X-UI Telemt WEB frontend (" + front + ")\nAfter=network-online.target\nWants=network-online.target\n\n[Service]\nType=simple\nRuntimeDirectory=3x-ui-telemt-front\nRuntimeDirectoryMode=0700\nExecStart=" + start + "\nExecReload=" + reload + "\nRestart=on-failure\nRestartSec=3\nLimitNOFILE=65536\n\n[Install]\nWantedBy=multi-user.target\n"
}

func telemtWebValidateFrontend(s TelemtWebProxyState) error {
	front := telemtWebFrontend(s)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	switch front {
	case "caddy":
		cmd = exec.CommandContext(ctx, "caddy", "validate", "--config", telemtWebFrontDir+"/config")
	case "haproxy":
		cmd = exec.CommandContext(ctx, "haproxy", "-c", "-f", telemtWebFrontDir+"/config")
	default:
		return errors.New("alternative WEB frontend must be caddy or haproxy")
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s WEB config validation failed: %w: %s", front, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func telemtWebEnsureFrontendRunning(s TelemtWebProxyState) error {
	if telemtWebFrontend(s) == "nginx" {
		return telemtWebEnsureNginxRunning()
	}
	if err := telemtWebValidateFrontend(s); err != nil {
		return err
	}
	binary, err := exec.LookPath(telemtWebFrontend(s))
	if err != nil {
		return err
	}
	unit := telemtWebFrontUnitContent(telemtWebFrontend(s), binary)
	unitPath := filepath.Join("/etc/systemd/system", telemtWebFrontUnit)
	previousUnit, readErr := os.ReadFile(unitPath)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return readErr
	}
	active := systemctl("is-active", "--quiet", telemtWebFrontUnit) == nil
	restart := active && (string(previousUnit) != unit || !telemtWebFrontendActive(s))
	if string(previousUnit) != unit {
		if err := os.WriteFile(unitPath, []byte(unit), 0o644); err != nil {
			return err
		}
		if err := systemctl("daemon-reload"); err != nil {
			return err
		}
	}
	if restart {
		if err := systemctl("restart", telemtWebFrontUnit); err != nil {
			return err
		}
	}
	if active && !restart && systemctl("is-enabled", "--quiet", telemtWebFrontUnit) == nil {
		return nil
	}
	return systemctl("enable", "--now", telemtWebFrontUnit)
}

func telemtWebReloadFrontend(s TelemtWebProxyState) error {
	if telemtWebFrontend(s) == "nginx" {
		if err := telemtWebReloadNginx(); err != nil { return err }
		return telemtIngressEnsureRouter(s)
	}
	if !telemtWebFrontendActive(s) {
		if s.Enabled {
			return errors.New("selected WEB frontend is not running")
		}
		return nil
	}
	if err := telemtWebValidateFrontend(s); err != nil {
		return err
	}
	if err := systemctl("reload", telemtWebFrontUnit); err != nil { return err }
	return telemtIngressEnsureRouter(s)
}

func telemtWebStopFrontend(s TelemtWebProxyState, disable bool) error {
	if telemtWebFrontend(s) == "nginx" {
		return telemtWebStopNginx(disable)
	}
	if err := systemctl("stop", telemtWebFrontUnit); err != nil {
		return err
	}
	if disable {
		return systemctl("disable", telemtWebFrontUnit)
	}
	return nil
}

func telemtWebRestoreFrontend(s TelemtWebProxyState) error {
	if telemtWebFrontend(s) == "nginx" {
		return telemtWebRestoreNginx(s)
	}
	return telemtWebStopFrontend(s, true)
}

func removeTelemtWebFrontendConfig(s TelemtWebProxyState) error {
	if err := telemtIngressRemoveRouter(s); err != nil { return err }
	if telemtWebFrontend(s) == "nginx" {
		return removeTelemtWebNginxConfig()
	}
	for _, name := range []string{"config", "tls.pem"} {
		if err := os.Remove(filepath.Join(telemtWebFrontDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Probe every configured virtual host with its own HTTP Host and TLS SNI.
// Dial loopback explicitly so DNS, CDN and environment proxies cannot turn
// this local readiness check into a request to an unrelated server.
func telemtWebProbeHosts(ctx context.Context, state TelemtWebProxyState, client *http.Client) error {
	for _, host := range telemtWebHosts(state) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+"/", nil)
		if err != nil {
			return err
		}
		response, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("%s: %w", host, err)
		}
		probeErr := telemtWebVerifySiteResponse(state, response)
		_ = response.Body.Close()
		if probeErr != nil {
			return fmt.Errorf("%s: WEB HTTPS endpoint: %w", host, probeErr)
		}
	}
	return nil
}

// Upgrade persisted frontend configurations without changing users, secrets
// or certificates. The caller owns telemtWebOperationMu.
func telemtWebUpgradeFrontend(ctx context.Context, state TelemtWebProxyState) error {
	if !state.Enabled || state.FrontendConfigRevision >= telemtWebFrontendConfigRevision {
		return nil
	}
	path := telemtWebFrontDir + "/config"
	if telemtWebFrontend(state) == "nginx" {
		path = telemtWebNginxConf
	}
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	active := telemtWebFrontendActive(state)
	if err := writeTelemtWebFrontendConfig(state); err != nil {
		return err
	}
	rollback := func(cause error) error {
		if old == nil {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return errors.Join(cause, err)
			}
		} else if err := telemtWebFrontendRestoreFile(path, old); err != nil {
			return errors.Join(cause, err)
		}
		if active {
			return errors.Join(cause, telemtWebReloadFrontend(state))
		}
		return errors.Join(cause, telemtWebStopFrontend(state, false))
	}
	if err := telemtWebEnsureFrontendRunning(state); err != nil {
		return rollback(err)
	}
	if err := telemtWebReloadFrontend(state); err != nil {
		return rollback(err)
	}
	if err := telemtWebWaitFrontendReady(ctx, state); err != nil {
		return rollback(err)
	}
	state.FrontendConfigRevision = telemtWebFrontendConfigRevision
	return writeTelemtWebState(state)
}

func telemtWebFrontendRestoreFile(path string, data []byte) error {
	if path == telemtWebNginxConf {
		return os.WriteFile(path, data, 0o644)
	}
	return writeTelemtWebFrontendFile(path, data)
}

func telemtWebWaitFrontendReady(ctx context.Context, state TelemtWebProxyState) error {
	data, err := os.ReadFile(state.CertFile)
	if err != nil {
		return err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(data) {
		return errors.New("invalid WEB certificate bundle")
	}
	clients := make(map[string]*http.Client)
	hosts := telemtWebProbeLoopbacks(telemtWebNeedsIPv6(state))
	for _, host := range hosts {
		client := telemtWebFrontendProbeClient(host, roots)
		clients[host] = client
		defer client.CloseIdleConnections()
	}
	deadline, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for {
		var lastErr error
		for _, host := range hosts {
			if err := telemtWebProbeHosts(deadline, state, clients[host]); err != nil {
				lastErr = fmt.Errorf("loopback %s: %w", host, err)
				break
			}
		}
		if lastErr == nil {
			if !telemtIngressEntryActive(state) {
				lastErr = fmt.Errorf("selected HTTPS frontend %s is not running", telemtWebFrontend(state))
			} else if !telemtWebPortOwnedOnlyBy(telemtWebPortOwner(443), telemtIngressPublicOwner(state)) {
				lastErr = fmt.Errorf("TCP 443 is not owned exclusively by %s", telemtIngressPublicOwner(state))
			} else {
				return nil
			}
		}
		select {
		case <-deadline.Done():
			return fmt.Errorf("WEB HTTPS frontend is not ready: %w", lastErr)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Both address families are served by a dual-stack frontend. Always check
// IPv4, even when the advertised endpoint selected by DNS is IPv6.
func telemtWebProbeLoopbacks(ipv6 bool) []string {
	if ipv6 {
		return []string{"127.0.0.1", "::1"}
	}
	return []string{"127.0.0.1"}
}

func telemtWebFrontendProbeClient(host string, roots *x509.CertPool) *http.Client {
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	return &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			Proxy: nil,
			// Check a fresh connection instead of a surviving socket from
			// the previous frontend generation. Enable browser-like HTTP/2.
			DisableKeepAlives: true,
			ForceAttemptHTTP2: true,
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, net.JoinHostPort(host, "443"))
			},
			TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Recover stopped components without restarting a healthy Telemt process.
// Call under telemtWebOperationMu; shared ingress reconciliation validates
// its own route configuration before this check.
func telemtWebRecoverFrontend(ctx context.Context, state TelemtWebProxyState) error {
	if !state.Enabled {
		return nil
	}
	if !(TelemtService{}).WebProxyTelemtActive() {
		if err := (TelemtService{}).ensureWebProxyBackend(ctx); err != nil {
			return err
		}
	}
	if err := telemtWebUpgradeFrontend(ctx, state); err != nil {
		return err
	}
	if !telemtIngressEntryActive(state) {
		if err := telemtWebEnsureFrontendRunning(state); err != nil {
			return err
		}
		if telemtIngressUsesRouter(state) {
			if err := telemtIngressEnsureRouter(state); err != nil {
				return err
			}
		}
	}
	err := telemtWebWaitFrontendReady(ctx, state)
	if err == nil || ctx.Err() != nil {
		return err
	}
	// A healthy local backend and a failed public HTTPS probe isolate the
	// failure to the frontend. Reload only validated on-disk configuration
	// and never restart Telemt merely because HTTPS is unreachable.
	if backendErr := telemtWebWaitBackendReady(ctx, state, 5*time.Second); backendErr != nil {
		return errors.Join(err, backendErr)
	}
	if time.Since(telemtWebLastFrontendRepair) < time.Minute {
		return err
	}
	telemtWebLastFrontendRepair = time.Now()
	if reloadErr := telemtWebReloadFrontend(state); reloadErr != nil {
		return errors.Join(err, reloadErr)
	}
	return telemtWebWaitFrontendReady(ctx, state)
}

// Distribution packages may still provide Caddy 2.6, whose strict JSON parser
// rejects stream_close_delay. This optimization was added in Caddy 2.7.
func telemtWebCaddySupportsStreamDelay() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "caddy", "version").Output()
	return err == nil && telemtWebVersionAtLeast(string(output), "2.7.0")
}

func telemtIngressWaitPublicOwner(state TelemtWebProxyState) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		if telemtIngressEntryActive(state) && telemtWebPortOwnedOnlyBy(telemtWebPortOwner(443), telemtIngressPublicOwner(state)) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("shared HTTPS entry is not owned by %s", telemtIngressPublicOwner(state))
		case <-time.After(100*time.Millisecond):
		}
	}
}

func telemtIngressWaitPortRelease(ctx context.Context, old, proposed TelemtWebProxyState) error {
	// An existing, non-managed Nginx may legitimately continue serving other
	// virtual hosts when the replacement uses Nginx without a separate router.
	if !telemtIngressUsesRouter(proposed) && !telemtIngressUsesRouter(old) && telemtIngressPublicOwner(proposed) == "nginx" && telemtIngressPublicOwner(old) == "nginx" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		if telemtWebPortAvailable(443) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("previous HTTPS listener did not release TCP 443: %s", telemtWebPortOwner(443))
		case <-time.After(100*time.Millisecond):
		}
	}
}
