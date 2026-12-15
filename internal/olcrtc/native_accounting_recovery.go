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
	if err := doc.confirmSnapshot(store.path); err != nil {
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

// confirmNativePublication verifies and synchronizes the visible document
// without replaying a configuration edit or replacing accounting history.
// The expected snapshot must be obtained by the lifecycle owner during
// recovery. This storage-only check does not authorize service startup.
func (s *nativeAccountingStore) confirmNativePublication(ctx context.Context, expected *roomDocument) (*roomDocument, error) {
	return s.confirmNativePublicationWithSync(ctx, expected, syncNativeAccountingDir)
}

func (s *nativeAccountingStore) confirmNativePublicationWithSync(ctx context.Context, expected *roomDocument, syncDir func(string) error) (*roomDocument, error) {
	if expected == nil {
		return nil, errors.New("missing OlcRTC recovery snapshot")
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	current, err := s.read()
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(current.source, expected.source) {
		return nil, errors.New("OlcRTC configuration changed during recovery")
	}
	report, err := inspectNativeMigration(current, time.Now())
	if err != nil || report.invalid != 0 {
		return nil, errors.New("invalid OlcRTC recovery configuration")
	}
	source, err := current.nativeAccountingSource()
	if err != nil {
		return nil, err
	}
	if source != "" {
		if _, err := current.accountNativeUsageFrom(source, nil); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.Open(s.path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := f.Sync(); err != nil {
		return nil, err
	}
	if err := syncDir(filepath.Dir(s.path)); err != nil {
		return nil, errors.Join(errNativePublicationUncertain, err)
	}
	return current, nil
}
