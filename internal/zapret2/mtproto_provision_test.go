package zapret2

import (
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
