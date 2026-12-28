package olcrtc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// A room process is owned exclusively by the native supervisor. The driver
// must not report a successful stop until the process has actually exited.
type nativeRoomProcess interface {
	Running() bool
	Stop(context.Context) error
}

type nativeRoomDriver interface {
	Start(context.Context, nativeRoomPlan) (nativeRoomProcess, error)
}

type nativeRoomKey struct {
	clientID string
	location int
}

type nativeRoomEntry struct {
	plan    nativeRoomPlan
	process nativeRoomProcess
	ready   bool
	// A quota retirement has permanently closed this process's data path.
	quiesced bool
	// Frozen counters have been durably committed; retries only retire resources.
	finalAccounted bool
	wire           nativeWireRate
}

type nativeRoomSupervisor struct {
	mu     sync.Mutex
	driver nativeRoomDriver
	rooms  map[nativeRoomKey]*nativeRoomEntry
	closed bool
	// A visible but not durably confirmed publication blocks further
	// reconciliation until a lifecycle owner recovers the saved state.
	publicationUncertain bool
	// A room had to be stopped without a verified final checkpoint.
	accountingLost bool
}

func newNativeRoomSupervisor(driver nativeRoomDriver) *nativeRoomSupervisor {
	return &nativeRoomSupervisor{driver: driver, rooms: make(map[nativeRoomKey]*nativeRoomEntry)}
}

func orderedNativeKeys[V any](rows map[nativeRoomKey]V) []nativeRoomKey {
	keys := make([]nativeRoomKey, 0, len(rows))
	for key := range rows {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].clientID == keys[j].clientID {
			return keys[i].location < keys[j].location
		}
		return keys[i].clientID < keys[j].clientID
	})
	return keys
}

func nativeDesiredRooms(plans []nativeRoomPlan) (map[nativeRoomKey]nativeRoomPlan, error) {
	desired := make(map[nativeRoomKey]nativeRoomPlan, len(plans))
	for _, plan := range plans {
		key := nativeRoomKey{clientID: plan.clientID, location: plan.location}
		if !idPattern.MatchString(key.clientID) || key.location < 0 || len(plan.config) == 0 {
			return nil, errors.New("invalid native OlcRTC room plan")
		}
		if _, exists := desired[key]; exists {
			return nil, errors.New("duplicate native OlcRTC room plan")
		}
		// No quota is silently discarded. Until native enforcement is wired,
		// such clients must remain on the existing Manager.
		if plan.quota.SpeedMbps != 0 || plan.quota.TrafficGB != 0 || plan.quota.ExpiresAt != "" {
			return nil, errors.New("native OlcRTC quota enforcement is not available")
		}
		plan.config = bytes.Clone(plan.config)
		desired[key] = plan
	}
	return desired, nil
}

// reconcileDocument validates the entire saved snapshot before changing any
// process. A missing client list is not an instruction to stop every room.
// The caller must coordinate storage mutations and final accounting before
// applying a snapshot. This is not a production cutover entry point.
func (s *nativeRoomSupervisor) reconcileDocument(ctx context.Context, doc *roomDocument, root string) error {
	report, err := inspectNativeMigration(doc, time.Now())
	if err != nil {
		return err
	}
	if !report.ready() {
		return errors.New("OlcRTC configuration is not compatible with native runtime")
	}
	plans, err := planNativeRooms(doc, root)
	if err != nil {
		return err
	}
	return s.reconcile(ctx, plans)
}

// confirmPublication clears a durability fault only if the confirmed store
// matches all owned running rooms. The caller must quiesce configuration
// writers during recovery. Lock order is supervisor then accounting store,
// as in observation and reconciliation. No processes are started or stopped.
func (s *nativeRoomSupervisor) confirmPublication(ctx context.Context, store *nativeAccountingStore, expected *roomDocument, root string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("native OlcRTC supervisor is shutting down")
	}
	if !s.publicationUncertain {
		return errors.New("native OlcRTC supervisor has no pending durability fault")
	}
	if store == nil {
		return errors.New("native OlcRTC accounting is unavailable")
	}
	confirmed, err := store.confirmNativePublication(ctx, expected)
	if err != nil {
		return errors.New("native OlcRTC storage confirmation failed")
	}
	report, err := inspectNativeMigration(confirmed, time.Now())
	if err != nil || !report.ready() {
		return errors.New("confirmed OlcRTC configuration is incompatible")
	}
	plans, err := planNativeRooms(confirmed, root)
	if err != nil {
		return err
	}
	desired, err := nativeDesiredRooms(plans)
	if err != nil {
		return err
	}
	if len(desired) != len(s.rooms) {
		return errors.New("confirmed OlcRTC configuration differs from running rooms")
	}
	for key, plan := range desired {
		room := s.rooms[key]
		if room == nil || !room.ready || !room.process.Running() ||
			!bytes.Equal(room.plan.config, plan.config) {
			return errors.New("confirmed OlcRTC configuration differs from running rooms")
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for key, plan := range desired {
		s.rooms[key].plan.quota = plan.quota
	}
	s.publicationUncertain = false
	return nil
}

// reconcile applies a whole generation in deterministic order. Unchanged
// running rooms are retained, and a failed replacement restores the prior
// running generation. This is not yet attached to the live panel lifecycle.
func (s *nativeRoomSupervisor) reconcile(ctx context.Context, plans []nativeRoomPlan) error {
	return s.reconcileWithCommit(ctx, plans, nil)
}

// reconcileWithCommit allows the lifecycle owner to commit a prepared
// document only after its process changes succeed. The callback runs under
// the supervisor lock and must not call the supervisor. It must either
// commit durably, return a failure with the old document still authoritative,
// or return errNativePublicationUncertain if the new document is visible
// but durability is unconfirmed. In the last case, retain the new processes
// and block further reconciliation until recovery. Shutdown remains allowed.
// This primitive does not flush accounting or enable production cutover.
func (s *nativeRoomSupervisor) reconcileWithCommit(ctx context.Context, plans []nativeRoomPlan, commit func() error) error {
	desired, err := nativeDesiredRooms(plans)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("native OlcRTC supervisor is shutting down")
	}
	if s.publicationUncertain {
		return errNativePublicationUncertain
	}
	if s.driver == nil {
		return errors.New("native OlcRTC driver is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// The engine-payload transaction cannot retire an isolated interface:
	// it would destroy the final counters before they are persisted.
	for _, room := range s.rooms {
		if _, isolated := room.process.(nativeIsolatedRoomProcess); isolated {
			return errors.New("native OlcRTC interface runtime requires coordinated reconciliation")
		}
	}
	previous := make(map[nativeRoomKey]*nativeRoomEntry)
	for key, room := range s.rooms {
		if !room.process.Running() {
			delete(s.rooms, key)
		} else if room.ready && !room.quiesced {
			previous[key] = room
		}
	}
	rollback := func(cause error) error {
		restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		return errors.Join(cause, s.restore(restoreCtx, previous))
	}
	for _, key := range orderedNativeKeys(s.rooms) {
		room := s.rooms[key]
		plan, keep := desired[key]
		if keep && room.ready && !room.quiesced && room.process.Running() &&
			bytes.Equal(room.plan.config, plan.config) {
			// Only unlimited plans pass nativeDesiredRooms. Recorded
			// usage is accounting metadata, not a process setting.
			// Publish it only after the entire transaction succeeds.
			continue
		}
		if err := s.stop(ctx, key); err != nil {
			return rollback(err)
		}
	}
	for _, key := range orderedNativeKeys(desired) {
		if _, exists := s.rooms[key]; exists {
			continue
		}
		if err := s.start(ctx, key, desired[key]); err != nil {
			return rollback(err)
		}
	}
	if err := ctx.Err(); err != nil {
		return rollback(err)
	}
	if commit != nil {
		if err := commit(); err != nil {
			if !errors.Is(err, errNativePublicationUncertain) {
				// Storage errors may include private paths or details.
				return rollback(errors.New("commit native OlcRTC configuration failed"))
			}
			// The new document is already visible. Restoring the old
			// generation would make runtime disagree with storage.
			s.publicationUncertain = true
		}
	}
	for key, plan := range desired {
		s.rooms[key].plan.quota = plan.quota
	}
	if s.publicationUncertain {
		return errNativePublicationUncertain
	}
	return nil
}

func (s *nativeRoomSupervisor) start(ctx context.Context, key nativeRoomKey, plan nativeRoomPlan) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	process, err := s.driver.Start(ctx, plan)
	ready := err == nil && process != nil && process.Running()
	if process != nil {
		// Track partial starts for cleanup, but never treat them as a
		// successful generation, including on a later reconciliation.
		s.rooms[key] = &nativeRoomEntry{plan: plan, process: process, ready: ready}
	}
	if !ready {
		// Driver errors may contain process output or room secrets.
		return fmt.Errorf("start native OlcRTC room %q/%d failed", key.clientID, key.location+1)
	}
	return nil
}

func (s *nativeRoomSupervisor) stop(ctx context.Context, key nativeRoomKey) error {
	room, exists := s.rooms[key]
	if !exists {
		return nil
	}
	err := room.process.Stop(ctx)
	running := room.process.Running()
	if err == nil && !running {
		delete(s.rooms, key)
	}
	if err != nil || running {
		if _, ok := room.process.(interface{ safeNativeStopErrors() }); ok {
			if err != nil {
				return fmt.Errorf("stop native OlcRTC room %q/%d failed: %w", key.clientID, key.location+1, err)
			}
		}
		return fmt.Errorf("stop native OlcRTC room %q/%d failed", key.clientID, key.location+1)
	}
	return nil
}

func (s *nativeRoomSupervisor) restore(ctx context.Context, previous map[nativeRoomKey]*nativeRoomEntry) error {
	var failures []error
	for _, key := range orderedNativeKeys(s.rooms) {
		if s.rooms[key] != previous[key] {
			if err := s.stop(ctx, key); err != nil {
				failures = append(failures, err)
			}
		}
	}
	for _, key := range orderedNativeKeys(previous) {
		if current, exists := s.rooms[key]; exists {
			if current.process.Running() {
				if current != previous[key] {
					failures = append(failures, errors.New("native OlcRTC rollback blocked by a remaining process"))
				}
				continue
			}
			delete(s.rooms, key)
		}
		if err := s.start(ctx, key, previous[key].plan); err != nil {
			failures = append(failures, err)
		}
	}
	if len(failures) != 0 {
		return fmt.Errorf("native OlcRTC rollback incomplete: %w", errors.Join(failures...))
	}
	return nil
}

// shutdown permanently closes admission to this supervisor. Unlike a
// configuration reconciliation, shutdown never restores a stopped room.
// Attempt every owned process even if another fails to stop, retaining
// remaining entries for a later cleanup retry. No global process lookup
// or service changes are performed.
func (s *nativeRoomSupervisor) shutdown(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shutdownLocked(ctx)
}

func (s *nativeRoomSupervisor) shutdownLocked(ctx context.Context) error {
	s.closed = true
	var failures []error
	for _, key := range orderedNativeKeys(s.rooms) {
		if err := s.stop(ctx, key); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// processCounts reports only local process state, never connection counts.
func (s *nativeRoomSupervisor) processCounts() (running, stopped int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, room := range s.rooms {
		if room.process.Running() {
			running++
		} else {
			stopped++
		}
	}
	return running, stopped
}
