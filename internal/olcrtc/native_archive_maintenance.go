package olcrtc

import (
	"bytes"
	"context"
	"errors"
	"time"
)

// archiveRetiredClientHistory coordinates maintenance with the local process
// registry and the latest stored document. Even a stopped but retained room
// entry blocks retirement: its lifecycle cleanup may not have finished.
// The native accounting cycle invokes it after successful collection.
func (s *nativeConfigurationService) archiveRetiredClientHistory(ctx context.Context) (*roomDocument, error) {
	if s == nil || s.supervisor == nil || s.store == nil {
		return nil, errors.New("native OlcRTC archive maintenance is unavailable")
	}
	supervisor := s.supervisor
	supervisor.mu.Lock()
	defer supervisor.mu.Unlock()
	if supervisor.closed {
		return nil, errors.New("native OlcRTC supervisor is shutting down")
	}
	if supervisor.publicationUncertain {
		return nil, errNativePublicationUncertain
	}
	unlock, err := s.store.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	current, err := s.store.read()
	if err != nil {
		return nil, err
	}
	report, err := inspectNativeMigration(current, time.Now())
	if err != nil || report.invalid != 0 {
		return nil, errors.New("invalid OlcRTC archive maintenance configuration")
	}
	_, indices, err := current.clientRows()
	if err != nil {
		return nil, err
	}
	for key := range supervisor.rooms {
		i, exists := indices[key.clientID]
		if !exists || key.location < 0 || key.location >= len(current.config.Clients[i].Locations) {
			return nil, errors.New("OlcRTC archive maintenance requires completed room cleanup")
		}
	}
	next, err := prepareNativeUsageArchive(current)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Avoid replacing the file or syncing the directory on an idle cycle.
	if bytes.Equal(next.source, current.source) {
		return current, nil
	}
	if err := s.store.publish(next); err != nil {
		if errors.Is(err, errNativePublicationUncertain) {
			supervisor.publicationUncertain = true
			return nil, errNativePublicationUncertain
		}
		return nil, err
	}
	return next, nil
}
