package hiddify

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/SawaMEN/3x-ui/v3/internal/singbox"
)

// TestVetrOFFCandidatePanelContract deliberately retains every required panel
// capability. A standalone release must not replace the managed server core
// until it satisfies this contract; its exact binary digest is pinned in CI.
func TestVetrOFFCandidatePanelContract(t *testing.T) {
	binary := os.Getenv("VETROFF_TEST_BINARY")
	if binary == "" {
		t.Skip("set VETROFF_TEST_BINARY to the pinned release binary")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cfg := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfg, []byte(`{"outbounds":[{"type":"direct","tag":"direct"}],"route":{"final":"direct"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p := newVetrOFFCandidateProcess(cfg, binary)
	if _, err := p.Version(ctx); err != nil {
		t.Fatal(err)
	}
	if err := p.Validate(ctx); err != nil {
		t.Fatal(err)
	}
}

func candidateVersion() string {
	if version := os.Getenv("VETROFF_TEST_VERSION"); version != "" {
		return version
	}
	return VetrOFFTargetVersion
}

func newVetrOFFCandidateProcess(cfg, binary string) *singbox.Process {
	return newVetrOFFProcess(cfg, binary, candidateVersion(), true)
}

func TestVetrOFFManagedRuntimeProfile(t *testing.T) {
	binary := os.Getenv("VETROFF_TEST_BINARY")
	if binary == "" {
		t.Skip("set VETROFF_TEST_BINARY to the pinned release binary")
	}
	t.Setenv("XUI_OWNER_CORE", "")
	t.Setenv("XUI_BIN_FOLDER", filepath.Dir(binary))
	marker := filepath.Join(filepath.Dir(binary), "owner-core")
	previous, err := os.ReadFile(marker)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if writeErr := os.WriteFile(marker, []byte("vetroff\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	t.Cleanup(func() {
		if err == nil {
			_ = os.WriteFile(marker, previous, 0o600)
		} else {
			_ = os.Remove(marker)
		}
	})
	if GetBinaryPath() != binary {
		t.Fatalf("managed binary path = %q, want %q", GetBinaryPath(), binary)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cfg := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfg, []byte(`{"outbounds":[{"type":"direct","tag":"direct"}],"route":{"final":"direct"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p := NewProcess(cfg, true)
	if _, err := p.Version(ctx); err != nil {
		t.Fatal(err)
	}
	if err := p.Validate(ctx); err != nil {
		t.Fatal(err)
	}
}
