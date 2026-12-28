package zapret2

import (
	"fmt"
	"os"
	"os/exec"
)

// ProvisionStatus is local state only; polling never downloads components.
type ProvisionStatus struct {
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

const missingComponentMessage = "Zapret2 is not installed. Open Advanced settings → Installation and update of components → Zapret2 → Install."

func HostReadiness() error {
	if !supported() {
		return fmt.Errorf("Zapret2 requires Linux amd64 or arm64")
	}
	if os.Geteuid() != 0 {
		return fmt.Errorf("Zapret2 requires root privileges")
	}
	if _, err := exec.LookPath("nft"); err != nil {
		return fmt.Errorf("nftables is required: %w", err)
	}
	return nil
}

// MTProtoProvisionStatus only observes the shared component installation.
// Installation and updates belong exclusively to the component manager.
func MTProtoProvisionStatus() ProvisionStatus {
	if !Installed() {
		return ProvisionStatus{State: "missing", Error: missingComponentMessage}
	}
	if err := HostReadiness(); err != nil {
		return ProvisionStatus{State: "unsupported", Error: err.Error()}
	}
	return ProvisionStatus{State: "installed"}
}
