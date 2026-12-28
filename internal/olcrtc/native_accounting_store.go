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

// The native accounting store is deliberately separate from the legacy
// Manager's configuration. A stable lock file serializes the whole read/
// modify/publish transaction across separately opened handles and processes.
// The panel opens this store only in its durable native mode.
type nativeAccountingStore struct {
	path string
}

func nativeAccountingInsideLegacy(root string) bool {
	legacy := filepath.Dir(configPath)
	roots := []string{legacy}
	if resolved, err := filepath.EvalSymlinks(legacy); err == nil {
		roots = append(roots, resolved)
	}
	for _, base := range roots {
		rel, err := filepath.Rel(base, root)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

func (s *nativeAccountingStore) lock(ctx context.Context) (func(), error) {
	return lockNativeAccounting(ctx, filepath.Dir(s.path))
}

func openNativeAccountingStore(root string, initial *roomDocument) (*nativeAccountingStore, error) {
	if !filepath.IsAbs(root) || nativeAccountingInsideLegacy(filepath.Clean(root)) {
		return nil, errors.New("native accounting requires a separate absolute directory")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("native accounting directory must be private")
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil || nativeAccountingInsideLegacy(resolved) {
		return nil, errors.New("native accounting requires a separate private directory")
	}
	store := &nativeAccountingStore{path: filepath.Join(resolved, "native-accounting.json")}
	unlock, err := store.lock(context.Background())
	if err != nil {
		return nil, err
	}
	defer unlock()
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
	return s.mutate(context.Background(), func(current *roomDocument) (*roomDocument, error) {
		return current.accountNativeUsage(samples)
	})
}

// updateClient persists an already validated editor candidate without replacing
// counters recorded by another store handle. It does not activate room changes;
// production lifecycle integration must coordinate persistence and reconciliation.
func (s *nativeAccountingStore) updateClient(ctx context.Context, id string, loc Location, quota *Quota) (*roomDocument, error) {
	return s.mutate(ctx, func(current *roomDocument) (*roomDocument, error) {
		return current.updateNativeClient(id, loc, quota)
	})
}

// createClient persists an already validated client in the native store only.
func (s *nativeAccountingStore) createClient(ctx context.Context, client Client) (*roomDocument, error) {
	return s.mutate(ctx, func(current *roomDocument) (*roomDocument, error) {
		// A deleted identity with retained counters must not be assigned to
		// another client until an explicit ledger retirement policy exists.
		if raw := current.fields[nativeUsageField]; len(raw) != 0 {
			var checkpoints []nativeUsageCheckpoint
			if err := json.Unmarshal(raw, &checkpoints); err != nil {
				return nil, errors.New("invalid OlcRTC usage checkpoints")
			}
			for _, checkpoint := range checkpoints {
				if checkpoint.ClientID == client.ID {
					return nil, errors.New("OlcRTC client ID has retained usage history")
				}
			}
		}
		return current.createNativeClient(client)
	})
}

// deleteClient removes stored configuration only. The caller must stop the
// client's processes and flush final usage before invoking this operation.
// Historical checkpoints remain in the document.
func (s *nativeAccountingStore) deleteClient(ctx context.Context, id string) (*roomDocument, error) {
	return s.mutate(ctx, func(current *roomDocument) (*roomDocument, error) {
		return current.deleteNativeClient(id)
	})
}

// rotateClientKey stores the replacement without changing accounting history.
// The caller is responsible for coordinating the running service.
func (s *nativeAccountingStore) rotateClientKey(ctx context.Context, id string) (*roomDocument, error) {
	return s.mutate(ctx, func(current *roomDocument) (*roomDocument, error) {
		return current.rotateNativeClientKey(id)
	})
}

// nativeLocationFromInput converts validated editor fields to the stored
// representation. An external room must be resolved before persistence.
func nativeLocationFromInput(input ClientInput) (Location, error) {
	if input.RoomID == "" || input.Options == nil {
		return Location{}, errors.New("OlcRTC room settings are incomplete")
	}
	loc := Location{Name: input.Name, Carrier: input.Carrier, DNS: input.DNS, Options: *input.Options}
	loc.Endpoint.RoomID = input.RoomID
	loc.Endpoint.Key = input.Key
	loc.Transport.Type = input.Transport
	if _, err := renderNativeRoom(loc, "/native-validation"); err != nil {
		return Location{}, err
	}
	return loc, nil
}

// createClientInput and updateClientInput adapt panel requests to the native
// store without contacting the legacy API. They are storage-only operations;
// the production controller must not use them before runtime integration.
func (s *nativeAccountingStore) createClientInput(ctx context.Context, input ClientInput, defaults Defaults) (*roomDocument, error) {
	if err := ensureClientID(&input); err != nil {
		return nil, err
	}
	if err := normalizeClientInput(&input, defaults); err != nil {
		return nil, err
	}
	loc, err := nativeLocationFromInput(input)
	if err != nil {
		return nil, err
	}
	client := Client{ID: input.ClientID, Refresh: input.Refresh, Locations: []Location{loc}}
	if input.Quota != nil {
		client.Quota = *input.Quota
		client.Quota.UsedBytes = 0
		client.Quota.UsedGB = 0
	}
	if _, err := evaluateNativeQuota(client.Quota, time.Time{}); err != nil {
		return nil, err
	}
	return s.createClient(ctx, client)
}

func (s *nativeAccountingStore) updateClientInput(ctx context.Context, id string, input ClientInput, defaults Defaults) (*roomDocument, error) {
	return s.mutate(ctx, func(current *roomDocument) (*roomDocument, error) {
		merged, err := mergeClientEdit(current.config.Clients, id, input)
		if err != nil {
			return nil, err
		}
		if err := normalizeClientInput(&merged, defaults); err != nil {
			return nil, err
		}
		loc, err := nativeLocationFromInput(merged)
		if err != nil {
			return nil, err
		}
		if _, err := evaluateNativeQuota(*merged.Quota, time.Time{}); err != nil {
			return nil, err
		}
		return current.updateNativeClient(id, loc, merged.Quota)
	})
}

// commitPreparedDocument is a storage-only compare-and-publish operation for
// a future lifecycle transaction. It rejects stale snapshots, including
// changes made by accounting while a candidate was being prepared.
// It neither stops nor starts processes. The lifecycle owner must coordinate
// runtime reconciliation and recovery before using it in production.
func (s *nativeAccountingStore) commitPreparedDocument(ctx context.Context, expected, candidate *roomDocument) (*roomDocument, error) {
	next, err := validatePreparedDocument(expected, candidate)
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, func(current *roomDocument) (*roomDocument, error) {
		if !bytes.Equal(current.source, expected.source) {
			return nil, errors.New("OlcRTC configuration changed after preparation")
		}
		return validatePreparedDocument(current, next)
	})
}

// validatePreparedDocument is a side-effect-free check shared by storage and
// future configuration preparation. Reparse both snapshots so validation is
// based on the serialized data, not mutable decoded fields. Publication must
// still compare the expected snapshot with current storage under its lock.
func validatePreparedDocument(expected, candidate *roomDocument) (*roomDocument, error) {
	if expected == nil || candidate == nil {
		return nil, errors.New("missing OlcRTC configuration snapshot")
	}
	current, err := parseRoomDocument(expected.source)
	if err != nil {
		return nil, err
	}
	next, err := parseRoomDocument(candidate.source)
	if err != nil {
		return nil, err
	}
	report, err := inspectNativeMigration(next, time.Now())
	if err != nil {
		return nil, err
	}
	if !report.ready() {
		return nil, errors.New("OlcRTC candidate is not compatible with native runtime")
	}
	if err := validatePreparedAccounting(current, next); err != nil {
		return nil, err
	}
	return next, nil
}

// A configuration edit is not an accounting transaction. Retain the
// checkpoints and measurement unit, even for deleted clients. Only the
// accounting collector may change counters on existing client identities.
func validatePreparedAccounting(current, next *roomDocument) error {
	for _, field := range []string{nativeUsageField, nativeUsageSourceField, nativeUsageArchiveField} {
		before, oldExists := current.fields[field]
		after, newExists := next.fields[field]
		if oldExists != newExists {
			return errors.New("prepared OlcRTC configuration changed accounting metadata")
		}
		if !oldExists {
			continue
		}
		var oldJSON, newJSON bytes.Buffer
		if json.Compact(&oldJSON, before) != nil || json.Compact(&newJSON, after) != nil ||
			!bytes.Equal(oldJSON.Bytes(), newJSON.Bytes()) {
			return errors.New("prepared OlcRTC configuration changed accounting metadata")
		}
	}
	_, indices, err := current.clientRows()
	if err != nil {
		return err
	}
	var checkpoints []nativeUsageCheckpoint
	if raw := current.fields[nativeUsageField]; len(raw) != 0 {
		if err := json.Unmarshal(raw, &checkpoints); err != nil {
			return errors.New("invalid OlcRTC usage checkpoints")
		}
	}
	archive, err := current.archivedNativeCheckpoints()
	if err != nil {
		return err
	}
	checkpoints = append(checkpoints, archive...)
	retained := make(map[string]bool, len(checkpoints))
	for _, checkpoint := range checkpoints {
		retained[checkpoint.ClientID] = true
	}
	for _, client := range next.config.Clients {
		if i, ok := indices[client.ID]; ok {
			quota := current.config.Clients[i].Quota
			if client.Quota.UsedBytes != quota.UsedBytes || client.Quota.UsedGB != quota.UsedGB {
				return errors.New("prepared OlcRTC configuration changed recorded usage")
			}
		} else if retained[client.ID] || client.Quota.UsedBytes != 0 || client.Quota.UsedGB != 0 {
			return errors.New("prepared OlcRTC configuration reused accounting history")
		}
	}
	return nil
}

// Every native document mutation reads the latest state under the same lock.
func (s *nativeAccountingStore) mutate(ctx context.Context, edit func(*roomDocument) (*roomDocument, error)) (*roomDocument, error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	current, err := s.read()
	if err != nil {
		return nil, err
	}
	next, err := edit(current)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.publish(next); err != nil {
		return nil, err
	}
	return next, nil
}

// Publish counters and checkpoints together. If directory synchronization
// fails after the rename, retrying the same cumulative sample is idempotent.
// errNativePublicationUncertain means the new document is visible, but
// durability has not been confirmed. A caller must not assume the previous
// configuration is authoritative or blindly roll back running processes.
var errNativePublicationUncertain = errors.New("native OlcRTC configuration published without confirmed durability")

func (s *nativeAccountingStore) publish(doc *roomDocument) error {
	return s.publishWithDirSync(doc, syncNativeAccountingDir)
}

func (s *nativeAccountingStore) publishWithDirSync(doc *roomDocument, syncDir func(string) error) error {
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
	if err := syncDir(dir); err != nil {
		return errors.Join(errNativePublicationUncertain, err)
	}
	return nil
}

func syncNativeAccountingDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
