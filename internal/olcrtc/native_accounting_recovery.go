package olcrtc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// recoverNativeAccounting restores an administrator-selected native backup
// into a separate private store. It never replaces an existing ledger or
// the legacy Manager configuration and never starts or stops services.
func recoverNativeAccounting(ctx context.Context, backupPath, root string) (*nativeAccountingStore, error) {
	if !filepath.IsAbs(backupPath) || !filepath.IsAbs(root) {
		return nil, errors.New("native accounting recovery requires absolute paths")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Lstat(backupPath)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("native accounting backup must be private and regular")
	}
	doc, err := loadRoomDocument(backupPath)
	if err != nil {
		return nil, err
	}
	report, err := inspectNativeMigration(doc, time.Now())
	if err != nil || report.invalid != 0 {
		return nil, errors.New("invalid native accounting recovery document")
	}
	source, err := doc.nativeAccountingSource()
	if err != nil {
		return nil, err
	}
	if source != "" {
		// Validate the full checkpoint set without changing the backup.
		if _, err := doc.accountNativeUsageFrom(source, nil); err != nil {
			return nil, err
		}
	}
	destination := filepath.Join(root, "native-accounting.json")
	if existing, err := os.Stat(destination); err == nil {
		if os.SameFile(info, existing) {
			return nil, errors.New("recovery destination aliases its backup")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	store, err := openNativeAccountingStore(root, doc)
	if err != nil {
		return nil, err
	}
	unlock, err := store.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := doc.verifySnapshot(store.path); err != nil {
		return nil, errors.New("existing recovery destination differs from backup")
	}
	restoredInfo, err := os.Stat(store.path)
	if err != nil {
		return nil, err
	}
	backupInfo, err := os.Lstat(backupPath)
	if err != nil || !backupInfo.Mode().IsRegular() || os.SameFile(backupInfo, restoredInfo) {
		return nil, errors.New("recovery backup is no longer independent")
	}
	latest, err := loadRoomDocument(backupPath)
	if err != nil || !bytes.Equal(latest.source, doc.source) {
		return nil, errors.New("recovery backup changed during restoration")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return store, nil
}
