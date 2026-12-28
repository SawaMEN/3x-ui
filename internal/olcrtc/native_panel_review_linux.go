//go:build linux

package olcrtc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AcknowledgeNativeAccounting is an offline administrator operation. It
// accepts the last durable checkpoint rather than claiming that missing
// counters can be reconstructed. It never resets usage or starts the engine.
func AcknowledgeNativeAccounting(ctx context.Context) (string, error) {
	if os.Geteuid() != 0 {
		return "", errors.New("OlcRTC accounting review requires root")
	}
	if err := privateNativePanelRoot(); err != nil {
		return "", err
	}
	if nativePanelMode() != "active" && nativePanelMode() != "removed" {
		return "", errors.New("OlcRTC accounting review requires an active or removed native installation")
	}
	return acknowledgeNativeAccounting(ctx, nativePanelRoot, verifyNativeReviewStopped)
}

func verifyNativeReviewStopped(ctx context.Context, rooms string) error {
	stopped, err := nativeLegacyStopped(ctx)
	if err != nil || !stopped {
		return errors.New("stop all OlcRTC processes and the legacy Manager before offline configuration or accounting review")
	}
	// A stale journal is evidence of a possibly unretired generation.
	// Keep it intact for manual reconciliation; never delete it blindly.
	entries, err := os.ReadDir(rooms)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), nativeIsolationDirPrefix) {
			return errors.New("OlcRTC isolation journals remain; reconcile owned resources before offline configuration or accounting review")
		}
	}
	// Check the host even when there are no journals, to exclude orphaned
	// links from an interrupted or externally modified deployment.
	data, err := nativeIPCommand(ctx, "-j", "-d", "link", "show")
	if err != nil || len(data) > 4<<20 {
		return errors.New("cannot verify OlcRTC host interfaces")
	}
	var links []nativeLinuxLink
	if err := json.Unmarshal(data, &links); err != nil || links == nil {
		return errors.New("cannot verify OlcRTC host interfaces")
	}
	for _, link := range links {
		if strings.HasPrefix(link.Alias, nativeInterfaceAliasPrefix) || strings.HasPrefix(link.Name, "o3h") || strings.HasPrefix(link.Name, "o3p") {
			return errors.New("OlcRTC isolation interfaces remain; offline operation refused")
		}
	}
	data, err = nativeNFT(ctx, "", "-j", "list", "tables")
	if err != nil || len(data) > 1<<20 {
		return errors.New("cannot verify OlcRTC firewall tables")
	}
	var tables struct {
		Objects []struct {
			Table *struct {
				Family string `json:"family"`
				Name   string `json:"name"`
			} `json:"table"`
		} `json:"nftables"`
	}
	if err := json.Unmarshal(data, &tables); err != nil || tables.Objects == nil {
		return errors.New("cannot verify OlcRTC firewall tables")
	}
	for _, object := range tables.Objects {
		if object.Table != nil && object.Table.Family == "inet" && strings.HasPrefix(object.Table.Name, "olc3_") {
			return errors.New("OlcRTC isolation firewall tables remain; offline operation refused")
		}
	}
	return nil
}

// The root and ownership check are injected only for package tests. The
// exported entry point always uses the canonical store and Linux checks.
func acknowledgeNativeAccounting(ctx context.Context, root string, verifyStopped func(context.Context, string) error) (string, error) {
	marker := filepath.Join(root, "accounting-review-required")
	info, err := os.Lstat(marker)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() == 0 || info.Size() > 8192 {
		return "", errors.New("OlcRTC accounting review marker is missing or invalid")
	}
	store, err := openNativeAccountingStore(filepath.Join(root, "store"), nil)
	if err != nil {
		return "", err
	}
	release, err := acquireNativeRuntimeLease(ctx, store)
	if err != nil {
		return "", err
	}
	defer release()
	if err := verifyStopped(ctx, filepath.Join(root, "rooms")); err != nil {
		return "", err
	}
	unlock, err := store.lock(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	doc, err := store.read()
	if err != nil {
		return "", err
	}
	if _, err := planNativeInterfaceAdmission(doc, filepath.Join(root, "rooms"), time.Now()); err != nil {
		return "", err
	}
	source, err := doc.nativeAccountingSource()
	if err != nil {
		return "", err
	}
	if source != "" {
		if _, err := doc.accountNativeUsageFrom(source, nil); err != nil {
			return "", err
		}
	}
	// Recheck the marker after acquiring both locks.
	current, err := os.Lstat(marker)
	if err != nil || !os.SameFile(info, current) {
		return "", errors.New("OlcRTC review marker changed during recovery")
	}
	detail, err := os.ReadFile(marker)
	if err != nil || len(detail) == 0 || len(detail) > 8192 {
		return "", errors.New("cannot read OlcRTC accounting review marker")
	}
	backup, err := os.MkdirTemp(root, "accounting-reviewed-")
	if err != nil {
		return "", err
	}
	// Keep the last accepted ledger and original diagnostic private and
	// durable. Any failure before removing the marker leaves admission closed.
	if err := doc.snapshotTo(filepath.Join(backup, "native-accounting.json")); err != nil {
		return "", err
	}
	if err := publishNativePanelFile(filepath.Join(backup, filepath.Base(marker)), bytes.NewReader(detail), 0o600); err != nil {
		return "", err
	}
	record := "Administrator accepted the last durable checkpoint; missing traffic, if any, was not reconstructed. UTC: " + time.Now().UTC().Format(time.RFC3339) + "\n"
	if err := publishNativePanelFile(filepath.Join(backup, "review.txt"), strings.NewReader(record), 0o600); err != nil {
		return "", err
	}
	if err := syncNativeAccountingDir(root); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := os.Remove(marker); err != nil {
		return "", err
	}
	return backup, syncNativeAccountingDir(root)
}
