package service

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/config"
	"github.com/SawaMEN/3x-ui/v3/internal/domainfront"
)

// A preflight is advisory and read-only: it neither binds a long-lived
// listener, requests an ACME certificate, nor applies a gateway config.
type domainPreflightCheck struct {
	Code      string   `json:"code"`
	Severity  string   `json:"severity"`
	Domain    string   `json:"domain,omitempty"`
	Message   string   `json:"message"`
	Addresses []string `json:"addresses,omitempty"`
}

type domainPreflightReport struct {
	Ready     bool                   `json:"ready"`
	CheckedAt int64                  `json:"checkedAt"`
	Checks    []domainPreflightCheck `json:"checks"`
}

type preflightDeps struct {
	lookup                  func(context.Context, string) ([]net.IPAddr, error)
	probePort               func(context.Context, string, int) error
	telemtCover             string
	dnsCredentialConfigured func(string) bool
}

// PreflightDomainFront checks the supplied unsaved draft without changing it.
// DNS checks are intentionally advisory: a brand-new hostname may not be
// published yet, and the panel cannot prove external HTTP-01 reachability.
func PreflightDomainFront(ctx context.Context, cfg domainfront.DomainFrontConfig) (domainPreflightReport, error) {
	// Validate the submitted draft before runtime normalization clears legacy
	// panel flags. ApplyDomainFront rejects the same draft.
	if err := validateDomainPanelExposure(cfg); err != nil {
		return domainPreflightReport{
			Ready: false, CheckedAt: time.Now().Unix(),
			Checks: []domainPreflightCheck{{Code: "panel_forbidden", Severity: "error", Message: err.Error()}},
		}, nil
	}
	s := &SettingService{}
	files, _, err := s.domainCertificateFiles(cfg)
	if err != nil {
		return domainPreflightReport{}, err
	}
	old, err := s.GetDomainFrontConfig()
	if err != nil {
		return domainPreflightReport{}, err
	}
	panel, err := s.GetAllSetting()
	if err != nil {
		return domainPreflightReport{}, err
	}
	status, err := DomainFrontStatus()
	if err != nil {
		return domainPreflightReport{}, err
	}
	var telemtCover string
	if state, stateErr := readTelemtWebState(); stateErr == nil && state.Enabled && telemtWebFrontendActive(state) {
		telemtCover = state.Domain
	}
	effective := runtimeDomainFrontConfig(cfg, panel)
	oldRuntime := runtimeDomainFrontConfig(old, panel)
	report := runDomainPreflight(ctx, effective, files, oldRuntime, status.Running, preflightDeps{
		lookup: func(ctx context.Context, name string) ([]net.IPAddr, error) {
			return net.DefaultResolver.LookupIPAddr(ctx, name+".")
		},
		probePort:   probeDomainPort,
		telemtCover: telemtCover,
		dnsCredentialConfigured: func(provider string) bool {
			credential, err := DomainDNSCredentialStateFor(provider)
			return err == nil && credential.Configured
		},
	})
	// Applying this draft must not orphan the TLS certificate used by
	// the panel. Report the blocker before the administrator clicks Apply.
	if sourceErr := validatePanelCertificateSource(oldRuntime, effective, panel.WebDomain, panel.WebCertFile, panel.WebKeyFile); sourceErr != nil {
		report.Ready = false
		report.Checks = append(report.Checks, domainPreflightCheck{
			Code: "invalid_config", Severity: "error", Domain: panel.WebDomain, Message: sourceErr.Error(),
		})
	}
	panelPort := panel.WebPort
	if override, configured, overrideErr := config.GetPortOverride(); configured && overrideErr == nil {
		panelPort = override
	}
	_, sharedHTTPS := domainSharesListener(effective, panel.WebListen, panelPort, panel.WebCertFile != "" && panel.WebKeyFile != "")
	if coverErr := validateCoverPanelPaths(effective, panel.WebDomain, panel.WebBasePath, sharedHTTPS); coverErr != nil {
		report.Ready = false
		report.Checks = append(report.Checks, domainPreflightCheck{
			Code: "invalid_config", Severity: "error", Domain: panel.WebDomain, Message: coverErr.Error(),
		})
	}
	if effective.Enabled {
		backend := domainfront.Backend{
			PanelPath:         panel.WebBasePath,
			SubscriptionPaths: []string{panel.SubPath, panel.SubJsonPath, panel.SubClashPath, "/assets/", clientPingPrefix},
		}
		for _, domain := range effective.Domains {
			if !domain.Enabled {
				continue
			}
			if coverErr := backend.ValidateCoverPaths(domain); coverErr != nil {
				report.Ready = false
				report.Checks = append(report.Checks, domainPreflightCheck{
					Code: "invalid_config", Severity: "error", Domain: domain.Name, Message: coverErr.Error(),
				})
			}
		}
	}
	augmentDomainPreflightWithNodeEvidence(ctx, cfg, &report)
	return report, nil
}

func probeDomainPort(ctx context.Context, listen string, port int) error {
	var config net.ListenConfig
	listener, err := config.Listen(ctx, "tcp", net.JoinHostPort(listen, strconv.Itoa(port)))
	if err != nil {
		return err
	}
	return listener.Close()
}

func runDomainPreflight(
	ctx context.Context,
	cfg domainfront.DomainFrontConfig,
	files map[string]domainfront.CertificateFiles,
	old domainfront.DomainFrontConfig,
	previousRunning bool,
	deps preflightDeps,
) domainPreflightReport {
	result := domainPreflightReport{Ready: true, CheckedAt: time.Now().Unix(), Checks: []domainPreflightCheck{}}
	add := func(code, severity, name, message string, addresses ...string) {
		if severity == "error" {
			result.Ready = false
		}
		result.Checks = append(result.Checks, domainPreflightCheck{
			Code: code, Severity: severity, Domain: name, Message: message, Addresses: addresses,
		})
	}
	// Validation normalizes a copy; do not change the UI's submitted draft.
	cfg.Domains = append([]domainfront.DomainFrontDomain(nil), cfg.Domains...)
	if err := validateDomainPanelExposure(cfg); err != nil {
		add("panel_forbidden", "error", "", err.Error())
		return result
	}
	if err := cfg.ValidateWithCertificates(files); err != nil {
		add("invalid_config", "error", "", err.Error())
		return result
	}
	if !cfg.Enabled {
		add("gateway_disabled", "info", "", "The gateway is disabled; no listeners or domain probes are required.")
		return result
	}
	if cfg.DNS01Provider != "" && cfg.UsesManagedCertificates(files) &&
		deps.dnsCredentialConfigured != nil && !deps.dnsCredentialConfigured(cfg.DNS01Provider) {
		add("dns01_credentials_missing", "error", "", "Selected DNS-01 provider requires a scoped API token configured on this server.")
	}
	local := make([]domainfront.DomainFrontDomain, 0, len(cfg.Domains))
	for _, domain := range cfg.Domains {
		if !domain.Enabled {
			continue
		}
		if domain.Mode == "cert_only" {
			add("certificate_only", "info", domain.Name, "CertMagic issues and renews this certificate via DNS-01 on the controlling node without binding HTTP or HTTPS.")
			continue
		}
		if domain.Mode == "shared_sni" {
			add("remote_sni", "info", domain.Name, "This SNI is managed on another node; its private key stays on that node.")
			continue
		}
		local = append(local, domain)
	}
	if len(local) == 0 {
		add("no_local_domains", "info", "", "There are no enabled local gateway domains.")
		return result
	}
	if deps.telemtCover != "" && cfg.HTTPSPort == 443 {
		add("telemt_port_conflict", "error", "", fmt.Sprintf("Telemt WEB owns TCP 443 for %s. Reuse its SNI or select a different HTTPS gateway port.", deps.telemtCover))
	}
	if deps.probePort != nil {
		for _, entry := range []struct {
			name  string
			port  int
			owned bool
		}{
			{"HTTP", cfg.HTTPPort, previousRunning && old.Enabled && old.Listen == cfg.Listen && old.HTTPPort == cfg.HTTPPort},
			{"HTTPS", cfg.HTTPSPort, previousRunning && old.Enabled && old.Listen == cfg.Listen && old.HTTPSPort == cfg.HTTPSPort},
		} {
			if entry.owned {
				add("port_owned", "info", "", fmt.Sprintf("%s TCP %d is already used by the running domain gateway.", entry.name, entry.port))
			} else if err := deps.probePort(ctx, cfg.Listen, entry.port); err != nil {
				// Existing panel/subscription listeners may be intentionally
				// shared with the gateway. Do not mark this as a hard error.
				add("port_unavailable", "warning", "", fmt.Sprintf("%s TCP %d could not be bound (%s); check for a listener conflict or compatible shared listener.", entry.name, entry.port, err))
			}
		}
	}
	if cfg.DNS01Provider == "" && cfg.HTTPPort != 80 {
		for _, domain := range local {
			if domain.TLS == "certmagic" || domain.TLS == "auto" && files[domain.Name].CertFile == "" {
				add("http01_port", "warning", "", "Automatic HTTP-01 validation normally requires public TCP 80; verify external NAT or use another supported challenge method.")
				break
			}
		}
	}
	for _, domain := range local {
		if domain.TLS != "manual" {
			continue
		}
		pair, err := tls.LoadX509KeyPair(domain.CertFile, domain.KeyFile)
		if err != nil || len(pair.Certificate) == 0 {
			add("manual_certificate_unreadable", "error", domain.Name, "The manual TLS certificate or private key cannot be loaded.")
			continue
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			add("manual_certificate_invalid", "error", domain.Name, "The manual TLS certificate cannot be parsed.")
			continue
		}
		if leaf.VerifyHostname(domain.Name) != nil {
			add("manual_certificate_hostname", "error", domain.Name, "The manual TLS certificate does not cover this hostname.")
		}
		if time.Now().Before(leaf.NotBefore) || !time.Now().Before(leaf.NotAfter) {
			add("manual_certificate_expired", "error", domain.Name, "The manual TLS certificate is not currently valid.")
		} else if time.Until(leaf.NotAfter) < 30*24*time.Hour {
			add("manual_certificate_expiring", "warning", domain.Name, "The manual TLS certificate expires within 30 days.")
		}
	}
	if deps.lookup == nil {
		return result
	}
	// Bound request duration and concurrency; DNS is never used to dial a
	// resolved IP from this endpoint, avoiding an SSRF network primitive.
	checkCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	type dnsResult struct {
		ips     []net.IPAddr
		err     error
		checked bool
	}
	answers := make([]dnsResult, len(local))
	jobs := make(chan int)
	var workers sync.WaitGroup
	for i := 0; i < 4 && i < len(local); i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for index := range jobs {
				ips, err := deps.lookup(checkCtx, local[index].Name)
				answers[index] = dnsResult{ips: ips, err: err, checked: true}
			}
		}()
	}
dispatch:
	for index := range local {
		if strings.HasPrefix(local[index].Name, "*.") {
			continue // wildcard DNS A record is not meaningful
		}
		select {
		case jobs <- index:
		case <-checkCtx.Done():
			break dispatch
		}
	}
	close(jobs)
	workers.Wait()
	for i, domain := range local {
		if strings.HasPrefix(domain.Name, "*.") {
			add("wildcard_dns01", "info", domain.Name, "DNS-01 validates the wildcard via a temporary TXT record. Individual wildcard subdomain A/AAAA records cannot be established from this draft.")
			continue
		}
		answer := answers[i]
		if !answer.checked {
			continue
		}
		var dnsErr *net.DNSError
		if (answer.err == nil && len(answer.ips) == 0) || (errors.As(answer.err, &dnsErr) && dnsErr.IsNotFound) {
			message := "Check the hostname and publish an A, AAAA or CNAME record before using it for HTTPS."
			if domain.TLS == "certmagic" || (domain.TLS == "auto" && files[domain.Name].CertFile == "") {
				if cfg.DNS01Provider == "" {
					message = "Publish a public DNS address before requesting a certificate with HTTP-01 or TLS-ALPN-01."
				} else {
					message += " DNS-01 issuance can proceed using the challenge TXT record."
				}
			}
			add("dns_missing", "warning", domain.Name, message)
			continue
		}
		if answer.err != nil {
			add("dns_lookup_failed", "warning", domain.Name, fmt.Sprintf("DNS lookup failed: %s", answer.err))
			continue
		}
		addresses := make([]string, 0, len(answer.ips))
		hasPublic := false
		for _, entry := range answer.ips {
			addresses = append(addresses, entry.IP.String())
			if entry.IP.IsGlobalUnicast() && !entry.IP.IsPrivate() && !entry.IP.IsLoopback() {
				hasPublic = true
			}
		}
		if !hasPublic {
			add("dns_private", "warning", domain.Name, "DNS resolves only to non-public addresses.", addresses...)
		} else {
			add("dns_resolved", "info", domain.Name, "DNS A/AAAA records were resolved. This does not prove the server IP, HTTP-01 reachability or TLS readiness.", addresses...)
		}
	}
	if errors.Is(checkCtx.Err(), context.DeadlineExceeded) {
		add("dns_timeout", "warning", "", "Some DNS lookups exceeded the diagnostic deadline.")
	}
	return result
}
