package zapret2

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"
)

// ProvisionStatus is local state only; polling it never contacts GitHub.
type ProvisionStatus struct {
	State   string    `json:"state"`
	Error   string    `json:"error,omitempty"`
	RetryAt time.Time `json:"retryAt,omitempty"`
}

var provisioning struct {
	sync.Mutex
	running  bool
	failures int
	retryAt  time.Time
	message  string
}

func provisionDelay(failures int) time.Duration {
	if failures < 1 {
		return 0
	}
	return min(time.Minute<<min(failures-1, 4), 15*time.Minute)
}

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

func MTProtoProvisionStatus() ProvisionStatus {
	provisioning.Lock()
	defer provisioning.Unlock()
	if Installed() {
		return ProvisionStatus{State: "installed"}
	}
	if err := HostReadiness(); err != nil {
		return ProvisionStatus{State: "unsupported", Error: err.Error()}
	}
	if provisioning.running {
		return ProvisionStatus{State: "installing"}
	}
	if provisioning.message != "" {
		return ProvisionStatus{State: "retry", Error: provisioning.message, RetryAt: provisioning.retryAt}
	}
	return ProvisionStatus{State: "missing"}
}

// RequestMTProtoProvision is called only for explicitly selected advanced or
// automatic profiles. Downloads are bounded, deduplicated and never block
// the traffic poll. The normal reconcile loop applies the result afterwards.
func RequestMTProtoProvision() ProvisionStatus {
	if status := MTProtoProvisionStatus(); status.State == "installed" || status.State == "unsupported" {
		return status
	}
	provisioning.Lock()
	if provisioning.running {
		provisioning.Unlock()
		return ProvisionStatus{State: "installing"}
	}
	if time.Now().Before(provisioning.retryAt) {
		s := ProvisionStatus{State: "retry", Error: provisioning.message, RetryAt: provisioning.retryAt}
		provisioning.Unlock()
		return s
	}
	provisioning.running = true
	provisioning.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		err := EnsureInstalled(ctx)
		provisioning.Lock()
		defer provisioning.Unlock()
		provisioning.running = false
		if err != nil {
			provisioning.failures++
			provisioning.retryAt = time.Now().Add(provisionDelay(provisioning.failures))
			provisioning.message = err.Error()
			return
		}
		provisioning.failures = 0
		provisioning.retryAt = time.Time{}
		provisioning.message = ""
	}()
	return ProvisionStatus{State: "installing"}
}
