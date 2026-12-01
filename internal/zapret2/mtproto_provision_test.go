package zapret2

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestProvisionDelayBounded(t *testing.T) {
	for _, tc := range []struct {
		n    int
		want time.Duration
	}{{0, 0}, {1, time.Minute}, {2, 2 * time.Minute}, {5, 15 * time.Minute}, {100, 15 * time.Minute}} {
		if got := provisionDelay(tc.n); got != tc.want {
			t.Fatalf("delay %d: %s", tc.n, got)
		}
	}
}

func TestEnsureInstalledDoesNotUpgrade(t *testing.T) {
	if !supported() {
		t.Skip("Linux architecture")
	}
	t.Setenv("XUI_BIN_FOLDER", t.TempDir())
	archive := fixtureArchive(t, "zapret2-v9.9.9")
	sum := sha256.Sum256(archive)
	mockOfficialRelease(t, archive, fmt.Sprintf("sha256:%x", sum))
	if err := EnsureInstalled(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(Directory(), "version"), []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	client = &http.Client{Transport: zapret2RoundTrip(func(req *http.Request) (*http.Response, error) {
		t.Errorf("installed component must not access network: %s", req.URL)
		return nil, fmt.Errorf("unexpected network request")
	})}
	if err := EnsureInstalled(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(Directory(), "version")); err != nil || string(got) != "existing" {
		t.Fatalf("changed existing installation: %s %v", got, err)
	}
}
