package zapret2

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestMTProtoMissingComponentNeverInstalls(t *testing.T) {
	t.Setenv("XUI_BIN_FOLDER", t.TempDir())
	previous := client
	t.Cleanup(func() { client = previous })
	client = &http.Client{Transport: zapret2RoundTrip(func(req *http.Request) (*http.Response, error) {
		t.Errorf("MTProto status must not access the network: %s", req.URL)
		return nil, fmt.Errorf("unexpected network request")
	})}
	for i := 0; i < 3; i++ {
		status := MTProtoProvisionStatus()
		if status.State != "missing" || !strings.Contains(status.Error, "Installation and update of components") {
			t.Fatalf("unexpected missing component status: %+v", status)
		}
	}
	if _, err := os.Stat(Directory()); !os.IsNotExist(err) {
		t.Fatalf("status unexpectedly created component directory: %v", err)
	}
}

func TestMTProtoStatusObservesManualInstallation(t *testing.T) {
	if !supported() {
		t.Skip("Linux architecture")
	}
	t.Setenv("XUI_BIN_FOLDER", t.TempDir())
	if got := MTProtoProvisionStatus(); got.State != "missing" {
		t.Fatalf("unexpected initial status: %+v", got)
	}
	archive := fixtureArchive(t, "zapret2-v9.9.9")
	sum := sha256.Sum256(archive)
	mockOfficialRelease(t, archive, fmt.Sprintf("sha256:%x", sum))
	if _, err := Update(context.Background()); err != nil {
		t.Fatal(err)
	}
	client = &http.Client{Transport: zapret2RoundTrip(func(req *http.Request) (*http.Response, error) {
		t.Errorf("installed status must not access the network: %s", req.URL)
		return nil, fmt.Errorf("unexpected network request")
	})}
	want := "installed"
	if HostReadiness() != nil {
		want = "unsupported"
	}
	if got := MTProtoProvisionStatus(); got.State != want {
		t.Fatalf("status after manual install: %+v, want %s", got, want)
	}
}
