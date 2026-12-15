package olcrtc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// The durable mode is independent of the installed engine. Removed retains
// client data, pending never falls back to the legacy writer.
const nativePanelRoot = "/var/lib/3x-ui/olcrtc-native"
const nativePanelStore = nativePanelRoot + "/store"
const nativePanelRooms = nativePanelRoot + "/rooms"
const nativePanelRecord = nativePanelRoot + "/engine-revision"
const nativePanelModePath = nativePanelRoot + "/mode"

var panelRuntimeContext, cancelPanelRuntime = context.WithCancel(context.Background())

func nativePanelMode() string {
	info, err := os.Lstat(nativePanelModePath)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > 32 {
		return "invalid"
	}
	data, err := os.ReadFile(nativePanelModePath)
	if err != nil {
		return "invalid"
	}
	switch mode := strings.TrimSpace(string(data)); mode {
	case "pending", "active", "removed":
		return mode
	default:
		return "invalid"
	}
}

func nativePanelEngine() string { return filepath.Join(binDir, "olcrtc") }

// Call once for the lifetime of the panel process, not on HTTP-only reloads.
func StartPanelRuntime() {
	if nativePanelMode() == "active" {
		_ = Start("restart")
	}
}

func ShutdownPanelRuntime() error {
	cancelPanelRuntime()
	operationMu.Lock()
	defer operationMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), nativeShutdownTimeout)
	defer cancel()
	return stopPanelNative(ctx)
}

func nativePanelDocument() (*roomDocument, error) {
	if nativePanelMode() != "active" {
		return nil, errors.New("OlcRTC native migration or installation is incomplete")
	}
	return (&nativeAccountingStore{path: filepath.Join(nativePanelStore, "native-accounting.json")}).read()
}
