package olcrtc

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
)

const migrationSnapshotsDir = "snapshots"

// A preparation is a backup, not the live native store. Use a separate
// directory for each exact source generation so normal Manager edits or
// accounting updates cannot permanently block subsequent preparation.
// Never expose the digest (derived from secret-bearing JSON) through HTTP.
func migrationSnapshotRoot(root string, doc *roomDocument) string {
	sum := sha256.Sum256(doc.source)
	return filepath.Join(root, migrationSnapshotsDir, hex.EncodeToString(sum[:]))
}

// A status request must not create files or follow a redirected directory.
// The dedicated preparation root and all its descendants must be private.
func checkMigrationPrivateDir(path string) error {
	if !filepath.IsAbs(path) || nativeAccountingInsideLegacy(filepath.Clean(path)) {
		return errors.New("invalid OlcRTC preparation directory")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return errors.New("OlcRTC preparation directory must be private")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != filepath.Clean(path) {
		return errors.New("OlcRTC preparation directory was redirected")
	}
	return nil
}

func ensureMigrationSnapshotRoot(root string, doc *roomDocument) (string, error) {
	destination := migrationSnapshotRoot(root, doc)
	for _, dir := range []string{root, filepath.Join(root, migrationSnapshotsDir), destination} {
		if err := checkMigrationPrivateDir(dir); errors.Is(err, os.ErrNotExist) {
			// Only the fixed administrative root may require new parents.
			if dir == root {
				err = os.MkdirAll(dir, 0o700)
			} else {
				err = os.Mkdir(dir, 0o700)
			}
			if err != nil && !errors.Is(err, os.ErrExist) {
				return "", err
			}
		}
		if err := checkMigrationPrivateDir(dir); err != nil {
			return "", err
		}
		// Ensure each directory entry is durable, even after an interrupted
		// previous attempt. The snapshot itself is synced by the store.
		if err := syncNativeAccountingDir(filepath.Dir(dir)); err != nil {
			return "", err
		}
	}
	return destination, nil
}

// MigrationCopyState describes an exact, independent point-in-time copy.
// It intentionally says nothing about engine verification or cutover readiness.
type MigrationCopyState string

const (
	migrationCopyRequired    MigrationCopyState = "required"
	migrationCopyCurrent     MigrationCopyState = "current"
	migrationCopyUnavailable MigrationCopyState = "unavailable"
)

func readMigrationCopyState(source, root string, doc *roomDocument) MigrationCopyState {
	destination := migrationSnapshotRoot(root, doc)
	for _, dir := range []string{root, filepath.Join(root, migrationSnapshotsDir), destination} {
		if err := checkMigrationPrivateDir(dir); errors.Is(err, os.ErrNotExist) {
			return migrationCopyRequired
		} else if err != nil {
			return migrationCopyUnavailable
		}
	}
	path := filepath.Join(destination, "native-accounting.json")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return migrationCopyRequired
	}
	if err != nil || doc.verifySnapshot(path) != nil {
		return migrationCopyUnavailable
	}
	live, err := os.Stat(source)
	if err != nil || os.SameFile(info, live) {
		return migrationCopyUnavailable
	}
	// The Manager may update counters while the preview is being checked.
	// Report a current copy only if the inspected source still matches.
	if err := doc.checkLiveMigrationSource(source); err != nil {
		return migrationCopyRequired
	}
	return migrationCopyCurrent
}
