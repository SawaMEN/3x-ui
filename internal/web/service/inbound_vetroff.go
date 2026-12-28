package service

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/database/model"
	"github.com/SawaMEN/3x-ui/v3/internal/domainfront"
	"github.com/SawaMEN/3x-ui/v3/internal/externalvpn"
	"github.com/SawaMEN/3x-ui/v3/internal/web/runtime"
)

func prepareVetroff(ib *model.Inbound, previous string) error {
	var settings externalvpn.Settings
	if err := json.Unmarshal([]byte(ib.Settings), &settings); err != nil {
		return err
	}
	// Only replace managed fields. The runtime view of a client omits the
	// subscription metadata held in the original panel record.
	var original map[string]json.RawMessage
	if err := json.Unmarshal([]byte(ib.Settings), &original); err != nil {
		return err
	}
	if original == nil {
		return fmt.Errorf("VetroffProxy requires settings")
	}
	var old externalvpn.Settings
	if previous != "" {
		_ = json.Unmarshal([]byte(previous), &old)
	}
	if settings.Vetroff == nil {
		defaults := externalvpn.DefaultVetroffSettings()
		settings.Vetroff = &defaults
	}
	v := settings.Vetroff
	if v.BrowserProfile == "" {
		v.BrowserProfile = "auto"
	}
	if v.H3Listen != "" {
		v.HTTP3 = true
	}
	if v.Transport == "vat" {
		// Both listeners must terminate on one authenticated Bond session.
		v.HTTP3, v.Bond, v.EnableUDP = true, true, false
		if v.BondUpstream == "" {
			v.BondHub = true
		}
	}
	if strings.HasPrefix(v.Transport, "h3-") {
		v.HTTP3 = true
	}
	settings.Hostname = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(settings.Hostname)), ".")
	switch v.Security {
	case "reality":
		settings.Certificate, settings.PrivateKey = "", ""
		delete(original, "certificatePEM")
		delete(original, "privateKeyPEM")
		if err := v.PrepareReality(old.Vetroff); err != nil {
			return err
		}
	case "", "tls":
		v.Security, v.RealityPrivateKey, v.RealityShortID = "tls", "", ""
		if err := prepareVetroffTLS(ib, &settings, old); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown VetroffProxy security mode")
	}
	for key, value := range map[string]any{
		"hostname": settings.Hostname, "certificate": settings.Certificate,
		"privateKey": settings.PrivateKey, "vetroff": v,
	} {
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		original[key] = raw
	}
	raw, err := json.Marshal(original)
	if err != nil {
		return err
	}
	ib.Settings = string(raw)
	return externalvpn.PrepareAdditional(ib, previous)
}

func prepareVetroffTLS(ib *model.Inbound, settings *externalvpn.Settings, old externalvpn.Settings) error {
	v := settings.Vetroff
	settings.Certificate = strings.TrimSpace(settings.Certificate)
	settings.PrivateKey = strings.TrimSpace(settings.PrivateKey)
	// An unchanged managed pair should follow certificate rotation.
	unchangedManaged := v.AutoTLS && old.Vetroff != nil && old.Vetroff.AutoTLS &&
		settings.Certificate == old.Certificate && settings.PrivateKey == old.PrivateKey
	v.AutoTLS = settings.Certificate == "" && settings.PrivateKey == "" || unchangedManaged
	if (settings.Certificate == "") != (settings.PrivateKey == "") {
		return fmt.Errorf("VetroffProxy requires both TLS certificate and private key paths")
	}
	return resolveVetroffTLS(ib, settings)
}

// A node inventory is only a hint. ResolveTLSCertificate must still confirm
// the exact pair on the selected node before its paths can be used.
func vetroffNodeDomain(sites []runtime.RemoteManagedSNI, now int64) (string, error) {
	var selected string
	for _, site := range sites {
		if !managedNodeCertificateSourceSupported(site.Source) || site.ExpiresAt <= now {
			continue
		}
		name, err := distributionDomain(site.Name)
		if err != nil || net.ParseIP(name) != nil {
			continue
		}
		if selected != "" && selected != name {
			return "", fmt.Errorf("VetroffProxy: multiple TLS domains on the selected node, choose an SNI")
		}
		selected = name
	}
	if selected == "" {
		return "", fmt.Errorf("VetroffProxy: no valid TLS domain on the selected node, specify an SNI and prepare a certificate")
	}
	return selected, nil
}

func resolveVetroffTLS(ib *model.Inbound, settings *externalvpn.Settings) error {
	if !settings.Vetroff.AutoTLS {
		if settings.Hostname == "" && (ib.NodeID == nil || *ib.NodeID == 0) {
			settings.Hostname = certificateHost(settings.Certificate, "")
		}
		return nil
	}
	host := settings.Hostname
	if host == "" && settings.Vetroff.PublicServer != "" {
		if u, err := url.Parse(settings.Vetroff.PublicServer); err == nil && net.ParseIP(u.Hostname()) == nil {
			host = strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		}
	}
	if host == "" {
		candidate := strings.TrimSuffix(strings.ToLower(strings.Trim(strings.TrimSpace(ib.ShareAddr), "[]")), ".")
		if net.ParseIP(candidate) == nil && !strings.ContainsAny(candidate, "/: ") {
			host = candidate
		}
	}
	if ib.NodeID != nil && *ib.NodeID != 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if host == "" {
			remote, err := verifiedCertificateNode(*ib.NodeID)
			if err != nil {
				return fmt.Errorf("VetroffProxy: cannot verify the selected node: %w", err)
			}
			sites, err := remote.ListManagedSNI(ctx)
			if err != nil {
				return fmt.Errorf("VetroffProxy: cannot list TLS domains on the selected node: %w", err)
			}
			host, err = vetroffNodeDomain(sites, time.Now().Unix())
			if err != nil {
				return err
			}
		}
		cert, err := ResolveTLSCertificate(ctx, *ib.NodeID, host, false)
		if err != nil {
			return fmt.Errorf("VetroffProxy: no valid matching TLS certificate on the selected node: %w", err)
		}
		settings.Hostname, settings.Certificate, settings.PrivateKey = cert.Domain, cert.CertFile, cert.KeyFile
		return nil
	}
	svc := &SettingService{}
	all, err := svc.GetAllSetting()
	if err != nil {
		return err
	}
	type tlsCandidate struct {
		domainfront.CertificateFiles
		hostname string
	}
	candidates := []tlsCandidate{
		{domainfront.CertificateFiles{CertFile: all.WebCertFile, KeyFile: all.WebKeyFile}, all.WebDomain},
		{domainfront.CertificateFiles{CertFile: all.SubCertFile, KeyFile: all.SubKeyFile}, all.SubDomain},
	}
	if cfg, err := svc.GetDomainFrontConfig(); err == nil {
		files, _, err := svc.domainCertificateFiles(cfg)
		if err == nil {
			for _, domain := range cfg.Domains {
				if domain.Enabled {
					if f, ok := files[domain.Name]; ok {
						candidates = append(candidates, tlsCandidate{f, domain.Name})
					}
				}
			}
		}
	}
	for _, candidate := range candidates {
		if candidate.CertFile == "" || candidate.KeyFile == "" {
			continue
		}
		pair, err := tls.LoadX509KeyPair(candidate.CertFile, candidate.KeyFile)
		if err != nil || len(pair.Certificate) == 0 {
			continue
		}
		cert, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil || time.Now().Before(cert.NotBefore) || !time.Now().Before(cert.NotAfter) {
			continue
		}
		name := host
		if name == "" {
			name = candidate.hostname
		}
		if name == "" {
			for _, dns := range cert.DNSNames {
				if !strings.Contains(dns, "*") {
					name = dns
					break
				}
			}
		}
		if name == "" || cert.VerifyHostname(name) != nil {
			continue
		}
		settings.Hostname, settings.Certificate, settings.PrivateKey = name, candidate.CertFile, candidate.KeyFile
		return nil
	}
	if host != "" {
		if managed, err := ResolveLocalTLSCertificate(context.Background(), host, false); err == nil {
			settings.Hostname, settings.Certificate, settings.PrivateKey = managed.Domain, managed.CertFile, managed.KeyFile
			return nil
		}
	}
	return fmt.Errorf("VetroffProxy: no valid matching panel/domain TLS certificate; configure HTTPS or enter certificate and key paths")
}
