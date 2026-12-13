package olcrtc

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// The native accounting store is deliberately separate from the legacy
// Manager's configuration. A single owner serializes the whole read/modify/
// publish transaction. The store is not opened by production startup yet.
type nativeAccountingStore struct {
	mu   sync.Mutex
	path string
}

func openNativeAccountingStore(root string, initial *roomDocument) (*nativeAccountingStore, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) == filepath.Dir(configPath) {
		return nil, errors.New("native accounting requires a separate absolute directory")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("native accounting directory must be private")
	}
	store := &nativeAccountingStore{path: filepath.Join(root, "native-accounting.json")}
	if _, err := os.Lstat(store.path); errors.Is(err, os.ErrNotExist) {
		if initial == nil {
			return nil, errors.New("missing initial native accounting document")
		}
		if err := initial.snapshotTo(store.path); err != nil {
			return nil, err
		}
		if err := syncNativeAccountingDir(root); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if _, err := store.read(); err != nil {
		return nil, err
	}
	return store, nil
}

func (s *nativeAccountingStore) read() (*roomDocument, error) {
	info, err := os.Lstat(s.path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("native accounting file must be private and regular")
	}
	return loadRoomDocument(s.path)
}

func (s *nativeAccountingStore) account(samples []nativeUsageSample) (*roomDocument, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.read()
	if err != nil {
		return nil, err
	}
	next, err := current.accountNativeUsage(samples)
	if err != nil {
		return nil, err
	}
	if err := s.publish(next); err != nil {
		return nil, err
	}
	return next, nil
}

// Publish counters and checkpoints together. If directory synchronization
// fails after the rename, retrying the same cumulative sample is idempotent.
func (s *nativeAccountingStore) publish(doc *roomDocument) error {
	dir := filepath.Dir(s.path)
	f, err := os.CreateTemp(dir, ".native-accounting-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if _, err := f.Write(doc.source); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), s.path); err != nil {
		return err
	}
	return syncNativeAccountingDir(dir)
}

func syncNativeAccountingDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
