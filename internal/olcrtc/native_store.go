package olcrtc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const maxRoomDocumentBytes = 2 << 20

// roomDocument is owned by the panel. Keep the original JSON fields, including
// fields the current simple editor does not understand, for a lossless
// migration from the old Manager. A migration must never drop room keys,
// quota accounting, advanced locations or unrelated settings.
type roomDocument struct {
	config clientConfig
	fields map[string]json.RawMessage
	source []byte
}

func loadRoomDocument(path string) (*roomDocument, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxRoomDocumentBytes+1))
	if err != nil {
		return nil, err
	}
	return parseRoomDocument(data)
}

func parseRoomDocument(data []byte) (*roomDocument, error) {
	if len(data) > maxRoomDocumentBytes {
		return nil, errors.New("OlcRTC config is too large")
	}
	if err := validateRoomDocumentKeys(data); err != nil {
		return nil, err
	}
	doc := &roomDocument{source: bytes.Clone(data)}
	if err := json.Unmarshal(data, &doc.fields); err != nil {
		return nil, err
	}
	if doc.fields == nil {
		return nil, errors.New("OlcRTC config must be an object")
	}
	if err := json.Unmarshal(data, &doc.config); err != nil {
		return nil, err
	}
	if doc.config.Clients == nil {
		doc.config.Clients = []Client{}
	}
	return doc, nil
}

// snapshotTo prepares a separate migration copy. It never writes to the
// live legacy Manager configuration, nor stops or starts its service.
// Only the future native lifecycle transaction may activate the copy.
func (d *roomDocument) snapshotTo(path string) error {
	if d == nil || len(d.source) == 0 {
		return errors.New("missing OlcRTC migration source")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".olcrtc-migration-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if _, err := f.Write(d.source); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// A hard link publishes a fully written file without replacing an
	// earlier snapshot or an existing configuration.
	if err := os.Link(f.Name(), path); err != nil {
		return fmt.Errorf("publish OlcRTC migration snapshot: %w", err)
	}
	if err := d.verifySnapshot(path); err != nil {
		return err
	}
	return syncNativeAccountingDir(filepath.Dir(path))
}

// Verify the exact original bytes, not a decoded approximation that might
// lose fields. A damaged snapshot is never accepted for migration.
func (d *roomDocument) verifySnapshot(path string) error {
	return d.checkSnapshot(path, nil)
}

// confirmSnapshot verifies the exact bytes and synchronizes both the file
// and directory. This is necessary even for an identical existing copy:
// a prior attempt may have returned after publication but before sync.
func (d *roomDocument) confirmSnapshot(path string) error {
	return d.checkSnapshot(path, syncNativeAccountingDir)
}

func (d *roomDocument) checkSnapshot(path string, syncDir func(string) error) error {
	if d == nil {
		return errors.New("missing OlcRTC migration source")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return errors.New("OlcRTC migration snapshot is not private and regular")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if !nativeArtifactUnchanged(path, info, f) {
		return errors.New("OlcRTC migration snapshot changed during verification")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxRoomDocumentBytes+1))
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, d.source) {
		return errors.New("OlcRTC migration snapshot differs from the original")
	}
	if syncDir != nil {
		if err := f.Sync(); err != nil {
			return err
		}
		if err := syncDir(filepath.Dir(path)); err != nil {
			return err
		}
	}
	if !nativeArtifactUnchanged(path, info, f) {
		return errors.New("OlcRTC migration snapshot changed during verification")
	}
	return nil
}
