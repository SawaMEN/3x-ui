package olcrtc

import (
	"bytes"
	"context"
	"errors"
	"time"
)

// A quota-capable room owns a dedicated interface from before the engine
// starts until after the final checkpoint. Quiesce must close the data path
// in both directions without destroying the interface or resetting counters.
// A room may exit before its interface is retired; ownership is independent
// of Running(). No interface name may originate in a panel request.
// The production driver must implement this contract before enabling quotas.
type nativeIsolatedRoomProcess interface {
	nativeRoomProcess
	quotaInterface() (generation, name string, index uint64)
	ownsQuotaInterface() bool
	quiesceQuotaInterface(context.Context) error
	// A positive value denotes an already installed and verified per-room
	// bandwidth cap in both directions, not a requested setting. Room caps
	// are summed for each client so multiple rooms cannot bypass the cap.
	enforcedRoomSpeedMbps() int
}

var (
	errNativeInterfaceQuotaUnsafe = errors.New("native OlcRTC interface quota enforcement unavailable; admission closed")
	errNativeFinalAccounting      = errors.New("native OlcRTC final accounting could not be verified")
	errNativeResourceRetirement   = errors.New("native OlcRTC resource retirement pending")
)

// Validate the full owned registry against the saved configuration, not
// only rooms that happen to publish counters. A missing measurement or an
// unverified speed limit must never allow traffic to continue unchecked.
// Caller holds the supervisor lock for ownership and retirement.
func (s *nativeRoomSupervisor) interfaceAssignmentsLocked(doc *roomDocument) ([]nativeInterfaceAssignment, error) {
	_, indices, err := doc.clientRows()
	if err != nil {
		return nil, err
	}
	assignments := make([]nativeInterfaceAssignment, 0, len(s.rooms))
	allocatedSpeed := make(map[string]int)
	for _, key := range orderedNativeKeys(s.rooms) {
		room := s.rooms[key]
		if room != nil && room.finalAccounted {
			continue
		}
		i, configured := indices[key.clientID]
		if !configured || key.location < 0 || key.location >= len(doc.config.Clients[i].Locations) || room == nil || (!room.ready && !room.quiesced) {
			return nil, errNativeInterfaceQuotaUnsafe
		}
		process, ok := room.process.(nativeIsolatedRoomProcess)
		if !ok || !process.ownsQuotaInterface() {
			return nil, errNativeInterfaceQuotaUnsafe
		}
		expected, err := renderNativeRoom(doc.config.Clients[i].Locations[key.location], "/native-validation")
		if err != nil || room.plan.clientID != key.clientID || room.plan.location != key.location ||
			!bytes.Equal(room.plan.config, expected) {
			return nil, errNativeInterfaceQuotaUnsafe
		}
		speed := doc.config.Clients[i].Quota.SpeedMbps
		if !room.quiesced {
			roomSpeed := process.enforcedRoomSpeedMbps()
			if speed < 0 || roomSpeed < 0 || (speed > 0 && roomSpeed == 0) ||
				roomSpeed > speed-allocatedSpeed[key.clientID] {
				return nil, errNativeInterfaceQuotaUnsafe
			}
			allocatedSpeed[key.clientID] += roomSpeed
		}
		generation, name, index := process.quotaInterface()
		if !idPattern.MatchString(generation) || !nativeInterfaceName.MatchString(name) || index == 0 {
			return nil, errNativeInterfaceQuotaUnsafe
		}
		assignments = append(assignments, nativeInterfaceAssignment{
			clientID: key.clientID, location: key.location, generation: generation, name: name, index: index,
			observe: room.wire.observe,
			owns: func() bool {
				g, n, i := process.quotaInterface()
				return g == generation && n == name && i == index && process.ownsQuotaInterface()
			},
		})
	}
	return assignments, nil
}

// Quiesce all selected interfaces before sampling any final counters. If
// blocking the data path fails, stop that engine immediately rather than
// leave a client with unenforced limits. Keep failed stops in the registry.
// The caller passes a bounded cleanup context independent of a timed-out
// collection context.
func (s *nativeRoomSupervisor) quiesceInterfaceRoomsLocked(ctx context.Context, selected map[nativeRoomKey]bool) error {
	var failures []error
	for _, key := range orderedNativeKeys(s.rooms) {
		if selected != nil && !selected[key] {
			continue
		}
		room := s.rooms[key]
		if room != nil && room.finalAccounted {
			continue
		}
		if room == nil || room.process == nil {
			failures = append(failures, errNativeInterfaceQuotaUnsafe)
			continue
		}
		if room.quiesced {
			// Check the guard again: the ownership contract must remain
			// true until the interface is disposed of.
			if process, ok := room.process.(nativeIsolatedRoomProcess); ok && process.ownsQuotaInterface() {
				continue
			}
		}
		process, ok := room.process.(nativeIsolatedRoomProcess)
		// Even if firewall verification failed, the guard can independently
		// verify and disable its own veth, retaining the final counters.
		var quiesceErr error
		if ok {
			quiesceErr = process.quiesceQuotaInterface(ctx)
			if quiesceErr == nil && process.ownsQuotaInterface() {
				room.quiesced = true
				continue
			}
		}
		// The interface could no longer be trusted. Stop the process even
		// if its final counters are lost; never silently report success.
		s.accountingLost = true
		failures = append(failures, errNativeInterfaceQuotaUnsafe, quiesceErr, s.stop(ctx, key))
	}
	return errors.Join(failures...)
}

func (s *nativeRoomSupervisor) checkpointInterfacesLocked(ctx context.Context, store *nativeAccountingStore, root string, now time.Time) (map[string]nativeQuotaState, error) {
	if s.publicationUncertain {
		return nil, errNativePublicationUncertain
	}
	// Hold the store lock across registry validation and counter publication.
	// This prevents a concurrent config edit from changing quota or room
	// identities between validation and accounting.
	unlock, err := store.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	doc, err := store.read()
	if err != nil {
		return nil, err
	}
	report, err := inspectNativeMigration(doc, now)
	if err != nil || report.invalid != 0 || report.advanced != 0 {
		return nil, errNativeInterfaceQuotaUnsafe
	}
	assignments, err := s.interfaceAssignmentsLocked(doc)
	if err != nil {
		return nil, err
	}
	states, err := store.collectInterfaceUsageLocked(ctx, doc, root, assignments, now)
	if errors.Is(err, errNativePublicationUncertain) {
		s.publicationUncertain = true
		return nil, errNativePublicationUncertain
	}
	if err == nil {
		for _, room := range s.rooms {
			if room != nil && room.quiesced {
				room.finalAccounted = true
			}
		}
	}
	return states, err
}

// An interface cycle checkpoints wire bytes atomically across all rooms,
// evaluates client-level traffic/expiry quotas, closes every room belonging
// to an ineligible client, then takes a final stable measurement BEFORE
// process retirement. Other clients are not restarted. This is periodic
// enforcement: bytes between checks can exceed the configured traffic limit.
// Unverified ownership, accounting, or shaping closes admission and freezes
// all rooms, so an unavailable collector cannot silently bypass a limit.
func (s *nativeRoomSupervisor) enforceInterfaceQuotas(ctx context.Context, store *nativeAccountingStore, root string, now time.Time) error {
	if store == nil || root == "" {
		return errNativeInterfaceQuotaUnsafe
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A maintenance edit may have consumed this cycle's deadline while
	// holding the supervisor lock. It performs its own checkpoints. Do
	// not interpret an unstarted/cancelled cycle as an ownership failure.
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed {
		return errNativeInterfaceQuotaUnsafe
	}
	failClosed := func(cause error) error {
		s.closed = true
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		// The lifecycle shutdown takes one final checkpoint and performs
		// retirement; do not keep repeating already failed stops here.
		if errors.Is(cause, errNativeInterfaceQuotaUnsafe) {
			return errors.Join(cause, s.quiesceInterfaceRoomsLocked(cleanupCtx, nil))
		}
		return errors.Join(errNativeInterfaceQuotaUnsafe, cause, s.quiesceInterfaceRoomsLocked(cleanupCtx, nil))
	}
	states, err := s.checkpointInterfacesLocked(ctx, store, root, now)
	if err != nil {
		// Normal panel shutdown owns the final checkpoint with a fresh
		// context. No new rooms may be admitted after lifetime cancellation.
		if errors.Is(ctx.Err(), context.Canceled) {
			return ctx.Err()
		}
		return failClosed(err)
	}
	selected := make(map[nativeRoomKey]bool)
	for key, room := range s.rooms {
		state, ok := states[key.clientID]
		if !ok {
			return failClosed(errNativeInterfaceQuotaUnsafe)
		}
		if !state.active() || room.quiesced || room.finalAccounted || !room.process.Running() {
			selected[key] = true
		}
	}
	if len(selected) == 0 {
		return nil
	}
	// Once retirement starts it must finish independently of the cycle
	// deadline. The interface remains down and the lease stays held.
	retireCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 40*time.Second)
	defer cancel()
	if err := s.quiesceInterfaceRoomsLocked(retireCtx, selected); err != nil {
		return failClosed(err)
	}
	// All selected interfaces are now non-forwarding. Counters stay valid
	// until Stop, even if the engine has already exited.
	if _, err := s.checkpointInterfacesLocked(retireCtx, store, root, now); err != nil {
		return failClosed(err)
	}
	var failures []error
	for _, key := range orderedNativeKeys(selected) {
		if err := s.stop(retireCtx, key); err != nil {
			failures = append(failures, err)
		}
	}
	if err := errors.Join(failures...); err != nil {
		return failClosed(err)
	}
	return nil
}

// Shutdown freezes every interface, commits final counters, then attempts
// all stops even if persistence or interface ownership failed. The caller
// must keep the runtime lease until all processes/resources are retired.
func (s *nativeRoomSupervisor) shutdownInterfacesLocked(ctx context.Context, store *nativeAccountingStore, root string, checkpointTimeout time.Duration) error {
	s.closed = true
	quiesceErr := s.quiesceInterfaceRoomsLocked(ctx, nil)
	var checkpointErr error
	// A cleanup retry may contain only rooms whose final checkpoint was
	// already committed. Do not turn a later storage error into a false
	// report of lost accounting for those rooms.
	pending := false
	for _, room := range s.rooms {
		if room == nil || !room.finalAccounted {
			pending = true
			break
		}
	}
	if pending {
		checkpointCtx, cancel := context.WithTimeout(ctx, checkpointTimeout)
		// All surviving data paths are frozen. Retry transient counter or
		// storage errors while the original cumulative counters still exist.
		// The same generation makes retries idempotent. Never replay a
		// publication whose durability is uncertain.
		for attempt := 0; attempt < 3; attempt++ {
			_, checkpointErr = s.checkpointInterfacesLocked(checkpointCtx, store, root, time.Now())
			if checkpointErr == nil || s.publicationUncertain || checkpointCtx.Err() != nil || attempt == 2 {
				break
			}
			select {
			case <-checkpointCtx.Done():
				checkpointErr = errors.Join(checkpointErr, checkpointCtx.Err())
			case <-time.After(100 * time.Millisecond):
			}
			if checkpointCtx.Err() != nil {
				break
			}
		}
		cancel()
	}
	var accountingErr, retirementErr error
	if err := errors.Join(quiesceErr, checkpointErr); s.accountingLost || err != nil {
		accountingErr = errors.Join(errNativeFinalAccounting, err)
	}
	if err := s.shutdownLocked(ctx); err != nil {
		retirementErr = errors.Join(errNativeResourceRetirement, err)
	}
	return errors.Join(accountingErr, retirementErr)
}

// Caller holds the supervisor lock. The selected interfaces remain down
// until the entire final checkpoint is durable and their processes retire.
func retireNativeSelection(ctx context.Context, s *nativeRoomSupervisor, store *nativeAccountingStore, sysfs string, selected map[nativeRoomKey]bool) error {
	if len(selected) == 0 {
		return nil
	}
	if err := s.quiesceInterfaceRoomsLocked(ctx, selected); err != nil {
		return err
	}
	if _, err := s.checkpointInterfacesLocked(ctx, store, sysfs, time.Now()); err != nil {
		return err
	}
	for _, key := range orderedNativeKeys(selected) {
		if err := s.stop(ctx, key); err != nil {
			return err
		}
	}
	return nil
}
