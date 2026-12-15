package olcrtc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// prepareNativeMigrationCopy stages data only. It never switches a service,
// edits the source file or authorizes starting rooms. The caller must pass
// the exact source document that was inspected, then repeat validation at
// the eventual cutover while the legacy writer is quiescent.
func prepareNativeMigrationCopy(ctx context.Context, sourcePath, root string, expected *roomDocument) (*nativeAccountingStore, nativeMigrationReport, error) {
	var report nativeMigrationReport
	if expected == nil {
		return nil, report, errors.New("missing OlcRTC migration source")
	}
	if err := ctx.Err(); err != nil {
		return nil, report, err
	}
	// Reparse the bytes that will actually be copied, not mutable typed
	// fields from a previously constructed document.
	doc, err := parseRoomDocument(expected.source)
	if err != nil {
		return nil, report, err
	}
	report, err = inspectLegacyMigration(doc, time.Now())
	if err != nil {
		return nil, report, err
	}
	if report.invalid != 0 {
		return nil, report, errors.New("invalid OlcRTC migration configuration")
	}
	if err := doc.checkLiveMigrationSource(sourcePath); err != nil {
		return nil, report, err
	}
	// Reject an alias of the source before opening the destination. An
	// apparently valid copy must never become a handle to the live file.
	sourceInfo, err := os.Stat(sourcePath)
	if err != nil {
		return nil, report, err
	}
	destination := filepath.Join(root, "native-accounting.json")
	if destinationInfo, err := os.Stat(destination); err == nil {
		if os.SameFile(sourceInfo, destinationInfo) {
			return nil, report, errors.New("OlcRTC migration destination aliases the source")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, report, err
	}
	// Never overwrite an existing destination, even when it contains an
	// older valid copy. Quotas and unknown fields are preserved verbatim.
	store, err := openNativeAccountingStore(root, doc)
	if err != nil {
		return nil, report, err
	}
	unlock, err := store.lock(ctx)
	if err != nil {
		return nil, report, err
	}
	defer unlock()
	destinationInfo, err := os.Stat(store.path)
	if err != nil {
		return nil, report, err
	}
	currentSourceInfo, err := os.Stat(sourcePath)
	if err != nil {
		return nil, report, err
	}
	if os.SameFile(currentSourceInfo, destinationInfo) {
		return nil, report, errors.New("OlcRTC migration destination aliases the source")
	}
	if err := doc.confirmSnapshot(store.path); err != nil {
		return nil, report, errors.New("existing OlcRTC migration copy differs from inspected source")
	}
	if err := doc.checkLiveMigrationSource(sourcePath); err != nil {
		// Retain the unmodified copy for inspection; do not activate or
		// delete data when the source has changed.
		return nil, report, err
	}
	if err := ctx.Err(); err != nil {
		return nil, report, err
	}
	return store, report, nil
}

// Verify the source again after reading or preparing a copy. The Manager
// owns this file, so a successful check is only a point-in-time observation.
func (d *roomDocument) checkLiveMigrationSource(path string) error {
	current, err := loadRoomDocument(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(current.source, d.source) {
		return errors.New("OlcRTC migration source changed after inspection")
	}
	return nil
}
