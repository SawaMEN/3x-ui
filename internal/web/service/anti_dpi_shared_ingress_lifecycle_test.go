package service

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAntiDPISharedIngressExclusiveWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	if err := sharedIngressWriteNew(path, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sharedIngressWriteNew(path, []byte("second"), 0o600); err == nil {
		t.Fatal("existing file overwritten")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "first" {
		t.Fatalf("existing file changed: %q (%v)", data, err)
	}
	link := filepath.Join(filepath.Dir(path), "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if err := sharedIngressWriteNew(link, []byte("third"), 0o600); err == nil {
		t.Fatal("symlink accepted")
	}
}
