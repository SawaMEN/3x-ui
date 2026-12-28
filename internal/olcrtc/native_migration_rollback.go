package olcrtc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
)

// prepareNativeRollbackSnapshot retains the current native data before any
// service-level rollback. A stale legacy snapshot must not replace newly
// committed edits or usage. The caller must quiesce writers before using
// this assessment for a real cutover; it does not switch services.
//
// The recovery file contains the exact native JSON, including checkpoints.
// It is not a Manager-compatible export and must never replace its config.
func (s *nativeAccountingStore) prepareNativeRollbackSnapshot(ctx context.Context, expected *roomDocument, recoveryPath string) (bool, error) {
	if expected == nil || !filepath.IsAbs(recoveryPath) {
		return false, errors.New("invalid OlcRTC rollback snapshot request")
	}
	if nativeAccountingInsideLegacy(filepath.Clean(recoveryPath)) {
		return false, errors.New("rollback snapshot cannot target the legacy Manager directory")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return false, err
	}
	defer unlock()
	current, err := s.read()
	if err != nil {
		return false, err
	}
	// Require an existing private directory, resolved before publication.
	// This is an administrative backup, not a path supplied by a client.
	root, err := filepath.EvalSymlinks(filepath.Dir(recoveryPath))
	if err != nil {
		return false, err
	}
	if nativeAccountingInsideLegacy(root) {
		return false, errors.New("rollback snapshot cannot target the legacy Manager directory")
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return false, errors.New("rollback snapshot directory must be private")
	}
	path := filepath.Join(root, filepath.Base(recoveryPath))
	if _, err := os.Lstat(path); err == nil {
		// An identical backup can be reused after an interrupted request.
		if err := current.verifySnapshot(path); err != nil {
			return false, errors.New("existing rollback snapshot differs from current native data")
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if err := current.snapshotTo(path); err != nil {
			return false, err
		}
	} else {
		return false, err
	}
	// Reject aliases even if the bytes match. A backup must survive
	// subsequent writes, removals and recovery of the accounting store.
	sourceInfo, err := os.Stat(s.path)
	if err != nil {
		return false, err
	}
	backupInfo, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	if os.SameFile(sourceInfo, backupInfo) {
		return false, errors.New("rollback snapshot aliases the accounting store")
	}
	if err := current.confirmSnapshot(path); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return bytes.Equal(expected.source, current.source), nil
}
