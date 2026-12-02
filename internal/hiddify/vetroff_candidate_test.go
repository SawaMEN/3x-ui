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
	return "0.1.1"
}

func newVetrOFFCandidateProcess(cfg, binary string) *singbox.Process {
	return singbox.NewProcessWithOptions(cfg, singbox.ProcessOptions{
		Binary: binary, RunCommand: "srun", VersionPrefix: "VetrOFF-Core ",
		RequiredVersion: candidateVersion(), RequiredTags: requiredBuildTags,
		RequiredAnyTags: []string{"with_purego", "with_musl"},
		Name: "VetrOFF-Core", MASQUE: true,
	}, true)
}
