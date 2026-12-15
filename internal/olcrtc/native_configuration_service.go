package olcrtc

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"time"
)

// nativeConfigurationService coordinates configuration storage and local
// process metadata. It is intentionally not registered in the production
// controller. Edits which require a process change need final accounting
// and lifecycle recovery before they can be enabled.
type nativeConfigurationService struct {
	store      *nativeAccountingStore
	supervisor *nativeRoomSupervisor
	root       string
	// Non-empty only for a verified isolated driver using wire counters.
	// The engine-payload lifecycle remains the default until cutover.
	interfaceRoot string

	lifecycleMu      sync.Mutex
	lifecycleStarted bool
}

// applyMetadataEdit accepts a prepared snapshot only when every desired
// process is already running with the same configuration. It never starts
// or stops a process. The supervisor lock serializes observation and
// reconciliation; the store independently checks the exact source snapshot.
func (s *nativeConfigurationService) applyMetadataEdit(ctx context.Context, expected, candidate *roomDocument) (*roomDocument, error) {
	if s == nil || s.store == nil || s.supervisor == nil {
		return nil, errors.New("native OlcRTC configuration service is unavailable")
	}
	if s.interfaceRoot != "" {
		return nil, errors.New("native OlcRTC interface runtime requires coordinated configuration edits")
	}
	next, err := validatePreparedDocument(expected, candidate)
	if err != nil {
		return nil, err
	}
	plans, err := planNativeRooms(next, s.root)
	if err != nil {
		return nil, err
	}
	desired, err := nativeDesiredRooms(plans)
	if err != nil {
		return nil, err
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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(desired) != len(supervisor.rooms) {
		return nil, errors.New("OlcRTC change requires process reconciliation")
	}
	for key, plan := range desired {
		room := supervisor.rooms[key]
		if room == nil || !room.ready || !room.process.Running() ||
			!bytes.Equal(room.plan.config, plan.config) {
			return nil, errors.New("OlcRTC change requires process reconciliation")
		}
	}
	saved, err := s.store.commitPreparedDocument(ctx, expected, next)
	if err != nil {
		if errors.Is(err, errNativePublicationUncertain) {
			supervisor.publicationUncertain = true
			return nil, errNativePublicationUncertain
		}
		return nil, err
	}
	for key, plan := range desired {
		supervisor.rooms[key].plan.quota = plan.quota
	}
	return saved, nil
}

// shutdownWithCheckpoint attempts to save the last available counters before
// closing admission and stopping owned processes. It is not a final drain:
// the engine may report additional bytes only when a flow ends. Failed
// accounting never prevents shutdown. The caller supplies a fresh bounded
// shutdown context, independent of the cancelled accounting loop.
func (s *nativeConfigurationService) shutdownWithCheckpoint(ctx context.Context, checkpointTimeout time.Duration) error {
	if s == nil || s.supervisor == nil || s.store == nil || checkpointTimeout <= 0 {
		return errors.New("invalid native OlcRTC shutdown configuration")
	}
	supervisor := s.supervisor
	supervisor.mu.Lock()
	defer supervisor.mu.Unlock()
	if s.interfaceRoot != "" {
		return supervisor.shutdownInterfacesLocked(ctx, s.store, s.interfaceRoot, checkpointTimeout)
	}
	var checkpointErr error
	if !supervisor.closed && len(supervisor.rooms) != 0 {
		checkpointCtx, cancel := context.WithTimeout(ctx, checkpointTimeout)
		_, checkpointErr = supervisor.checkpointRunningRoomsLocked(checkpointCtx, s.store)
		cancel()
		if checkpointErr != nil && !errors.Is(checkpointErr, errNativePublicationUncertain) {
			checkpointErr = errors.New("last available OlcRTC accounting checkpoint failed")
		}
	}
	return errors.Join(checkpointErr, supervisor.shutdownLocked(ctx))
}
