package service

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	sharedIngressUnit       = "3x-ui-shared-ingress.service"
	sharedIngressConfigPath = "/etc/x-ui/shared-ingress/haproxy.cfg"
)

type SharedIngressValidation struct {
	Preview         SharedIngressPreview `json:"preview"`
	Valid           bool                 `json:"valid"`
	Systemd         bool                 `json:"systemd"`
	UnitName        string               `json:"unitName"`
	Unit            string               `json:"unit,omitempty"`
	Diagnostic      string               `json:"diagnostic,omitempty"`
	ActivationReady bool                 `json:"activationReady"`
}

// Only validate the current database-derived config; never execute arbitrary
// HAProxy syntax sent by a client. No system service or persistent file changes.
func ValidateSharedIngress(ctx context.Context, req SharedIngressRequest) (SharedIngressValidation, error) {
	out := SharedIngressValidation{UnitName: sharedIngressUnit}
	preview, err := PreviewSharedIngress(req)
	out.Preview = preview
	if err != nil {
		return out, err
	}
	_, systemdErr := exec.LookPath("systemctl")
	out.Systemd = systemdErr == nil
	if len(preview.Routes) == 0 || preview.Config == "" {
		out.Diagnostic = "select compatible local inbounds before validation"
		return out, nil
	}
	binary, err := exec.LookPath("haproxy")
	if err != nil {
		out.Diagnostic = "HAProxy executable not installed"
		return out, nil
	}
	binary, err = filepath.Abs(binary)
	if err != nil {
		return out, err
	}
	out.Unit, err = renderSharedIngressUnit(binary)
	if err != nil {
		return out, err
	}
	out.Diagnostic, err = checkSharedIngressBinary(ctx, binary, preview.Config)
	if err != nil {
		return out, nil
	}
	out.Valid = true
	// A successful syntax check is not deployment approval. The lifecycle
	// must first reserve the selected TCP port and protect backend identities.
	return out, nil
}

var sharedIngressBinaryPath = regexp.MustCompile(`^/[-A-Za-z0-9_./]+$`)

func renderSharedIngressUnit(binary string) (string, error) {
	if !sharedIngressBinaryPath.MatchString(binary) || filepath.Clean(binary) != binary || filepath.Base(binary) != "haproxy" {
		return "", fmt.Errorf("unsafe HAProxy executable path")
	}
	return "[Unit]\nDescription=3X-UI independent shared VPN ingress\nAfter=network-online.target\nWants=network-online.target\n\n" +
		"[Service]\nType=simple\nExecStartPre=" + binary + " -c -f " + sharedIngressConfigPath + "\n" +
		"ExecStart=" + binary + " -W -db -f " + sharedIngressConfigPath + "\n" +
		"Restart=on-failure\nRestartSec=3\nLimitNOFILE=65536\n" +
		"NoNewPrivileges=yes\nPrivateTmp=yes\nProtectSystem=strict\nProtectHome=yes\n" +
		"CapabilityBoundingSet=CAP_NET_BIND_SERVICE\n" +
		"\n[Install]\nWantedBy=multi-user.target\n", nil
}

func checkSharedIngressBinary(ctx context.Context, binary, config string) (string, error) {
	dir, err := os.MkdirTemp("", "xui-shared-ingress-check-")
	if err != nil {
		return err.Error(), err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "haproxy.cfg")
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		return err.Error(), err
	}
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	data, err := exec.CommandContext(check, binary, "-c", "-f", path).CombinedOutput()
	diagnostic := strings.TrimSpace(string(data))
	if len(diagnostic) > 8192 {
		diagnostic = diagnostic[:8192]
	}
	if err != nil {
		if diagnostic == "" {
			diagnostic = err.Error()
		}
		return diagnostic, err
	}
	if diagnostic == "" {
		diagnostic = "HAProxy configuration is valid"
	}
	return diagnostic, nil
}
