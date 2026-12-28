package olcrtc

import (
	"context"
	"errors"
	"path/filepath"
	"time"
)

const migrationPreparationRoot = "/var/lib/3x-ui/olcrtc-migration"

// MigrationPreparation confirms a point-in-time copy, not permission to
// switch services. The live configuration can change after the response.
type MigrationPreparation struct {
	EngineVerified   bool `json:"engineVerified"`
	ConfigCompatible bool `json:"configCompatible"`
	Clients          int  `json:"clients"`
	Locations        int  `json:"locations"`
}

// PrepareMigration creates a protected, independent copy on explicit
// administrator request. It never replaces a differing earlier copy.
func PrepareMigration(ctx context.Context) (*MigrationPreparation, error) {
	if !operationMu.TryLock() {
		return nil, errors.New("OlcRTC maintenance is running; retry after it completes")
	}
	defer operationMu.Unlock()
	if OperationBusy() {
		return nil, errors.New("OlcRTC maintenance is running; retry after it completes")
	}
	if !installed() || !validRevisions(readRevisions()) {
		return nil, errors.New("OlcRTC migration preparation requires a managed installation")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return prepareMigrationSnapshot(ctx, configPath, migrationPreparationRoot,
		filepath.Join(binDir, "olcrtc"), engineRevisionPath)
}

func prepareMigrationSnapshot(ctx context.Context, source, root, engine, record string) (*MigrationPreparation, error) {
	if err := verifyNativeEngineArtifact(ctx, engine, record); err != nil {
		return nil, errors.New("OlcRTC engine verification failed; update or verify the engine first")
	}
	doc, err := loadRoomDocument(source)
	if err != nil {
		return nil, errors.New("OlcRTC migration source could not be read")
	}
	// Inspect before creating any snapshot directories. Every generation is
	// independent; older snapshots (including the original fixed path) stay
	// untouched even after clients or counters change.
	report, err := inspectLegacyMigration(doc, time.Now())
	if err != nil || report.invalid != 0 {
		return nil, errors.New("OlcRTC migration source is incompatible or invalid")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	destination, err := ensureMigrationSnapshotRoot(root, doc)
	if err != nil {
		return nil, errors.New("OlcRTC migration copy directory is unavailable")
	}
	_, report, err = prepareNativeMigrationCopy(ctx, source, destination, doc)
	if err != nil {
		// Avoid returning file contents, paths or secret-bearing parse errors.
		return nil, errors.New("OlcRTC migration copy could not be verified; check configuration and any existing copy")
	}
	return &MigrationPreparation{
		EngineVerified: true, ConfigCompatible: report.ready(),
		Clients: report.clients, Locations: report.locations,
	}, nil
}
