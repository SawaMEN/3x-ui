package olcrtc

import (
	"bytes"
	"context"
	"errors"
	"time"
)

// applyAdditiveEdit starts newly added rooms and publishes their configuration
// as one supervisor/store transaction. Existing rooms must remain unchanged:
// a delete or replacement requires a verified final accounting drain that
// the current engine-payload collector cannot yet provide. This is a native
// lifecycle primitive, not an authorization to replace the live Manager.
func (s *nativeConfigurationService) applyAdditiveEdit(ctx context.Context, expected, candidate *roomDocument) (*roomDocument, error) {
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
	if supervisor.closed || supervisor.driver == nil {
		return nil, errors.New("native OlcRTC supervisor is unavailable")
	}
	if supervisor.publicationUncertain {
		return nil, errNativePublicationUncertain
	}
	// Use the same lock order as observation. The source remains authoritative
	// until every new process becomes ready, and no store writer can advance
	// the accounting state while the new generation is staged.
	unlock, err := s.store.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	current, err := s.store.read()
	if err != nil {
		return nil, errors.New("native OlcRTC storage is unavailable")
	}
	if !bytes.Equal(current.source, expected.source) {
		return nil, errors.New("OlcRTC configuration changed after preparation")
	}
	report, err := inspectNativeMigration(current, time.Now())
	if err != nil || !report.ready() {
		return nil, errors.New("native OlcRTC configuration is incompatible")
	}
	previousPlans, err := planNativeRooms(current, s.root)
	if err != nil {
		return nil, err
	}
	previous, err := nativeDesiredRooms(previousPlans)
	if err != nil {
		return nil, err
	}
	if len(previous) != len(supervisor.rooms) {
		return nil, errors.New("OlcRTC runtime differs from committed configuration")
	}
	checkExisting := func() error {
		for key, plan := range previous {
			room := supervisor.rooms[key]
			updated, keep := desired[key]
			if !keep || !bytes.Equal(plan.config, updated.config) {
				return errors.New("OlcRTC change requires final process accounting")
			}
			if room == nil || room.process == nil || !room.ready || room.quiesced || !room.process.Running() || !bytes.Equal(room.plan.config, plan.config) {
				return errors.New("OlcRTC runtime differs from committed configuration")
			}
		}
		return nil
	}
	if err := checkExisting(); err != nil {
		return nil, err
	}
	quotas, err := summarizeNativeQuotas(current, time.Now())
	if err != nil || (quotas.Source != "" && quotas.Source != nativeUsageEngine) {
		return nil, errors.New("native OlcRTC accounting is incompatible")
	}
	// Conservatively reserve a checkpoint for each desired process. Even a
	// room that has not yet been sampled must have space for its generation.
	if len(desired) > quotas.Capacity.Remaining {
		return nil, errors.New("native OlcRTC has insufficient checkpoint capacity")
	}
	newKeys := make([]nativeRoomKey, 0, len(desired)-len(previous))
	rollback := func(cause error) error {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		var failures []error
		for i := len(newKeys) - 1; i >= 0; i-- {
			if err := supervisor.stop(cleanupCtx, newKeys[i]); err != nil {
				failures = append(failures, err)
			}
		}
		return errors.Join(cause, errors.Join(failures...))
	}
	for _, key := range orderedNativeKeys(desired) {
		if _, existing := previous[key]; existing {
			continue
		}
		newKeys = append(newKeys, key)
		if err := supervisor.start(ctx, key, desired[key]); err != nil {
			return nil, rollback(err)
		}
	}
	if err := checkExisting(); err != nil {
		return nil, rollback(err)
	}
	for _, key := range newKeys {
		if room := supervisor.rooms[key]; room == nil || room.process == nil || !room.ready || room.quiesced || !room.process.Running() {
			return nil, rollback(errors.New("native OlcRTC new process exited before publication"))
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, rollback(err)
	}
	if err := s.store.publish(next); err != nil {
		if errors.Is(err, errNativePublicationUncertain) {
			// The candidate is visible. Leave its rooms owned and block
			// further edits until storage durability is confirmed.
			supervisor.publicationUncertain = true
			return nil, errNativePublicationUncertain
		}
		return nil, rollback(errors.New("commit native OlcRTC configuration failed"))
	}
	for key, plan := range desired {
		supervisor.rooms[key].plan.quota = plan.quota
	}
	return next, nil
}
