package externalvpn

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func vetroffEnvironment() []string {
	return append(os.Environ(), "VETROFF_PROBE_KEY=", "VETROFF_USER=", "VETROFF_PASSWORD=", "VETROFF_SOCKS_USER=", "VETROFF_SOCKS_PASSWORD=")
}

// Validate locally with the installed core. Report recognized check names
// only, never raw command output, credentials or private paths.
func checkVetroffConfig(parent context.Context, binary string, args ...string) error {
	return checkVetroffRuntime(parent, binary, nil, args...)
}

type vetroffRuntimeProfile struct {
	Bond      bool   `json:"bond"`
	Transport string `json:"transport"`
}

func checkVetroffRuntime(parent context.Context, binary string, client *vetroffRuntimeProfile, args ...string) error {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, append([]string{"check-config", "--json"}, args...)...)
	cmd.Dir = filepath.Dir(binary)
	cmd.Env = vetroffEnvironment()
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return fmt.Errorf("VetroffProxy check-config: %w", ctx.Err())
	}
	var report struct {
		Settings vetroffRuntimeProfile `json:"settings"`
		Schema   int                   `json:"schema"`
		Role     string                `json:"role"`
		OK       bool                  `json:"ok"`
		Checks   []struct {
			Code string `json:"code"`
			OK   bool   `json:"ok"`
		} `json:"checks"`
	}
	role, required := "server", "server_config"
	if len(args) > 0 && args[0] == "--link-file" {
		role, required = "client", "client_profile"
	}
	if json.Unmarshal(out, &report) == nil && report.Schema == 1 && report.Role == role {
		verified := false
		for _, check := range report.Checks {
			if check.OK {
				verified = verified || check.Code == required
				continue
			}
			switch check.Code {
			case "server_config", "client_profile", "engine":
				return fmt.Errorf("VetroffProxy rejected %s: check core version (%s+) and supported transports", check.Code, minVetroffVersion)
			case "listen", "certificate", "access_policy", "access_state", "web_root", "cluster", "relay", "ca_file", "client_trust", "client_transport":
				return fmt.Errorf("VetroffProxy check-config failed: %s", check.Code)
			default:
				return fmt.Errorf("VetroffProxy rejected configuration")
			}
		}
		if err == nil && report.OK && verified {
			if client != nil {
				*client = report.Settings
			}
			return nil
		}
	}
	return fmt.Errorf("VetroffProxy check-config failed: verify the installed bundle")
}
